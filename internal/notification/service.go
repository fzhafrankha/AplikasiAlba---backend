// Package notification stores in-app notifications, sends FCM pushes and manages device tokens.
package notification

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/crypto"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
	"github.com/zhafran/trevora-backend/internal/platform/types"
)

const (
	TypeBookingConfirmation = "booking_confirmation"
	TypePaymentSuccess      = "payment_success"
	TypePaymentFailure      = "payment_failure"
	TypeScheduleReminder    = "schedule_reminder"
	TypeTourReminder        = "tour_reminder"
	TypeChatMessage         = "chat_message"
	TypeDocumentReminder    = "document_reminder"
	TypeVisaReminder        = "visa_reminder"
	TypeScheduleChange      = "schedule_change"
	TypeBookingCancelled    = "booking_cancelled"
	TypeRefundUpdate        = "refund_update"
	TypeAccount             = "account"
)

type Notification struct {
	ID        string                        `gorm:"primaryKey" json:"id"`
	UserID    string                        `json:"user_id"`
	Type      string                        `json:"type"`
	Title     string                        `json:"title"`
	Body      string                        `json:"body"`
	Data      types.JSON[map[string]string] `json:"data"`
	DedupeKey *string                       `json:"-"`
	ReadAt    *time.Time                    `json:"read_at"`
	CreatedAt time.Time                     `json:"created_at"`
}

type FCMToken struct {
	ID          string    `gorm:"primaryKey" json:"id"`
	UserID      string    `json:"user_id"`
	TokenHash   string    `json:"-"`
	DeviceToken string    `json:"-"`
	Platform    string    `json:"platform"`
	LastSeenAt  time.Time `json:"last_seen_at"`
	CreatedAt   time.Time `json:"created_at"`
}

func (FCMToken) TableName() string { return "fcm_tokens" }

// Realtime pushes an in-app event to the user's open WebSocket connections (chat module).
type Realtime interface {
	PublishToUser(ctx context.Context, userID, event string, payload any)
}

type Message struct {
	Type  string
	Title string
	Body  string
	Data  map[string]string
	// DedupeKey makes scheduled reminders idempotent: a second Send with the same key is a no-op.
	DedupeKey string
	// SkipPush stores the notification without sending a push (e.g. user is online in chat).
	SkipPush bool
}

type Service struct {
	db       *gorm.DB
	pusher   Pusher
	realtime Realtime
}

func NewService(db *gorm.DB, pusher Pusher) *Service { return &Service{db: db, pusher: pusher} }

func (s *Service) SetRealtime(r Realtime) { s.realtime = r }

// Send stores a notification and delivers it. Call it after the business transaction commits:
// delivery happens asynchronously and is not rolled back.
func (s *Service) Send(ctx context.Context, userID string, m Message) {
	n := Notification{ID: uuid.NewString(), UserID: userID, Type: m.Type, Title: m.Title, Body: m.Body, CreatedAt: time.Now().UTC()}
	if m.Data != nil {
		n.Data = types.NewJSON(m.Data)
	}
	if m.DedupeKey != "" {
		n.DedupeKey = &m.DedupeKey
	}
	res := database.Conn(ctx, s.db).Clauses(clause.OnConflict{DoNothing: true}).Create(&n)
	if res.Error != nil {
		logger.From(ctx).Error("store notification failed", "type", m.Type, "err", res.Error)
		return
	}
	if res.RowsAffected == 0 {
		return
	}
	if s.realtime != nil {
		s.realtime.PublishToUser(ctx, userID, "notification:new", n)
	}
	if m.SkipPush {
		return
	}
	data := map[string]string{"type": m.Type, "notification_id": n.ID}
	for k, v := range m.Data {
		data[k] = v
	}
	l := logger.From(ctx)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		s.push(ctx, userID, PushMessage{Title: m.Title, Body: m.Body, Data: data}, l)
	}()
}

func (s *Service) push(ctx context.Context, userID string, m PushMessage, l interface {
	Warn(string, ...any)
}) {
	var toks []FCMToken
	if err := s.db.WithContext(ctx).Where("user_id = ?", userID).Find(&toks).Error; err != nil || len(toks) == 0 {
		return
	}
	raw := make([]string, len(toks))
	for i, t := range toks {
		raw[i] = t.DeviceToken
	}
	invalid, err := s.pusher.Push(ctx, raw, m)
	if err != nil {
		l.Warn("push failed", "user_id", userID, "err", err)
	}
	s.dropTokens(ctx, invalid)
}

// dropTokens deletes device tokens the push provider reported as dead.
func (s *Service) dropTokens(ctx context.Context, invalid []string) {
	if len(invalid) == 0 {
		return
	}
	hashes := make([]string, len(invalid))
	for i, t := range invalid {
		hashes[i] = crypto.SHA256Hex(t)
	}
	s.db.WithContext(ctx).Where("token_hash IN ?", hashes).Delete(&FCMToken{})
}

func (s *Service) RegisterDevice(ctx context.Context, userID, token, platform string) error {
	now := time.Now().UTC()
	t := FCMToken{ID: uuid.NewString(), UserID: userID, TokenHash: crypto.SHA256Hex(token), DeviceToken: token, Platform: platform, LastSeenAt: now, CreatedAt: now}
	// A device token moves to whichever user signed in last on that device.
	err := database.Conn(ctx, s.db).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "token_hash"}},
		DoUpdates: clause.AssignmentColumns([]string{"user_id", "platform", "last_seen_at"}),
	}).Create(&t).Error
	if err != nil {
		return apperr.Internal(err)
	}
	return nil
}

func (s *Service) UnregisterDevice(ctx context.Context, userID, token string) error {
	err := database.Conn(ctx, s.db).Where("user_id = ? AND token_hash = ?", userID, crypto.SHA256Hex(token)).Delete(&FCMToken{}).Error
	if err != nil {
		return apperr.Internal(err)
	}
	return nil
}

func (s *Service) List(ctx context.Context, userID string, unreadOnly bool, limit, offset int) ([]Notification, int64, error) {
	q := database.Conn(ctx, s.db).Model(&Notification{}).Where("user_id = ?", userID)
	if unreadOnly {
		q = q.Where("read_at IS NULL")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, apperr.Internal(err)
	}
	var out []Notification
	if err := q.Order("created_at DESC").Limit(limit).Offset(offset).Find(&out).Error; err != nil {
		return nil, 0, apperr.Internal(err)
	}
	return out, total, nil
}

func (s *Service) UnreadCount(ctx context.Context, userID string) (int64, error) {
	var n int64
	err := database.Conn(ctx, s.db).Model(&Notification{}).Where("user_id = ? AND read_at IS NULL", userID).Count(&n).Error
	return n, err
}

func (s *Service) MarkRead(ctx context.Context, userID, id string) error {
	res := database.Conn(ctx, s.db).Model(&Notification{}).Where("id = ? AND user_id = ?", id, userID).
		Where("read_at IS NULL").Update("read_at", time.Now().UTC())
	if res.Error != nil {
		return apperr.Internal(res.Error)
	}
	if res.RowsAffected == 0 {
		var n int64
		database.Conn(ctx, s.db).Model(&Notification{}).Where("id = ? AND user_id = ?", id, userID).Count(&n)
		if n == 0 {
			return apperr.ErrNotFound
		}
	}
	return nil
}

func (s *Service) MarkAllRead(ctx context.Context, userID string) error {
	return database.Conn(ctx, s.db).Model(&Notification{}).Where("user_id = ? AND read_at IS NULL", userID).
		Update("read_at", time.Now().UTC()).Error
}

// ---- user.AccountParticipant ----

func (s *Service) ExportUserData(ctx context.Context, userID string) (map[string]any, error) {
	var out []Notification
	if err := database.Conn(ctx, s.db).Where("user_id = ?", userID).Order("created_at DESC").Limit(1000).Find(&out).Error; err != nil {
		return nil, err
	}
	return map[string]any{"notifications": out}, nil
}

func (s *Service) CanDeleteUser(context.Context, string) error { return nil }

func (s *Service) AnonymizeUser(ctx context.Context, userID string) error {
	db := database.Conn(ctx, s.db)
	if err := db.Where("user_id = ?", userID).Delete(&FCMToken{}).Error; err != nil {
		return fmt.Errorf("delete fcm tokens: %w", err)
	}
	return db.Where("user_id = ?", userID).Delete(&Notification{}).Error
}
