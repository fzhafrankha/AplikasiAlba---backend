package booking

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/notification"
	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
	"github.com/zhafran/trevora-backend/internal/platform/settings"
	"github.com/zhafran/trevora-backend/internal/tourguide"
	"github.com/zhafran/trevora-backend/internal/user"
)

var (
	ErrBookingNotFound   = apperr.NotFound("BOOKING_NOT_FOUND", "Booking tidak ditemukan.")
	ErrEmailNotVerified  = apperr.Forbidden("EMAIL_NOT_VERIFIED", "Verifikasi email Anda sebelum melakukan booking.")
	ErrDuplicateBooking  = apperr.Conflict("DUPLICATE_BOOKING", "Anda sudah memiliki booking aktif untuk jadwal ini.")
	ErrInvalidTransition = apperr.Unprocessable("INVALID_BOOKING_STATUS", "Status booking tidak memungkinkan aksi ini.")
	ErrTooLateToBook     = apperr.Unprocessable("TOO_LATE_TO_BOOK", "Jadwal dimulai terlalu dekat untuk dibooking.")
)

// minLeadTime is the latest a tour can still be booked before it starts.
const minLeadTime = 2 * time.Hour

// Payments is implemented by the payment module.
type Payments interface {
	// CancelOpenPayments closes proofs still under review when the booking is cancelled.
	CancelOpenPayments(ctx context.Context, bookingID string) error
	// RefundBooking records a manual refund of percent of the paid amount. A zero amount records
	// nothing. Runs inside the cancellation transaction.
	RefundBooking(ctx context.Context, in RefundInput) error
	// EarningsAvailable releases the guide's earning once the tour date has passed.
	EarningsAvailable(ctx context.Context, bookingID string) error
}

type RefundInput struct {
	BookingID   string
	Percent     decimal.Decimal
	Tier        string
	Reason      string
	InitiatedBy string
	// Account is where the admin transfers the refund; nil when the traveller must still provide it
	// (tour cancelled by guide/admin).
	Account *RefundAccount
}

// RefundAccount is the traveller's bank account for a manual refund.
type RefundAccount struct {
	BankName      string `json:"bank_name" binding:"required,max=100"`
	AccountNumber string `json:"account_number" binding:"required,max=50"`
	AccountHolder string `json:"account_holder" binding:"required,max=150"`
	SwiftCode     string `json:"swift_code,omitempty" binding:"omitempty,max=20"`
}

// Trips is implemented by the trip module.
type Trips interface {
	ValidateOwnership(ctx context.Context, travellerID, tripID string) error
	// ValidateDate rejects linking a tour whose local date falls outside the trip.
	ValidateDate(ctx context.Context, tripID string, day time.Time) error
	BookingConfirmed(ctx context.Context, tripID string) error
}

type Service struct {
	repo     *Repository
	db       *gorm.DB
	users    *user.Service
	tours    *tourguide.Service
	settings *settings.Service
	notify   *notification.Service
	audit    *audit.Logger
	payments Payments
	trips    Trips
}

func NewService(repo *Repository, db *gorm.DB, users *user.Service, tours *tourguide.Service, st *settings.Service,
	notify *notification.Service, audit *audit.Logger) *Service {
	return &Service{repo: repo, db: db, users: users, tours: tours, settings: st, notify: notify, audit: audit}
}

func (s *Service) SetPayments(p Payments) { s.payments = p }
func (s *Service) SetTrips(t Trips)       { s.trips = t }

func wrap(err error) error {
	if err == nil {
		return nil
	}
	if e, ok := apperr.As(err); ok {
		return e
	}
	if database.IsNotFound(err) {
		return ErrBookingNotFound
	}
	return apperr.Internal(err)
}

// ---- views ----

type View struct {
	ID               string                  `json:"id"`
	Status           string                  `json:"status"`
	PaymentStatus    string                  `json:"payment_status"`
	TourScheduleID   string                  `json:"tour_schedule_id"`
	TripID           *string                 `json:"trip_id"`
	ParticipantCount int                     `json:"participant_count"`
	UnitPrice        decimal.Decimal         `json:"unit_price"`
	TotalPrice       decimal.Decimal         `json:"total_price"`
	Currency         string                  `json:"currency"`
	HoldExpiresAt    *time.Time              `json:"hold_expires_at"`
	CancelledReason  *string                 `json:"cancelled_reason"`
	CancelledBy      *string                 `json:"cancelled_by"`
	CancelledAt      *time.Time              `json:"cancelled_at"`
	ConfirmedAt      *time.Time              `json:"confirmed_at"`
	CompletedAt      *time.Time              `json:"completed_at"`
	CreatedAt        time.Time               `json:"created_at"`
	Schedule         *tourguide.ScheduleView `json:"schedule,omitempty"`
	Traveller        *user.Basic             `json:"traveller,omitempty"`
	CanReview        bool                    `json:"can_review"`
	RefundPreview    *RefundPreview          `json:"refund_preview,omitempty"`
}

type RefundPreview struct {
	Percent decimal.Decimal `json:"percent"`
	Amount  decimal.Decimal `json:"amount"`
	Tier    string          `json:"tier"`
}

// paymentStatus derives the product.md §25 "payment status" from the booking state.
func paymentStatus(st string) string {
	switch st {
	case StatusPending:
		return "pending"
	case StatusAwaitingVerification:
		return "under_review"
	case StatusPaid, StatusConfirmed, StatusCompleted:
		return "paid"
	case StatusRefunded:
		return "refunded"
	case StatusFailed:
		return "failed"
	default:
		return "n/a"
	}
}

func (s *Service) views(ctx context.Context, list []Booking, p authn.Principal) ([]View, error) {
	sids := make([]string, 0, len(list))
	uids := make([]string, 0, len(list))
	for _, b := range list {
		sids = append(sids, b.TourScheduleID)
		uids = append(uids, b.TravellerID)
	}
	scheds, err := s.tours.ScheduleViews(ctx, sids)
	if err != nil {
		return nil, err
	}
	users, err := s.users.Basics(ctx, uids)
	if err != nil {
		return nil, err
	}
	out := make([]View, len(list))
	for i := range list {
		b := &list[i]
		v := View{
			ID: b.ID, Status: b.Status, PaymentStatus: paymentStatus(b.Status), TourScheduleID: b.TourScheduleID, TripID: b.TripID,
			ParticipantCount: b.ParticipantCount, UnitPrice: b.UnitPrice, TotalPrice: b.TotalPrice, Currency: b.Currency,
			CancelledReason: b.CancelledReason, CancelledBy: b.CancelledBy, CancelledAt: b.CancelledAt,
			ConfirmedAt: b.ConfirmedAt, CompletedAt: b.CompletedAt, CreatedAt: b.CreatedAt,
		}
		if b.Status == StatusPending || b.Status == StatusAwaitingVerification {
			v.HoldExpiresAt = &b.HoldExpiresAt
		}
		if sv, ok := scheds[b.TourScheduleID]; ok {
			v.Schedule = &sv
		}
		if p.Role != authn.RoleTraveller {
			if u, ok := users[b.TravellerID]; ok {
				// Guides only see a display name (privacy, product.md §51).
				if p.Role == authn.RoleTourGuide {
					u.Name = user.DisplayName(u.Name)
				}
				v.Traveller = &u
			}
		}
		if p.Role == authn.RoleTraveller && b.Status == StatusCompleted {
			_, err := s.repo.ReviewByBooking(ctx, b.ID)
			v.CanReview = database.IsNotFound(err)
		}
		if p.Role == authn.RoleTraveller && (b.Status == StatusPaid || b.Status == StatusConfirmed) && v.Schedule != nil {
			if pct, tier, err := s.refundPercent(ctx, v.Schedule.StartsAt, ByTraveller); err == nil {
				v.RefundPreview = &RefundPreview{Percent: pct, Amount: b.TotalPrice.Mul(pct).Div(decimal.NewFromInt(100)).Round(2), Tier: tier}
			}
		}
		out[i] = v
	}
	return out, nil
}

func (s *Service) view(ctx context.Context, b *Booking, p authn.Principal) (*View, error) {
	v, err := s.views(ctx, []Booking{*b}, p)
	if err != nil {
		return nil, err
	}
	return &v[0], nil
}

// ---- access ----

func (s *Service) get(ctx context.Context, id string) (*Booking, error) {
	b, err := s.repo.Get(ctx, id)
	if err != nil {
		return nil, wrap(err)
	}
	return b, nil
}

// authorize allows the traveller owner, the guide owning the schedule, and admins. Others get 404.
func (s *Service) authorize(ctx context.Context, p authn.Principal, b *Booking) error {
	switch p.Role {
	case authn.RoleAdmin:
		return nil
	case authn.RoleTraveller:
		if b.TravellerID == p.UserID {
			return nil
		}
	case authn.RoleTourGuide:
		si, err := s.tours.SeatInfo(ctx, b.TourScheduleID)
		if err == nil && si.GuideUserID == p.UserID {
			return nil
		}
	}
	return ErrBookingNotFound
}

func (s *Service) Get(ctx context.Context, p authn.Principal, id string) (*View, error) {
	b, err := s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, p, b); err != nil {
		return nil, err
	}
	return s.view(ctx, b, p)
}

// OwnedBy returns the booking if the traveller owns it (payment module entry point).
func (s *Service) OwnedBy(ctx context.Context, travellerID, id string) (*Booking, error) {
	b, err := s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	if b.TravellerID != travellerID {
		return nil, ErrBookingNotFound
	}
	return b, nil
}

func (s *Service) Load(ctx context.Context, id string) (*Booking, error) { return s.get(ctx, id) }

// Participants returns who may talk/share location around a booking.
func (s *Service) Participants(ctx context.Context, id string) (travellerID, guideUserID, status string, startsAt, endsAt time.Time, err error) {
	b, err := s.get(ctx, id)
	if err != nil {
		return
	}
	si, err := s.tours.SeatInfo(ctx, b.TourScheduleID)
	if err != nil {
		return
	}
	return b.TravellerID, si.GuideUserID, b.Status, si.StartsAt, si.EndsAt, nil
}

// ---- create ----

type CreateRequest struct {
	TourScheduleID   string `json:"tour_schedule_id" binding:"required,uuid"`
	ParticipantCount int    `json:"participant_count" binding:"required,min=1,max=50"`
	TripID           string `json:"trip_id" binding:"omitempty,uuid"`
}

type CreateResponse struct {
	Booking      *View        `json:"booking"`
	OrderSummary OrderSummary `json:"order_summary"`
}

type OrderSummary struct {
	Title            string          `json:"title"`
	Date             string          `json:"date"`
	StartTime        string          `json:"start_time"`
	EndTime          string          `json:"end_time"`
	Timezone         string          `json:"timezone"`
	MeetingPoint     *string         `json:"meeting_point"`
	ParticipantCount int             `json:"participant_count"`
	UnitPrice        decimal.Decimal `json:"unit_price"`
	TotalPrice       decimal.Decimal `json:"total_price"`
	Currency         string          `json:"currency"`
	PayBefore        time.Time       `json:"pay_before"`
	RefundPolicy     any             `json:"refund_policy"`
}

func (s *Service) Create(ctx context.Context, travellerID string, req CreateRequest) (*CreateResponse, error) {
	u, err := s.users.Get(ctx, travellerID)
	if err != nil {
		return nil, err
	}
	if !u.EmailVerified() {
		return nil, ErrEmailNotVerified
	}
	if req.TripID != "" && s.trips != nil {
		if err := s.trips.ValidateOwnership(ctx, travellerID, req.TripID); err != nil {
			return nil, err
		}
	}
	hold, err := s.settings.BookingHold(ctx)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	var b *Booking
	err = database.InTx(ctx, s.db, func(ctx context.Context) error {
		dup, err := s.repo.HasActiveForSchedule(ctx, travellerID, req.TourScheduleID)
		if err != nil {
			return err
		}
		if dup {
			return ErrDuplicateBooking
		}
		seat, err := s.tours.ReserveSeats(ctx, req.TourScheduleID, req.ParticipantCount)
		if err != nil {
			return err
		}
		if req.TripID != "" && s.trips != nil {
			if err := s.trips.ValidateDate(ctx, req.TripID, seat.LocalDate); err != nil {
				return err
			}
		}
		now := time.Now().UTC()
		if seat.StartsAt.Sub(now) < minLeadTime {
			return ErrTooLateToBook
		}
		expires := now.Add(hold)
		// Payment must settle before the tour starts, not just within the hold window.
		if latest := seat.StartsAt.Add(-time.Hour); expires.After(latest) {
			expires = latest
		}
		b = &Booking{
			ID: uuid.NewString(), TourScheduleID: req.TourScheduleID, TravellerID: travellerID,
			ParticipantCount: req.ParticipantCount, UnitPrice: seat.Price, Currency: seat.Currency,
			TotalPrice: seat.Price.Mul(decimal.NewFromInt(int64(req.ParticipantCount))).Round(2),
			Status:     StatusPending, HoldExpiresAt: expires,
		}
		if req.TripID != "" {
			b.TripID = &req.TripID
		}
		return s.repo.Create(ctx, b)
	})
	if err != nil {
		return nil, wrap(err)
	}
	v, err := s.view(ctx, b, authn.Principal{UserID: travellerID, Role: authn.RoleTraveller})
	if err != nil {
		return nil, err
	}
	sum, err := s.orderSummary(ctx, b, v)
	if err != nil {
		return nil, err
	}
	return &CreateResponse{Booking: v, OrderSummary: *sum}, nil
}

func (s *Service) orderSummary(ctx context.Context, b *Booking, v *View) (*OrderSummary, error) {
	policy, err := s.settings.RefundPolicy(ctx)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	sum := &OrderSummary{ParticipantCount: b.ParticipantCount, UnitPrice: b.UnitPrice, TotalPrice: b.TotalPrice,
		Currency: b.Currency, PayBefore: b.HoldExpiresAt, RefundPolicy: policy}
	if v.Schedule != nil {
		sum.Title, sum.Date, sum.StartTime, sum.EndTime = v.Schedule.Title, v.Schedule.Date.String(), v.Schedule.StartTime.String(), v.Schedule.EndTime.String()
		sum.Timezone, sum.MeetingPoint = v.Schedule.Timezone, v.Schedule.MeetingPoint
	}
	return sum, nil
}

func (s *Service) OrderSummary(ctx context.Context, travellerID, id string) (*OrderSummary, error) {
	b, err := s.OwnedBy(ctx, travellerID, id)
	if err != nil {
		return nil, err
	}
	v, err := s.view(ctx, b, authn.Principal{UserID: travellerID, Role: authn.RoleTraveller})
	if err != nil {
		return nil, err
	}
	return s.orderSummary(ctx, b, v)
}

// ---- lists ----

func (s *Service) ListMine(ctx context.Context, p authn.Principal, status string, limit, offset int) ([]View, int64, error) {
	f := Filter{Limit: limit, Offset: offset}
	if status != "" {
		f.Statuses = []string{status}
	}
	switch p.Role {
	case authn.RoleTraveller:
		f.TravellerID = p.UserID
	case authn.RoleTourGuide:
		gid, err := s.tours.GuideIDForUser(ctx, p.UserID)
		if err != nil {
			return nil, 0, err
		}
		f.TourguideID = gid
	}
	return s.list(ctx, f, p)
}

func (s *Service) list(ctx context.Context, f Filter, p authn.Principal) ([]View, int64, error) {
	list, total, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, 0, apperr.Internal(err)
	}
	out, err := s.views(ctx, list, p)
	return out, total, err
}

func (s *Service) AdminList(ctx context.Context, f Filter) ([]View, int64, error) {
	return s.list(ctx, f, authn.Principal{Role: authn.RoleAdmin})
}

func (s *Service) TripBookings(ctx context.Context, travellerID, tripID string) ([]View, error) {
	out, _, err := s.list(ctx, Filter{TravellerID: travellerID, TripID: tripID, Limit: 100}, authn.Principal{UserID: travellerID, Role: authn.RoleTraveller})
	return out, err
}

// ---- state transitions used by the payment module ----

// ErrHoldExpired means the payment window closed before the proof arrived.
var ErrHoldExpired = apperr.Unprocessable("BOOKING_HOLD_EXPIRED", "Batas waktu pembayaran booking sudah habis.")

// MarkAwaitingVerification moves pending → awaiting_verification when a transfer proof is
// submitted. Must run inside the payment transaction.
func (s *Service) MarkAwaitingVerification(ctx context.Context, id string) (*Booking, error) {
	b, err := s.repo.Lock(ctx, id)
	if err != nil {
		return nil, wrap(err)
	}
	if b.Status != StatusPending {
		return nil, ErrInvalidTransition
	}
	if time.Now().UTC().After(b.HoldExpiresAt) {
		return nil, ErrHoldExpired
	}
	if err := s.repo.Update(ctx, id, map[string]any{"status": StatusAwaitingVerification}); err != nil {
		return nil, err
	}
	b.Status = StatusAwaitingVerification
	return b, nil
}

// minRetryWindow is how long a traveller gets to re-upload after a rejected proof.
const minRetryWindow = 6 * time.Hour

// ReopenAfterRejection returns a booking to pending after its proof was rejected, extending the
// hold so the traveller can upload again (never past one hour before the tour).
func (s *Service) ReopenAfterRejection(ctx context.Context, id string) (*Booking, error) {
	b, err := s.repo.Lock(ctx, id)
	if err != nil {
		return nil, wrap(err)
	}
	if b.Status != StatusAwaitingVerification {
		return b, nil
	}
	si, err := s.tours.SeatInfo(ctx, b.TourScheduleID)
	if err != nil {
		return nil, err
	}
	hold := b.HoldExpiresAt
	if min := time.Now().UTC().Add(minRetryWindow); hold.Before(min) {
		hold = min
	}
	if latest := si.StartsAt.Add(-time.Hour); hold.After(latest) {
		hold = latest
	}
	if err := s.repo.Update(ctx, id, map[string]any{"status": StatusPending, "hold_expires_at": hold}); err != nil {
		return nil, err
	}
	b.Status, b.HoldExpiresAt = StatusPending, hold
	return b, nil
}

// ErrNotPayable means a payment arrived for a booking that is no longer open (e.g. cancelled while
// the traveller was paying). The payment module refunds it in full.
var ErrNotPayable = apperr.Unprocessable("BOOKING_NOT_PAYABLE", "Booking tidak lagi menunggu pembayaran.")

// MarkPaid applies an admin-approved payment: pending/awaiting_verification → confirmed. Must run inside the
// payment transaction. Returns ErrNotPayable for late payments.
func (s *Service) MarkPaid(ctx context.Context, id string) (*Booking, error) {
	b, err := s.repo.Lock(ctx, id)
	if err != nil {
		return nil, wrap(err)
	}
	switch b.Status {
	case StatusPaid, StatusConfirmed, StatusCompleted:
		return b, nil
	case StatusPending, StatusAwaitingVerification:
	default:
		return b, ErrNotPayable
	}
	now := time.Now().UTC()
	// No manual approval between paid and confirmed for now (docs/07 §1).
	if err := s.repo.Update(ctx, id, map[string]any{"status": StatusConfirmed, "confirmed_at": now}); err != nil {
		return nil, err
	}
	b.Status, b.ConfirmedAt = StatusConfirmed, &now
	if b.TripID != nil && s.trips != nil {
		if err := s.trips.BookingConfirmed(ctx, *b.TripID); err != nil {
			return nil, err
		}
	}
	return b, nil
}

// AfterConfirmed sends notifications once the payment transaction committed.
func (s *Service) AfterConfirmed(ctx context.Context, b *Booking) {
	si, err := s.tours.SeatInfo(ctx, b.TourScheduleID)
	if err != nil {
		return
	}
	data := map[string]string{"booking_id": b.ID, "tour_schedule_id": b.TourScheduleID}
	local := si.StartsAt
	views, _ := s.tours.ScheduleViews(ctx, []string{b.TourScheduleID})
	when := local.Format("02 Jan 2006 15:04 MST")
	if v, ok := views[b.TourScheduleID]; ok {
		when = fmt.Sprintf("%s %s (%s)", v.Date, v.StartTime, v.Timezone)
	}
	s.notify.Send(ctx, b.TravellerID, notification.Message{Type: notification.TypeBookingConfirmation, Title: "Booking dikonfirmasi",
		Body: fmt.Sprintf("Tour booking Anda telah dikonfirmasi. %s, %s.", si.Title, when), Data: data})
	s.notify.Send(ctx, si.GuideUserID, notification.Message{Type: notification.TypeBookingConfirmation, Title: "Booking baru",
		Body: fmt.Sprintf("Booking baru untuk %s (%d orang).", si.Title, b.ParticipantCount), Data: data})
}

// MarkPaymentClosed handles failed/expired payments while the booking still waits for payment.
// status is StatusFailed or StatusCancelled. Seats are released in the same transaction.
func (s *Service) MarkPaymentClosed(ctx context.Context, id, status, reason string) error {
	b, err := s.repo.Lock(ctx, id)
	if err != nil {
		return wrap(err)
	}
	if b.Status != StatusPending && b.Status != StatusAwaitingVerification {
		return nil
	}
	return s.closeLocked(ctx, b, status, BySystem, reason)
}

func (s *Service) closeLocked(ctx context.Context, b *Booking, status, by, reason string) error {
	now := time.Now().UTC()
	fields := map[string]any{"status": status, "cancelled_by": by, "cancelled_at": now}
	if reason != "" {
		fields["cancelled_reason"] = truncate(reason, 255)
	}
	if err := s.repo.Update(ctx, b.ID, fields); err != nil {
		return err
	}
	if b.HoldsSeats() {
		if err := s.tours.ReleaseSeats(ctx, b.TourScheduleID, b.ParticipantCount); err != nil {
			return err
		}
	}
	b.Status = status
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// MarkRefunded moves cancelled → refunded once a refund settled.
func (s *Service) MarkRefunded(ctx context.Context, id string) error {
	b, err := s.repo.Lock(ctx, id)
	if err != nil {
		return wrap(err)
	}
	if b.Status == StatusRefunded {
		return nil
	}
	if b.HoldsSeats() {
		// Refund issued by an admin on an active booking: free the seats as well.
		if err := s.tours.ReleaseSeats(ctx, b.TourScheduleID, b.ParticipantCount); err != nil {
			return err
		}
	}
	return s.repo.Update(ctx, id, map[string]any{"status": StatusRefunded})
}

// ---- cancellation ----

type CancelRequest struct {
	Reason string `json:"reason" binding:"required,min=3,max=255"`
	// RefundPercent lets an admin override the policy (e.g. a dispute). Ignored for travellers.
	RefundPercent *float64 `json:"refund_percent" binding:"omitempty,min=0,max=100"`
	// RefundAccount is required when a paid booking is cancelled with a refund > 0 by the traveller.
	RefundAccount *RefundAccount `json:"refund_account"`
}

func (s *Service) refundPercent(ctx context.Context, startsAt time.Time, by string) (decimal.Decimal, string, error) {
	if by == ByGuide {
		return decimal.NewFromInt(100), "guide_cancelled:100%", nil
	}
	if by == ByAdmin {
		return decimal.NewFromInt(100), "admin_cancelled:100%", nil
	}
	policy, err := s.settings.RefundPolicy(ctx)
	if err != nil {
		return decimal.Zero, "", err
	}
	pct, tier := policy.PercentFor(time.Until(startsAt).Hours())
	return pct, tier, nil
}

func byFor(p authn.Principal) string {
	switch p.Role {
	case authn.RoleAdmin:
		return ByAdmin
	case authn.RoleTourGuide:
		return ByGuide
	default:
		return ByTraveller
	}
}

func (s *Service) Cancel(ctx context.Context, p authn.Principal, id string, req CancelRequest) (*View, error) {
	b, err := s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, p, b); err != nil {
		return nil, err
	}
	if p.Role == authn.RoleTourGuide {
		// Guides cancel whole tours via the schedule; per-booking cancellation is traveller/admin.
		return nil, apperr.ErrForbidden
	}
	by := byFor(p)
	override := (*float64)(nil)
	if by == ByAdmin {
		override = req.RefundPercent
	}
	if err := s.cancel(ctx, b.ID, by, req.Reason, override, p.UserID, req.RefundAccount); err != nil {
		return nil, err
	}
	b, err = s.get(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.view(ctx, b, p)
}

func (s *Service) cancel(ctx context.Context, id, by, reason string, overridePercent *float64, actorID string, account *RefundAccount) error {
	var refund *RefundInput
	var travellerID string
	err := database.InTx(ctx, s.db, func(ctx context.Context) error {
		b, err := s.repo.Lock(ctx, id)
		if err != nil {
			return wrap(err)
		}
		travellerID = b.TravellerID
		switch b.Status {
		case StatusPending, StatusAwaitingVerification:
			if err := s.closeLocked(ctx, b, StatusCancelled, by, reason); err != nil {
				return err
			}
			if s.payments != nil {
				return s.payments.CancelOpenPayments(ctx, b.ID)
			}
			return nil
		case StatusPaid, StatusConfirmed:
			si, err := s.tours.SeatInfo(ctx, b.TourScheduleID)
			if err != nil {
				return err
			}
			if by == ByTraveller && !si.StartsAt.After(time.Now().UTC()) {
				return apperr.Unprocessable("TOUR_ALREADY_STARTED", "Tour sudah dimulai dan tidak dapat dibatalkan.")
			}
			pct, tier, err := s.refundPercent(ctx, si.StartsAt, by)
			if err != nil {
				return err
			}
			if overridePercent != nil {
				pct, tier = decimal.NewFromFloat(*overridePercent), fmt.Sprintf("admin_override:%v%%", *overridePercent)
			}
			if pct.IsPositive() && by == ByTraveller && account == nil {
				return apperr.Unprocessable("REFUND_ACCOUNT_REQUIRED", "Isi rekening tujuan refund (refund_account).")
			}
			if err := s.closeLocked(ctx, b, StatusCancelled, by, reason); err != nil {
				return err
			}
			refund = &RefundInput{BookingID: b.ID, Percent: pct, Tier: tier, Reason: reason, InitiatedBy: actorID, Account: account}
			if s.payments != nil {
				return s.payments.RefundBooking(ctx, *refund)
			}
			return nil
		default:
			return ErrInvalidTransition
		}
	})
	if err != nil {
		return wrap(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: actorID, Action: "booking.cancelled", TargetType: "booking", TargetID: id,
		Metadata: map[string]any{"by": by, "reason": reason}})
	body := "Booking Anda telah dibatalkan."
	if refund != nil && refund.Percent.IsPositive() {
		body = fmt.Sprintf("Booking Anda telah dibatalkan. Refund %s%% akan ditransfer manual oleh admin.", refund.Percent.String())
		if refund.Account == nil {
			body += " Lengkapi rekening tujuan refund di detail booking."
		}
	}
	s.notify.Send(ctx, travellerID, notification.Message{Type: notification.TypeBookingCancelled, Title: "Booking dibatalkan", Body: body,
		Data: map[string]string{"booking_id": id}})
	return nil
}

// CancelForSchedule implements tourguide.Bookings.
func (s *Service) CancelForSchedule(ctx context.Context, scheduleID, by, reason string) error {
	list, _, err := s.repo.List(ctx, Filter{ScheduleIDs: []string{scheduleID}, Statuses: activeStatuses})
	if err != nil {
		return apperr.Internal(err)
	}
	for _, b := range list {
		if err := s.cancel(ctx, b.ID, by, "Tour dibatalkan: "+reason, nil, "", nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) HasActiveBookings(ctx context.Context, scheduleID string) (bool, error) {
	_, total, err := s.repo.List(ctx, Filter{ScheduleIDs: []string{scheduleID}, Statuses: activeStatuses, Limit: 1})
	return total > 0, err
}

func (s *Service) ActiveTravellerIDs(ctx context.Context, scheduleID string) ([]string, error) {
	list, _, err := s.repo.List(ctx, Filter{ScheduleIDs: []string{scheduleID}, Statuses: []string{StatusPaid, StatusConfirmed}})
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(list))
	for i, b := range list {
		ids[i] = b.TravellerID
	}
	return ids, nil
}

type RegisteredTraveller struct {
	BookingID            string `json:"booking_id"`
	TravellerDisplayName string `json:"traveller_display_name"`
	ParticipantCount     int    `json:"participant_count"`
	Status               string `json:"status"`
}

type Registered struct {
	TotalPeople int                   `json:"total_people"`
	Bookings    []RegisteredTraveller `json:"bookings"`
}

// RegisteredTravellers returns display names, headcount and status only — never contact data or
// documents (product.md §37, §51).
func (s *Service) RegisteredTravellers(ctx context.Context, scheduleID string) (any, error) {
	list, _, err := s.repo.List(ctx, Filter{ScheduleIDs: []string{scheduleID}, Statuses: []string{StatusAwaitingVerification, StatusPaid, StatusConfirmed, StatusCompleted}})
	if err != nil {
		return nil, apperr.Internal(err)
	}
	ids := make([]string, len(list))
	for i, b := range list {
		ids[i] = b.TravellerID
	}
	basics, err := s.users.Basics(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := Registered{Bookings: make([]RegisteredTraveller, 0, len(list))}
	for _, b := range list {
		if b.Status != StatusAwaitingVerification {
			out.TotalPeople += b.ParticipantCount
		}
		out.Bookings = append(out.Bookings, RegisteredTraveller{BookingID: b.ID, TravellerDisplayName: user.DisplayName(basics[b.TravellerID].Name),
			ParticipantCount: b.ParticipantCount, Status: b.Status})
	}
	return out, nil
}

// ---- reviews ----

type ReviewRequest struct {
	Rating  int    `json:"rating" binding:"required,min=1,max=5"`
	Comment string `json:"comment" binding:"max=2000"`
}

type ReviewView struct {
	ID            string    `json:"id"`
	BookingID     string    `json:"booking_id"`
	Rating        int       `json:"rating"`
	Comment       *string   `json:"comment"`
	TravellerName string    `json:"traveller_name"`
	CreatedAt     time.Time `json:"created_at"`
}

func (s *Service) CreateReview(ctx context.Context, travellerID, id string, req ReviewRequest) (*ReviewView, error) {
	b, err := s.OwnedBy(ctx, travellerID, id)
	if err != nil {
		return nil, err
	}
	if b.Status != StatusCompleted {
		return nil, apperr.Unprocessable("BOOKING_NOT_COMPLETED", "Review hanya dapat diberikan setelah tour selesai.")
	}
	si, err := s.tours.SeatInfo(ctx, b.TourScheduleID)
	if err != nil {
		return nil, err
	}
	rv := &Review{ID: uuid.NewString(), BookingID: b.ID, TravellerID: travellerID, TourguideID: si.TourguideID, Rating: req.Rating, CreatedAt: time.Now().UTC()}
	if req.Comment != "" {
		rv.Comment = &req.Comment
	}
	err = database.InTx(ctx, s.db, func(ctx context.Context) error {
		if err := s.repo.CreateReview(ctx, rv); err != nil {
			return err
		}
		return s.tours.ApplyReview(ctx, si.TourguideID, req.Rating)
	})
	if database.IsDuplicate(err) {
		return nil, apperr.Conflict("REVIEW_EXISTS", "Booking ini sudah direview.")
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	basics, _ := s.users.Basics(ctx, []string{travellerID})
	return &ReviewView{ID: rv.ID, BookingID: rv.BookingID, Rating: rv.Rating, Comment: rv.Comment,
		TravellerName: user.DisplayName(basics[travellerID].Name), CreatedAt: rv.CreatedAt}, nil
}

// GuideReviews implements tourguide.Reviews.
func (s *Service) GuideReviews(ctx context.Context, guideID string, limit int) (any, error) {
	list, err := s.repo.GuideReviews(ctx, guideID, limit)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	ids := make([]string, len(list))
	for i, r := range list {
		ids[i] = r.TravellerID
	}
	basics, err := s.users.Basics(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]ReviewView, len(list))
	for i, r := range list {
		out[i] = ReviewView{ID: r.ID, BookingID: r.BookingID, Rating: r.Rating, Comment: r.Comment,
			TravellerName: user.DisplayName(basics[r.TravellerID].Name), CreatedAt: r.CreatedAt}
	}
	return out, nil
}

// ---- scheduled jobs ----

// ExpireHolds cancels unpaid bookings whose hold elapsed and frees their seats.
func (s *Service) ExpireHolds(ctx context.Context) error {
	list, err := s.repo.ExpiredHolds(ctx, time.Now().UTC(), 200)
	if err != nil {
		return err
	}
	for _, b := range list {
		err := database.InTx(ctx, s.db, func(ctx context.Context) error {
			if err := s.MarkPaymentClosed(ctx, b.ID, StatusCancelled, "Batas waktu pembayaran habis"); err != nil {
				return err
			}
			if s.payments != nil {
				return s.payments.CancelOpenPayments(ctx, b.ID)
			}
			return nil
		})
		if err != nil {
			logger.From(ctx).Error("expire booking hold failed", "booking_id", b.ID, "err", err)
			continue
		}
		s.notify.Send(ctx, b.TravellerID, notification.Message{Type: notification.TypePaymentFailure, Title: "Pembayaran kedaluwarsa",
			Body: "Batas waktu pembayaran booking Anda telah habis dan booking dibatalkan.", Data: map[string]string{"booking_id": b.ID}})
	}
	return nil
}

// CompleteFinishedTours completes confirmed bookings of tours that ended and releases guide earnings.
func (s *Service) CompleteFinishedTours(ctx context.Context) error {
	ids, err := s.tours.CompleteEndedSchedules(ctx)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	list, _, err := s.repo.List(ctx, Filter{ScheduleIDs: ids, Statuses: []string{StatusConfirmed}})
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, b := range list {
		err := database.InTx(ctx, s.db, func(ctx context.Context) error {
			if err := s.repo.Update(ctx, b.ID, map[string]any{"status": StatusCompleted, "completed_at": now}); err != nil {
				return err
			}
			if s.payments != nil {
				return s.payments.EarningsAvailable(ctx, b.ID)
			}
			return nil
		})
		if err != nil {
			logger.From(ctx).Error("complete booking failed", "booking_id", b.ID, "err", err)
			continue
		}
		s.notify.Send(ctx, b.TravellerID, notification.Message{Type: notification.TypeBookingConfirmation, Title: "Tour selesai",
			Body: "Terima kasih! Bagikan pengalaman Anda dengan memberi review untuk tour guide.", Data: map[string]string{"booking_id": b.ID, "action": "review"}})
	}
	// Paid bookings cancelled late keep part (or all) of the money; the guide's share of what the
	// platform retained becomes payable once the tour date has passed.
	cancelled, _, err := s.repo.List(ctx, Filter{ScheduleIDs: ids, Statuses: []string{StatusCancelled, StatusRefunded}})
	if err != nil {
		return err
	}
	for _, b := range cancelled {
		if s.payments != nil {
			if err := s.payments.EarningsAvailable(ctx, b.ID); err != nil {
				logger.From(ctx).Error("release earning failed", "booking_id", b.ID, "err", err)
			}
		}
	}
	return nil
}

// SendTourReminders notifies travellers and guides about tours starting in the next 24–25 hours.
func (s *Service) SendTourReminders(ctx context.Context) error {
	now := time.Now().UTC()
	scheds, err := s.tours.SchedulesStartingBetween(ctx, now.Add(24*time.Hour), now.Add(25*time.Hour))
	if err != nil {
		return err
	}
	for _, sc := range scheds {
		travellers, err := s.ActiveTravellerIDs(ctx, sc.ScheduleID)
		if err != nil {
			return err
		}
		data := map[string]string{"tour_schedule_id": sc.ScheduleID}
		for _, uid := range travellers {
			s.notify.Send(ctx, uid, notification.Message{Type: notification.TypeTourReminder, Title: "Tour besok",
				Body: fmt.Sprintf("Pengingat: %s dimulai besok. Cek meeting point di aplikasi.", sc.Title), Data: data,
				DedupeKey: "tour_reminder:" + sc.ScheduleID})
		}
		if len(travellers) > 0 {
			s.notify.Send(ctx, sc.GuideUserID, notification.Message{Type: notification.TypeScheduleReminder, Title: "Jadwal tour besok",
				Body: fmt.Sprintf("%s dimulai besok dengan %d booking.", sc.Title, len(travellers)), Data: data,
				DedupeKey: "schedule_reminder:" + sc.ScheduleID})
		}
	}
	return nil
}

func (s *Service) CountByStatus(ctx context.Context, since *time.Time) (map[string]int64, error) {
	return s.repo.CountByStatus(ctx, since)
}

// ---- user.AccountParticipant ----

func (s *Service) ExportUserData(ctx context.Context, userID string) (map[string]any, error) {
	list, _, err := s.repo.List(ctx, Filter{TravellerID: userID})
	if err != nil {
		return nil, err
	}
	reviews, err := s.repo.ReviewsByTraveller(ctx, userID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"bookings": list, "reviews": reviews}, nil
}

func (s *Service) CanDeleteUser(ctx context.Context, userID string) error {
	_, total, err := s.repo.List(ctx, Filter{TravellerID: userID, Statuses: activeStatuses, Limit: 1})
	if err != nil {
		return apperr.Internal(err)
	}
	if total > 0 {
		return apperr.Unprocessable("HAS_ACTIVE_BOOKINGS", "Batalkan atau selesaikan booking aktif sebelum menghapus akun.")
	}
	return nil
}

func (s *Service) AnonymizeUser(ctx context.Context, userID string) error {
	// Review texts are personal data; ratings stay for guide statistics.
	return database.Conn(ctx, s.db).Model(&Review{}).Where("traveller_id = ?", userID).Update("comment", nil).Error
}

// ---- trip.Bookings ----

func (s *Service) TripBookingsView(ctx context.Context, travellerID, tripID string) (any, error) {
	return s.TripBookings(ctx, travellerID, tripID)
}

func (s *Service) GuideCanViewTrip(ctx context.Context, guideUserID, tripID string) (bool, error) {
	gid, err := s.tours.GuideIDForUser(ctx, guideUserID)
	if err != nil {
		return false, nil
	}
	_, total, err := s.repo.List(ctx, Filter{TripID: tripID, TourguideID: gid, Statuses: []string{StatusConfirmed, StatusCompleted}, Limit: 1})
	return total > 0, err
}

func (s *Service) HasActiveTripBookings(ctx context.Context, tripID string) (bool, error) {
	_, total, err := s.repo.List(ctx, Filter{TripID: tripID, Statuses: activeStatuses, Limit: 1})
	return total > 0, err
}
