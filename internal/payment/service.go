package payment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/zhafran/trevora-backend/internal/booking"
	"github.com/zhafran/trevora-backend/internal/notification"
	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/cache"
	"github.com/zhafran/trevora-backend/internal/platform/crypto"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
	"github.com/zhafran/trevora-backend/internal/platform/settings"
	"github.com/zhafran/trevora-backend/internal/platform/types"
	"github.com/zhafran/trevora-backend/internal/tourguide"
	"github.com/zhafran/trevora-backend/internal/upload"
	"github.com/zhafran/trevora-backend/internal/user"
)

var (
	ErrPaymentNotFound = apperr.NotFound("PAYMENT_NOT_FOUND", "Pembayaran tidak ditemukan.")
	ErrRefundNotFound  = apperr.NotFound("REFUND_NOT_FOUND", "Refund tidak ditemukan.")
	ErrBookingNotOpen  = apperr.Unprocessable("BOOKING_NOT_AWAITING_PAYMENT", "Booking tidak dalam status menunggu pembayaran.")
	ErrNotReviewable   = apperr.Unprocessable("PAYMENT_NOT_UNDER_REVIEW", "Pembayaran ini sudah diproses.")
)

const hundred = 100

type Service struct {
	db       *gorm.DB
	rdb      *redis.Client
	cipher   *crypto.Cipher
	uploads  *upload.Service
	bookings *booking.Service
	tours    *tourguide.Service
	users    *user.Service
	notify   *notification.Service
	audit    *audit.Logger
	settings *settings.Service
}

func NewService(db *gorm.DB, rdb *redis.Client, cipher *crypto.Cipher, uploads *upload.Service, bookings *booking.Service,
	tours *tourguide.Service, users *user.Service, notify *notification.Service, audit *audit.Logger, st *settings.Service) *Service {
	return &Service{db: db, rdb: rdb, cipher: cipher, uploads: uploads, bookings: bookings, tours: tours, users: users, notify: notify, audit: audit, settings: st}
}

func (s *Service) conn(ctx context.Context) *gorm.DB { return database.Conn(ctx, s.db) }

func internal(err error) error {
	if err == nil {
		return nil
	}
	if e, ok := apperr.As(err); ok {
		return e
	}
	if database.IsNotFound(err) {
		return apperr.ErrNotFound
	}
	return apperr.Internal(err)
}

// ---- views ----

type View struct {
	ID                string           `json:"id"`
	BookingID         string           `json:"booking_id"`
	Status            string           `json:"status"`
	Amount            decimal.Decimal  `json:"amount"`
	Currency          string           `json:"currency"`
	TransferredAmount decimal.Decimal  `json:"transferred_amount"`
	RefundedAmount    decimal.Decimal  `json:"refunded_amount"`
	BankAccount       *BankAccount     `json:"bank_account,omitempty"`
	SenderName        string           `json:"sender_name"`
	SenderBank        string           `json:"sender_bank"`
	TransferDate      types.Date       `json:"transfer_date"`
	ProofURL          string           `json:"proof_url,omitempty"`
	SubmittedAt       time.Time        `json:"submitted_at"`
	ReviewedAt        *time.Time       `json:"reviewed_at"`
	ReviewNote        *string          `json:"review_note"`
	PaidAt            *time.Time       `json:"paid_at"`
	ReviewedBy        *string          `json:"reviewed_by,omitempty"`
	CommissionRate    *decimal.Decimal `json:"commission_rate,omitempty"`
	CommissionAmount  *decimal.Decimal `json:"commission_amount,omitempty"`
	PayoutAmount      *decimal.Decimal `json:"payout_amount,omitempty"`
}

func (s *Service) toView(ctx context.Context, p *Payment, admin bool) View {
	v := View{ID: p.ID, BookingID: p.BookingID, Status: p.Status, Amount: p.Amount, Currency: p.Currency,
		TransferredAmount: p.TransferredAmount, RefundedAmount: p.RefundedAmount, SenderName: p.SenderName, SenderBank: p.SenderBank,
		TransferDate: p.TransferDate, SubmittedAt: p.SubmittedAt, ReviewedAt: p.ReviewedAt, ReviewNote: p.ReviewNote, PaidAt: p.PaidAt}
	var acct BankAccount
	if err := s.conn(ctx).First(&acct, "id = ?", p.BankAccountID).Error; err == nil {
		v.BankAccount = &acct
	}
	v.ProofURL, _ = s.uploads.SignedURL(ctx, p.ProofFileKey)
	if admin {
		v.ReviewedBy, v.CommissionRate, v.CommissionAmount, v.PayoutAmount = p.ReviewedBy, &p.CommissionRate, &p.CommissionAmount, &p.PayoutAmount
	}
	return v
}

func (s *Service) views(ctx context.Context, list []Payment, admin bool) []View {
	out := make([]View, len(list))
	for i := range list {
		out[i] = s.toView(ctx, &list[i], admin)
	}
	return out
}

// ---- traveller: instructions & proof ----

type Instructions struct {
	BookingID     string          `json:"booking_id"`
	BookingStatus string          `json:"booking_status"`
	Amount        decimal.Decimal `json:"amount"`
	Currency      string          `json:"currency"`
	PayBefore     *time.Time      `json:"pay_before"`
	BankAccounts  []BankAccount   `json:"bank_accounts"`
	LatestPayment *View           `json:"latest_payment"`
	Steps         []string        `json:"steps"`
}

// Instructions tells the traveller how much to transfer, where, and by when.
func (s *Service) Instructions(ctx context.Context, travellerID, bookingID string) (*Instructions, error) {
	b, err := s.bookings.OwnedBy(ctx, travellerID, bookingID)
	if err != nil {
		return nil, err
	}
	accts, err := s.ActiveAccounts(ctx, b.Currency)
	if err != nil {
		return nil, err
	}
	out := &Instructions{BookingID: b.ID, BookingStatus: b.Status, Amount: RoundAmount(b.Currency, b.TotalPrice), Currency: b.Currency,
		BankAccounts: accts, Steps: []string{
			"Transfer nominal persis ke salah satu rekening di atas.",
			"Unggah foto/screenshot bukti transfer sebelum batas waktu.",
			"Admin memverifikasi pembayaran; booking terkonfirmasi setelah disetujui.",
		}}
	if b.Status == booking.StatusPending {
		out.PayBefore = &b.HoldExpiresAt
	}
	var last Payment
	if err := s.conn(ctx).Where("booking_id = ?", bookingID).Order("submitted_at DESC").First(&last).Error; err == nil {
		v := s.toView(ctx, &last, false)
		out.LatestPayment = &v
	}
	return out, nil
}

type SubmitProofRequest struct {
	BankAccountID     string  `json:"bank_account_id" binding:"required,uuid"`
	FileKey           string  `json:"file_key" binding:"required,max=512"`
	SenderName        string  `json:"sender_name" binding:"required,min=2,max=150"`
	SenderBank        string  `json:"sender_bank" binding:"required,min=2,max=100"`
	TransferredAmount float64 `json:"transferred_amount" binding:"required,gt=0"`
	TransferDate      string  `json:"transfer_date" binding:"required,date"`
}

// SubmitProof records a transfer proof. The booking moves to awaiting_verification and keeps its
// seats until an admin approves or rejects it.
func (s *Service) SubmitProof(ctx context.Context, travellerID, bookingID, idemKey string, req SubmitProofRequest) (*View, error) {
	b, err := s.bookings.OwnedBy(ctx, travellerID, bookingID)
	if err != nil {
		return nil, err
	}
	release, ok, err := cache.TryLock(ctx, s.rdb, "payment-proof:"+bookingID, 30*time.Second)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if !ok {
		return nil, apperr.Conflict("PAYMENT_IN_PROGRESS", "Bukti pembayaran sedang diproses, coba lagi sebentar.")
	}
	defer release()

	if idemKey != "" {
		var row struct{ ResourceID *string }
		err := s.conn(ctx).Table("idempotency_keys").Select("resource_id").
			Where("user_id = ? AND scope = ? AND `key` = ?", travellerID, "payment.proof", idemKey).Take(&row).Error
		if err == nil && row.ResourceID != nil {
			var p Payment
			if err := s.conn(ctx).First(&p, "id = ? AND booking_id = ?", *row.ResourceID, bookingID).Error; err == nil {
				v := s.toView(ctx, &p, false)
				return &v, nil
			}
		}
	}
	if b.Status != booking.StatusPending {
		return nil, ErrBookingNotOpen
	}
	acct, err := s.account(ctx, req.BankAccountID)
	if err != nil {
		return nil, err
	}
	if !acct.IsActive || acct.Currency != b.Currency {
		return nil, apperr.Unprocessable("INVALID_BANK_ACCOUNT", "Rekening tujuan tidak tersedia untuk mata uang booking ini.")
	}
	obj, err := s.uploads.Verify(ctx, travellerID, upload.PurposePaymentProof, req.FileKey)
	if err != nil {
		return nil, err
	}
	td, _ := types.ParseDate(req.TransferDate)
	if td.After(time.Now().UTC().Add(24 * time.Hour)) {
		return nil, apperr.ErrValidation.WithDetails("transfer_date tidak boleh di masa depan")
	}
	si, err := s.tours.SeatInfo(ctx, b.TourScheduleID)
	if err != nil {
		return nil, err
	}
	// Commission is snapshotted now so later rate changes don't alter this booking.
	rate, err := s.tours.CommissionRate(ctx, si.TourguideID)
	if err != nil {
		return nil, internal(err)
	}
	now := time.Now().UTC()
	p := &Payment{ID: uuid.NewString(), BookingID: b.ID, Provider: "manual_transfer", BankAccountID: acct.ID,
		Amount: RoundAmount(b.Currency, b.TotalPrice), Currency: b.Currency, TransferredAmount: RoundAmount(b.Currency, decimal.NewFromFloat(req.TransferredAmount)),
		SenderName: strings.TrimSpace(req.SenderName), SenderBank: strings.TrimSpace(req.SenderBank), TransferDate: td, ProofFileKey: obj.Key,
		CommissionRate: rate, Status: StatusSubmitted, SubmittedAt: now}
	err = database.InTx(ctx, s.db, func(ctx context.Context) error {
		if _, err := s.bookings.MarkAwaitingVerification(ctx, b.ID); err != nil {
			return err
		}
		if err := s.conn(ctx).Create(p).Error; err != nil {
			return err
		}
		if idemKey != "" {
			return s.conn(ctx).Exec("INSERT IGNORE INTO idempotency_keys (user_id, scope, `key`, resource_id, created_at) VALUES (?, ?, ?, ?, ?)",
				travellerID, "payment.proof", idemKey, p.ID, now).Error
		}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	s.notifyAdmins(ctx, "Bukti transfer baru", fmt.Sprintf("Bukti transfer %s %s untuk %s menunggu verifikasi.", p.Currency, p.Amount, si.Title),
		map[string]string{"payment_id": p.ID, "booking_id": b.ID})
	v := s.toView(ctx, p, false)
	return &v, nil
}

// notifyAdmins alerts the active admins allowed to verify payments.
func (s *Service) notifyAdmins(ctx context.Context, title, body string, data map[string]string) {
	var ids []string
	q := s.conn(ctx).Table("users").Where("role = ? AND status = ? AND deleted_at IS NULL", authn.RoleAdmin, user.StatusActive)
	cond := s.conn(ctx)
	for _, r := range authn.RolesWith(authn.PermPaymentsWrite) {
		cond = cond.Or("FIND_IN_SET(?, admin_roles) > 0", r)
	}
	if err := q.Where(cond).Pluck("id", &ids).Error; err != nil {
		logger.From(ctx).Warn("load admins for notification failed", "err", err)
		return
	}
	for _, id := range ids {
		s.notify.Send(ctx, id, notification.Message{Type: notification.TypeAccount, Title: title, Body: body, Data: data})
	}
}

func (s *Service) ListForBooking(ctx context.Context, travellerID, bookingID string) ([]View, error) {
	if _, err := s.bookings.OwnedBy(ctx, travellerID, bookingID); err != nil {
		return nil, err
	}
	var list []Payment
	if err := s.conn(ctx).Where("booking_id = ?", bookingID).Order("submitted_at DESC").Find(&list).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	return s.views(ctx, list, false), nil
}

// ---- admin review ----

type ReviewRequest struct {
	Note string `json:"note" binding:"max=500"`
}

type RejectRequest struct {
	Reason string `json:"reason" binding:"required,min=3,max=500"`
}

func (s *Service) lockSubmitted(ctx context.Context, id string) (*Payment, error) {
	var p Payment
	if err := s.conn(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).First(&p, "id = ?", id).Error; err != nil {
		if database.IsNotFound(err) {
			return nil, ErrPaymentNotFound
		}
		return nil, err
	}
	return &p, nil
}

// Approve confirms a transfer after the admin checked the bank statement. It is idempotent:
// repeated or concurrent approvals of the same payment confirm the booking once.
func (s *Service) Approve(ctx context.Context, adminID, paymentID string, req ReviewRequest) (*View, error) {
	var confirmed *booking.Booking
	var p *Payment
	late := false
	err := database.InTx(ctx, s.db, func(ctx context.Context) error {
		var err error
		if p, err = s.lockSubmitted(ctx, paymentID); err != nil {
			return err
		}
		if p.Status == StatusPaid {
			return nil
		}
		if p.Status != StatusSubmitted {
			return ErrNotReviewable
		}
		now := time.Now().UTC()
		commission := RoundAmount(p.Currency, p.Amount.Mul(p.CommissionRate).Div(decimal.NewFromInt(hundred)))
		net := p.Amount.Sub(commission)
		fields := map[string]any{"status": StatusPaid, "paid_at": now, "reviewed_by": adminID, "reviewed_at": now,
			"commission_amount": commission, "payout_amount": net}
		if req.Note != "" {
			fields["review_note"] = req.Note
		}
		if err := s.conn(ctx).Model(p).Updates(fields).Error; err != nil {
			return err
		}
		p.Status, p.PaidAt, p.CommissionAmount, p.PayoutAmount = StatusPaid, &now, commission, net
		b, err := s.bookings.MarkPaid(ctx, p.BookingID)
		if errors.Is(err, booking.ErrNotPayable) {
			// Booking was cancelled while the proof waited; the money goes back in full.
			late = true
			return s.createRefund(ctx, p, p.Amount, decimal.NewFromInt(hundred), "late_payment:100%", "Pembayaran disetujui setelah booking ditutup", adminID, nil)
		}
		if err != nil {
			return err
		}
		si, err := s.tours.SeatInfo(ctx, b.TourScheduleID)
		if err != nil {
			return err
		}
		e := &Earning{ID: uuid.NewString(), TourguideID: si.TourguideID, BookingID: b.ID, PaymentID: p.ID, GrossAmount: p.Amount,
			CommissionAmount: commission, NetAmount: net, Currency: p.Currency, Status: EarningPending}
		if err := s.conn(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(e).Error; err != nil {
			return err
		}
		confirmed = b
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	if confirmed != nil {
		s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.approve_payment", TargetType: "payment", TargetID: paymentID})
		s.notify.Send(ctx, confirmed.TravellerID, notification.Message{Type: notification.TypePaymentSuccess, Title: "Pembayaran diterima",
			Body: "Bukti transfer Anda telah diverifikasi admin.", Data: map[string]string{"booking_id": confirmed.ID}})
		s.bookings.AfterConfirmed(ctx, confirmed)
	}
	if late {
		s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.approve_payment_late", TargetType: "payment", TargetID: paymentID})
	}
	v := s.toView(ctx, p, true)
	return &v, nil
}

// Reject sends the booking back to pending (hold extended) so the traveller can upload a new proof.
func (s *Service) Reject(ctx context.Context, adminID, paymentID string, req RejectRequest) (*View, error) {
	var p *Payment
	var b *booking.Booking
	err := database.InTx(ctx, s.db, func(ctx context.Context) error {
		var err error
		if p, err = s.lockSubmitted(ctx, paymentID); err != nil {
			return err
		}
		if p.Status != StatusSubmitted {
			return ErrNotReviewable
		}
		now := time.Now().UTC()
		if err := s.conn(ctx).Model(p).Updates(map[string]any{"status": StatusRejected, "reviewed_by": adminID, "reviewed_at": now, "review_note": req.Reason}).Error; err != nil {
			return err
		}
		p.Status, p.ReviewNote = StatusRejected, &req.Reason
		b, err = s.bookings.ReopenAfterRejection(ctx, p.BookingID)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.reject_payment", TargetType: "payment", TargetID: paymentID,
		Metadata: map[string]any{"reason": req.Reason}})
	body := "Bukti transfer ditolak: " + req.Reason
	if b.Status == booking.StatusPending {
		body += fmt.Sprintf(". Unggah ulang sebelum %s UTC.", b.HoldExpiresAt.Format("02 Jan 2006 15:04"))
	}
	s.notify.Send(ctx, b.TravellerID, notification.Message{Type: notification.TypePaymentFailure, Title: "Bukti transfer ditolak",
		Body: body, Data: map[string]string{"booking_id": b.ID, "payment_id": p.ID}})
	v := s.toView(ctx, p, true)
	return &v, nil
}

// CancelOpenPayments implements booking.Payments: proofs still under review are closed when the
// booking is cancelled (runs inside the cancellation transaction).
func (s *Service) CancelOpenPayments(ctx context.Context, bookingID string) error {
	return s.conn(ctx).Model(&Payment{}).Where("booking_id = ? AND status = ?", bookingID, StatusSubmitted).
		Updates(map[string]any{"status": StatusRejected, "review_note": "Booking dibatalkan sebelum diverifikasi", "reviewed_at": time.Now().UTC()}).Error
}

// ---- refunds ----

func (s *Service) paidPayment(ctx context.Context, bookingID string, lock bool) (*Payment, error) {
	var p Payment
	q := s.conn(ctx)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := q.Where("booking_id = ? AND status IN ?", bookingID, []string{StatusPaid, StatusPartiallyRefunded}).Order("paid_at DESC").First(&p).Error
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// RefundBooking implements booking.Payments.
func (s *Service) RefundBooking(ctx context.Context, in booking.RefundInput) error {
	p, err := s.paidPayment(ctx, in.BookingID, true)
	if database.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	amount := RoundAmount(p.Currency, p.Amount.Mul(in.Percent).Div(decimal.NewFromInt(hundred)))
	return s.createRefund(ctx, p, amount, in.Percent, in.Tier, in.Reason, in.InitiatedBy, in.Account)
}

// createRefund records a pending manual refund, capped so refunds never exceed the paid amount.
func (s *Service) createRefund(ctx context.Context, p *Payment, amount, percent decimal.Decimal, tier, reason, initiatedBy string, acct *RefundAccount) error {
	if !amount.IsPositive() {
		return nil
	}
	return database.InTx(ctx, s.db, func(ctx context.Context) error {
		var reserved decimal.Decimal
		if err := s.conn(ctx).Model(&RefundRow{}).Select("COALESCE(SUM(amount),0)").
			Where("payment_id = ? AND status IN ?", p.ID, []string{RefundPending, RefundCompleted}).Scan(&reserved).Error; err != nil {
			return err
		}
		remaining := p.Amount.Sub(reserved)
		if !remaining.IsPositive() {
			return apperr.Conflict("ALREADY_REFUNDED", "Pembayaran ini sudah direfund penuh.")
		}
		if amount.GreaterThan(remaining) {
			amount = remaining
		}
		rf := &RefundRow{ID: uuid.NewString(), PaymentID: p.ID, BookingID: p.BookingID, Amount: amount, Currency: p.Currency,
			Percent: percent, PolicyTier: tier, Status: RefundPending}
		if reason != "" {
			rf.Reason = &reason
		}
		if initiatedBy != "" {
			rf.InitiatedByUserID = &initiatedBy
		}
		if acct != nil {
			enc, err := s.encryptAccount(acct)
			if err != nil {
				return err
			}
			rf.DestinationAccountEncrypted = enc
		}
		if err := s.conn(ctx).Create(rf).Error; err != nil {
			return err
		}
		s.audit.Record(ctx, audit.Entry{ActorID: initiatedBy, Action: "payment.refund_requested", TargetType: "refund", TargetID: rf.ID,
			Metadata: map[string]any{"amount": amount.String(), "currency": rf.Currency, "tier": tier, "booking_id": rf.BookingID}})
		return nil
	})
}

func (s *Service) encryptAccount(a *RefundAccount) ([]byte, error) {
	b, _ := json.Marshal(a)
	return s.cipher.Encrypt(string(b))
}

func (s *Service) decryptAccount(b []byte) (*RefundAccount, error) {
	if len(b) == 0 {
		return nil, nil
	}
	raw, err := s.cipher.Decrypt(b)
	if err != nil {
		return nil, err
	}
	var a RefundAccount
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return nil, err
	}
	return &a, nil
}

type RefundView struct {
	RefundRow
	DestinationAccount *RefundAccount `json:"destination_account"`
	AccountProvided    bool           `json:"account_provided"`
	ProofURL           string         `json:"proof_url,omitempty"`
}

func (s *Service) refundView(ctx context.Context, rf *RefundRow, withAccount bool) (*RefundView, error) {
	v := &RefundView{RefundRow: *rf, AccountProvided: len(rf.DestinationAccountEncrypted) > 0}
	if withAccount {
		a, err := s.decryptAccount(rf.DestinationAccountEncrypted)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		v.DestinationAccount = a
	}
	if rf.ProofFileKey != nil {
		v.ProofURL, _ = s.uploads.SignedURL(ctx, *rf.ProofFileKey)
	}
	return v, nil
}

// BookingRefunds lists a traveller's refunds for a booking; the account number is masked.
func (s *Service) BookingRefunds(ctx context.Context, travellerID, bookingID string) ([]RefundView, error) {
	if _, err := s.bookings.OwnedBy(ctx, travellerID, bookingID); err != nil {
		return nil, err
	}
	var rows []RefundRow
	if err := s.conn(ctx).Where("booking_id = ?", bookingID).Order("created_at DESC").Find(&rows).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]RefundView, 0, len(rows))
	for i := range rows {
		v, err := s.refundView(ctx, &rows[i], true)
		if err != nil {
			return nil, err
		}
		if v.DestinationAccount != nil {
			n := v.DestinationAccount.AccountNumber
			if len(n) > 4 {
				n = strings.Repeat("*", len(n)-4) + n[len(n)-4:]
			}
			masked := *v.DestinationAccount
			masked.AccountNumber = n
			v.DestinationAccount = &masked
		}
		out = append(out, *v)
	}
	return out, nil
}

// SetRefundAccount lets the traveller provide/replace the account of their pending refunds (e.g.
// after a guide cancelled the tour).
func (s *Service) SetRefundAccount(ctx context.Context, travellerID, bookingID string, acct RefundAccount) error {
	if _, err := s.bookings.OwnedBy(ctx, travellerID, bookingID); err != nil {
		return err
	}
	enc, err := s.encryptAccount(&acct)
	if err != nil {
		return apperr.Internal(err)
	}
	res := s.conn(ctx).Model(&RefundRow{}).Where("booking_id = ? AND status = ?", bookingID, RefundPending).
		Update("destination_account_encrypted", enc)
	if res.Error != nil {
		return apperr.Internal(res.Error)
	}
	if res.RowsAffected == 0 {
		return apperr.NotFound("NO_PENDING_REFUND", "Tidak ada refund yang menunggu untuk booking ini.")
	}
	s.audit.Record(ctx, audit.Entry{ActorID: travellerID, Action: "refund.account_set", TargetType: "booking", TargetID: bookingID})
	return nil
}

type CompleteRefundRequest struct {
	Reference    string `json:"reference" binding:"required,max=100"`
	ProofFileKey string `json:"proof_file_key" binding:"omitempty,max=512"`
}

// CompleteRefund records that the admin transferred the refund, then updates payment totals, the
// guide ledger and the booking status.
func (s *Service) CompleteRefund(ctx context.Context, adminID, refundID string, req CompleteRefundRequest) (*RefundView, error) {
	var proof *string
	if req.ProofFileKey != "" {
		obj, err := s.uploads.Verify(ctx, adminID, upload.PurposeRefundProof, req.ProofFileKey)
		if err != nil {
			return nil, err
		}
		proof = &obj.Key
	}
	var rf RefundRow
	var travellerID string
	err := database.InTx(ctx, s.db, func(ctx context.Context) error {
		if err := s.conn(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).First(&rf, "id = ?", refundID).Error; err != nil {
			if database.IsNotFound(err) {
				return ErrRefundNotFound
			}
			return err
		}
		if rf.Status != RefundPending {
			return apperr.Unprocessable("REFUND_NOT_PENDING", "Refund ini sudah diproses.")
		}
		if len(rf.DestinationAccountEncrypted) == 0 {
			return apperr.Unprocessable("REFUND_ACCOUNT_MISSING", "Traveller belum mengisi rekening tujuan refund.")
		}
		var p Payment
		if err := s.conn(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).First(&p, "id = ?", rf.PaymentID).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		if err := s.conn(ctx).Model(&rf).Updates(map[string]any{"status": RefundCompleted, "completed_at": now, "completed_by": adminID,
			"reference": req.Reference, "proof_file_key": proof}).Error; err != nil {
			return err
		}
		rf.Status, rf.CompletedAt, rf.Reference, rf.ProofFileKey = RefundCompleted, &now, &req.Reference, proof
		refunded := p.RefundedAmount.Add(rf.Amount)
		status := StatusPartiallyRefunded
		if !refunded.LessThan(p.Amount) {
			status = StatusRefunded
		}
		if err := s.conn(ctx).Model(&p).Updates(map[string]any{"refunded_amount": refunded, "status": status}).Error; err != nil {
			return err
		}
		p.RefundedAmount = refunded
		if err := s.adjustEarning(ctx, &p); err != nil {
			return err
		}
		b, err := s.bookings.Load(ctx, p.BookingID)
		if err != nil {
			return err
		}
		travellerID = b.TravellerID
		// Cancelled bookings and full refunds end the booking; a partial goodwill refund on an active
		// booking leaves it confirmed.
		if b.Status == booking.StatusCancelled || status == StatusRefunded {
			if err := s.bookings.MarkRefunded(ctx, p.BookingID); err != nil {
				return err
			}
		}
		// If the tour already ended, the guide's recomputed share is now payable.
		if si, err := s.tours.SeatInfo(ctx, b.TourScheduleID); err == nil && si.EndsAt.Before(now) {
			return s.EarningsAvailable(ctx, p.BookingID)
		}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.complete_refund", TargetType: "refund", TargetID: refundID,
		Metadata: map[string]any{"reference": req.Reference, "amount": rf.Amount.String()}})
	s.notify.Send(ctx, travellerID, notification.Message{Type: notification.TypeRefundUpdate, Title: "Refund sudah ditransfer",
		Body: fmt.Sprintf("Refund sebesar %s %s telah ditransfer (ref: %s).", rf.Currency, rf.Amount.String(), req.Reference),
		Data: map[string]string{"booking_id": rf.BookingID}})
	return s.refundView(ctx, &rf, false)
}

// adjustEarning recomputes the guide's share from what the platform finally keeps.
func (s *Service) adjustEarning(ctx context.Context, p *Payment) error {
	var e Earning
	err := s.conn(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).First(&e, "booking_id = ?", p.BookingID).Error
	if database.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	retained := p.Amount.Sub(p.RefundedAmount)
	commission := RoundAmount(p.Currency, retained.Mul(p.CommissionRate).Div(decimal.NewFromInt(hundred)))
	net := retained.Sub(commission)
	if e.Status == EarningPaidOut {
		// Money already left the platform; flag for manual reconciliation instead of rewriting history.
		s.audit.Record(ctx, audit.Entry{Action: "payment.earning_clawback_required", TargetType: "guide_earning", TargetID: e.ID,
			Metadata: map[string]any{"booking_id": p.BookingID, "paid_out": e.NetAmount.String(), "should_be": net.String()}})
		return nil
	}
	fields := map[string]any{"gross_amount": retained, "commission_amount": commission, "net_amount": net}
	if !retained.IsPositive() {
		fields["status"] = EarningReversed
	}
	if err := s.conn(ctx).Model(&e).Updates(fields).Error; err != nil {
		return err
	}
	return s.conn(ctx).Model(p).Updates(map[string]any{"commission_amount": commission, "payout_amount": net}).Error
}

// EarningsAvailable implements booking.Payments: a completed tour releases the guide's earning.
func (s *Service) EarningsAvailable(ctx context.Context, bookingID string) error {
	// A refund still to be transferred changes the retained amount: wait until it is completed.
	return s.conn(ctx).Model(&Earning{}).Where("booking_id = ? AND status = ? AND net_amount > 0", bookingID, EarningPending).
		Where("NOT EXISTS (SELECT 1 FROM refunds r WHERE r.booking_id = guide_earnings.booking_id AND r.status = ?)", RefundPending).
		Updates(map[string]any{"status": EarningAvailable, "available_at": time.Now().UTC()}).Error
}

// CleanupIdempotencyKeys drops keys older than a week; clients only retry within minutes.
func (s *Service) CleanupIdempotencyKeys(ctx context.Context) error {
	return s.conn(ctx).Exec("DELETE FROM idempotency_keys WHERE created_at < ?", time.Now().UTC().Add(-7*24*time.Hour)).Error
}

// ---- admin lists ----

type AdminFilter struct {
	Status   string
	From, To *time.Time
	Limit    int
	Offset   int
}

func (s *Service) AdminListPayments(ctx context.Context, f AdminFilter) ([]View, int64, error) {
	q := s.conn(ctx).Model(&Payment{})
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.From != nil {
		q = q.Where("submitted_at >= ?", *f.From)
	}
	if f.To != nil {
		q = q.Where("submitted_at < ?", *f.To)
	}
	var total int64
	q.Count(&total)
	order := "submitted_at DESC"
	if f.Status == StatusSubmitted {
		order = "submitted_at ASC" // review queue: oldest first
	}
	var list []Payment
	if err := q.Order(order).Limit(f.Limit).Offset(f.Offset).Find(&list).Error; err != nil {
		return nil, 0, apperr.Internal(err)
	}
	return s.views(ctx, list, true), total, nil
}

func (s *Service) AdminGetPayment(ctx context.Context, id string) (*View, error) {
	var p Payment
	if err := s.conn(ctx).First(&p, "id = ?", id).Error; err != nil {
		if database.IsNotFound(err) {
			return nil, ErrPaymentNotFound
		}
		return nil, apperr.Internal(err)
	}
	v := s.toView(ctx, &p, true)
	return &v, nil
}

func (s *Service) CountSubmitted(ctx context.Context) int64 {
	var n int64
	s.conn(ctx).Model(&Payment{}).Where("status = ?", StatusSubmitted).Count(&n)
	return n
}

// AdminListRefunds includes decrypted destination accounts; every listing is audited.
func (s *Service) AdminListRefunds(ctx context.Context, adminID, status string, limit, offset int) ([]RefundView, int64, error) {
	q := s.conn(ctx).Model(&RefundRow{})
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var total int64
	q.Count(&total)
	var rows []RefundRow
	if err := q.Order("created_at ASC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, apperr.Internal(err)
	}
	out := make([]RefundView, 0, len(rows))
	for i := range rows {
		v, err := s.refundView(ctx, &rows[i], true)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *v)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.view_refund_accounts", TargetType: "refund", Metadata: map[string]any{"count": len(out)}})
	return out, total, nil
}

type AdminRefundRequest struct {
	Percent float64       `json:"percent" binding:"required,gt=0,max=100"`
	Reason  string        `json:"reason" binding:"required,min=3,max=255"`
	Account RefundAccount `json:"refund_account" binding:"required"`
}

// AdminRefund refunds a paid payment directly (dispute, goodwill), independent of cancellation.
func (s *Service) AdminRefund(ctx context.Context, adminID, paymentID string, req AdminRefundRequest) error {
	return database.InTx(ctx, s.db, func(ctx context.Context) error {
		p, err := s.lockSubmitted(ctx, paymentID)
		if err != nil {
			return err
		}
		if p.Status != StatusPaid && p.Status != StatusPartiallyRefunded {
			return apperr.Unprocessable("PAYMENT_NOT_REFUNDABLE", "Hanya pembayaran berstatus paid yang dapat direfund.")
		}
		pct := decimal.NewFromFloat(req.Percent)
		amount := RoundAmount(p.Currency, p.Amount.Mul(pct).Div(decimal.NewFromInt(hundred)))
		return s.createRefund(ctx, p, amount, pct, fmt.Sprintf("admin_refund:%v%%", req.Percent), req.Reason, adminID, &req.Account)
	})
}

// ---- user.AccountParticipant ----

func (s *Service) ExportUserData(ctx context.Context, userID string) (map[string]any, error) {
	var list []Payment
	err := s.conn(ctx).Joins("JOIN bookings b ON b.id = payments.booking_id").Where("b.traveller_id = ?", userID).
		Select("payments.*").Find(&list).Error
	if err != nil {
		return nil, err
	}
	return map[string]any{"payments": s.views(ctx, list, false)}, nil
}

func (s *Service) CanDeleteUser(ctx context.Context, userID string) error {
	var n int64
	s.conn(ctx).Table("refunds r").Joins("JOIN bookings b ON b.id = r.booking_id").
		Where("b.traveller_id = ? AND r.status = ?", userID, RefundPending).Count(&n)
	if n > 0 {
		return apperr.Unprocessable("HAS_PENDING_REFUND", "Masih ada refund yang belum selesai ditransfer.")
	}
	return nil
}

// AnonymizeUser removes the sender name and transfer proofs; amounts stay for accounting.
func (s *Service) AnonymizeUser(ctx context.Context, userID string) error {
	var keys []string
	s.conn(ctx).Table("payments p").Joins("JOIN bookings b ON b.id = p.booking_id").Where("b.traveller_id = ?", userID).Pluck("p.proof_file_key", &keys)
	for _, k := range keys {
		_ = s.uploads.Delete(ctx, k)
	}
	return s.conn(ctx).Exec("UPDATE payments p JOIN bookings b ON b.id = p.booking_id SET p.sender_name = 'Pengguna Terhapus', p.proof_file_key = '' WHERE b.traveller_id = ?", userID).Error
}
