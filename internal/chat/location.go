package chat

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/zhafran/trevora-backend/internal/booking"
	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/cache"
)

const (
	maxSharing        = 12 * time.Hour
	sharingWindowPre  = 3 * time.Hour
	sharingWindowPost = time.Hour
)

// LocationSession records consent. Positions are kept only in Redis, last value only, and expire
// with the session (product.md §31: opt-in, revocable, time-limited).
type LocationSession struct {
	ID        string     `gorm:"primaryKey" json:"id"`
	BookingID string     `json:"booking_id"`
	UserID    string     `json:"user_id"`
	StartedAt time.Time  `json:"started_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at"`
	CreatedAt time.Time  `json:"created_at"`
}

type Position struct {
	UserID    string    `json:"user_id"`
	BookingID string    `json:"booking_id"`
	Lat       float64   `json:"lat"`
	Lng       float64   `json:"lng"`
	Accuracy  float64   `json:"accuracy_m,omitempty"`
	At        time.Time `json:"at"`
	ExpiresAt time.Time `json:"sharing_expires_at"`
}

type participants struct {
	traveller, guide string
	start, end       time.Time
}

func (s *Service) bookingParties(ctx context.Context, p authn.Principal, bookingID string) (*participants, string, error) {
	trav, guide, status, start, end, err := s.bookings.Participants(ctx, bookingID)
	if err != nil {
		return nil, "", err
	}
	other := ""
	switch p.UserID {
	case trav:
		other = guide
	case guide:
		other = trav
	default:
		return nil, "", booking.ErrBookingNotFound
	}
	if status != booking.StatusConfirmed {
		return nil, "", apperr.Unprocessable("BOOKING_NOT_CONFIRMED", "Location sharing hanya untuk booking yang terkonfirmasi.")
	}
	return &participants{traveller: trav, guide: guide, start: start, end: end}, other, nil
}

func (s *Service) activeSession(ctx context.Context, bookingID, userID string) (*LocationSession, error) {
	var ls LocationSession
	err := s.conn(ctx).Where("booking_id = ? AND user_id = ? AND revoked_at IS NULL AND expires_at > ?", bookingID, userID, time.Now().UTC()).
		Order("expires_at DESC").First(&ls).Error
	if err != nil {
		return nil, err
	}
	return &ls, nil
}

type StartSharingRequest struct {
	DurationMinutes int `json:"duration_minutes" binding:"required,min=5,max=720"`
}

func (s *Service) StartSharing(ctx context.Context, p authn.Principal, bookingID string, req StartSharingRequest) (*LocationSession, error) {
	parts, other, err := s.bookingParties(ctx, p, bookingID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if now.Before(parts.start.Add(-sharingWindowPre)) || now.After(parts.end.Add(sharingWindowPost)) {
		return nil, apperr.Unprocessable("OUTSIDE_TOUR_WINDOW", "Location sharing hanya dapat diaktifkan di sekitar waktu tour.")
	}
	exp := now.Add(min(time.Duration(req.DurationMinutes)*time.Minute, maxSharing))
	if limit := parts.end.Add(sharingWindowPost); exp.After(limit) {
		exp = limit
	}
	_ = s.StopSharing(ctx, p, bookingID)
	ls := &LocationSession{ID: uuid.NewString(), BookingID: bookingID, UserID: p.UserID, StartedAt: now, ExpiresAt: exp, CreatedAt: now}
	if err := s.conn(ctx).Create(ls).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: p.UserID, Action: "location.sharing_started", TargetType: "booking", TargetID: bookingID,
		Metadata: map[string]any{"expires_at": exp}})
	s.hub.SendToUsers(ctx, []string{other}, Event{Event: "location:sharing", Payload: map[string]any{"booking_id": bookingID, "user_id": p.UserID, "active": true, "expires_at": exp}})
	return ls, nil
}

func posKey(bookingID, userID string) string { return "loc:" + bookingID + ":" + userID }

func (s *Service) StopSharing(ctx context.Context, p authn.Principal, bookingID string) error {
	now := time.Now().UTC()
	res := s.conn(ctx).Model(&LocationSession{}).Where("booking_id = ? AND user_id = ? AND revoked_at IS NULL AND expires_at > ?", bookingID, p.UserID, now).
		Update("revoked_at", now)
	if res.Error != nil {
		return apperr.Internal(res.Error)
	}
	s.rdb.Del(ctx, posKey(bookingID, p.UserID))
	if res.RowsAffected > 0 {
		if _, other, err := s.bookingParties(ctx, p, bookingID); err == nil {
			s.hub.SendToUsers(ctx, []string{other}, Event{Event: "location:sharing", Payload: map[string]any{"booking_id": bookingID, "user_id": p.UserID, "active": false}})
		}
	}
	return nil
}

type UpdateLocationRequest struct {
	Lat      float64 `json:"lat" binding:"latitude"`
	Lng      float64 `json:"lng" binding:"longitude"`
	Accuracy float64 `json:"accuracy_m" binding:"min=0,max=100000"`
}

func (s *Service) UpdateLocation(ctx context.Context, p authn.Principal, bookingID string, req UpdateLocationRequest) error {
	ls, err := s.activeSession(ctx, bookingID, p.UserID)
	if err != nil {
		return apperr.Forbidden("LOCATION_SHARING_INACTIVE", "Aktifkan location sharing terlebih dahulu.")
	}
	if ok, _, _ := cache.Allow(ctx, s.rdb, "loc:"+p.UserID, 30, time.Minute); !ok {
		return apperr.TooMany("RATE_LIMITED", "Pembaruan lokasi terlalu sering.")
	}
	_, other, err := s.bookingParties(ctx, p, bookingID)
	if err != nil {
		return err
	}
	pos := Position{UserID: p.UserID, BookingID: bookingID, Lat: req.Lat, Lng: req.Lng, Accuracy: req.Accuracy, At: time.Now().UTC(), ExpiresAt: ls.ExpiresAt}
	if err := cache.SetJSON(ctx, s.rdb, posKey(bookingID, p.UserID), pos, time.Until(ls.ExpiresAt)); err != nil {
		return apperr.Internal(err)
	}
	s.hub.SendToUsers(ctx, []string{other}, Event{Event: "location:update", Payload: pos})
	return nil
}

type SharingState struct {
	MySharing           *LocationSession `json:"my_sharing"`
	CounterpartSharing  bool             `json:"counterpart_sharing"`
	CounterpartPosition *Position        `json:"counterpart_position"`
}

// State returns the caller's session and the other party's last position, only while they share.
func (s *Service) SharingState(ctx context.Context, p authn.Principal, bookingID string) (*SharingState, error) {
	_, other, err := s.bookingParties(ctx, p, bookingID)
	if err != nil {
		return nil, err
	}
	out := &SharingState{}
	if ls, err := s.activeSession(ctx, bookingID, p.UserID); err == nil {
		out.MySharing = ls
	}
	if _, err := s.activeSession(ctx, bookingID, other); err == nil {
		out.CounterpartSharing = true
		var pos Position
		if ok, _ := cache.GetJSON(ctx, s.rdb, posKey(bookingID, other), &pos); ok {
			out.CounterpartPosition = &pos
		}
	}
	return out, nil
}
