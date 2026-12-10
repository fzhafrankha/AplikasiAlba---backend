package payment

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm/clause"

	"github.com/zhafran/trevora-backend/internal/notification"
	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/database"
)

// ---- guide earnings & payouts ----

type EarningsSummary struct {
	Currency  string          `json:"currency"`
	Pending   decimal.Decimal `json:"pending"`
	Available decimal.Decimal `json:"available"`
	PaidOut   decimal.Decimal `json:"paid_out"`
}

func (s *Service) earningsSummary(ctx context.Context, guideID string) ([]EarningsSummary, error) {
	var rows []struct {
		Currency string
		Status   string
		Total    decimal.Decimal
	}
	q := s.conn(ctx).Model(&Earning{}).Select("currency, status, SUM(net_amount) AS total").Where("status <> ?", EarningReversed).Group("currency, status")
	if guideID != "" {
		q = q.Where("tourguide_id = ?", guideID)
	}
	if err := q.Scan(&rows).Error; err != nil {
		return nil, err
	}
	by := map[string]*EarningsSummary{}
	var order []string
	for _, r := range rows {
		es, ok := by[r.Currency]
		if !ok {
			es = &EarningsSummary{Currency: r.Currency}
			by[r.Currency] = es
			order = append(order, r.Currency)
		}
		switch r.Status {
		case EarningPending:
			es.Pending = r.Total
		case EarningAvailable:
			es.Available = r.Total
		case EarningPaidOut:
			es.PaidOut = r.Total
		}
	}
	out := make([]EarningsSummary, 0, len(order))
	for _, c := range order {
		out = append(out, *by[c])
	}
	return out, nil
}

type MyEarnings struct {
	Summary  []EarningsSummary `json:"summary"`
	Earnings []Earning         `json:"earnings"`
	Payouts  []Payout          `json:"payouts"`
}

func (s *Service) GuideEarnings(ctx context.Context, userID string, limit, offset int) (*MyEarnings, int64, error) {
	gid, err := s.tours.GuideIDForUser(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	sum, err := s.earningsSummary(ctx, gid)
	if err != nil {
		return nil, 0, apperr.Internal(err)
	}
	q := s.conn(ctx).Model(&Earning{}).Where("tourguide_id = ?", gid)
	var total int64
	q.Count(&total)
	out := &MyEarnings{Summary: sum}
	if err := q.Order("created_at DESC").Limit(limit).Offset(offset).Find(&out.Earnings).Error; err != nil {
		return nil, 0, apperr.Internal(err)
	}
	if err := s.conn(ctx).Where("tourguide_id = ?", gid).Order("created_at DESC").Limit(50).Find(&out.Payouts).Error; err != nil {
		return nil, 0, apperr.Internal(err)
	}
	return out, total, nil
}

type AvailableBalance struct {
	TourguideID string          `json:"tourguide_id"`
	GuideName   string          `json:"guide_name"`
	Currency    string          `json:"currency"`
	Amount      decimal.Decimal `json:"amount"`
	Count       int             `json:"earnings_count"`
}

func (s *Service) AvailableBalances(ctx context.Context) ([]AvailableBalance, error) {
	var rows []AvailableBalance
	err := s.conn(ctx).Model(&Earning{}).Select("tourguide_id, currency, SUM(net_amount) AS amount, COUNT(*) AS count").
		Where("status = ?", EarningAvailable).Group("tourguide_id, currency").Order("amount DESC").Scan(&rows).Error
	if err != nil {
		return nil, apperr.Internal(err)
	}
	for i := range rows {
		if uid, err := s.tours.GuideUserID(ctx, rows[i].TourguideID); err == nil {
			if b, err := s.users.Basics(ctx, []string{uid}); err == nil {
				rows[i].GuideName = b[uid].Name
			}
		}
	}
	return rows, nil
}

type CreatePayoutRequest struct {
	TourguideID string `json:"tourguide_id" binding:"required,uuid"`
	Currency    string `json:"currency" binding:"required,currency"`
	Note        string `json:"note" binding:"max=500"`
}

// CreatePayout bundles all available earnings of a guide in one currency into a pending payout.
func (s *Service) CreatePayout(ctx context.Context, adminID string, req CreatePayoutRequest) (*Payout, error) {
	var po *Payout
	err := database.InTx(ctx, s.db, func(ctx context.Context) error {
		var list []Earning
		if err := s.conn(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("tourguide_id = ? AND currency = ? AND status = ?", req.TourguideID, req.Currency, EarningAvailable).Find(&list).Error; err != nil {
			return err
		}
		if len(list) == 0 {
			return apperr.Unprocessable("NO_AVAILABLE_EARNINGS", "Tidak ada saldo yang tersedia untuk dibayarkan.")
		}
		total := decimal.Zero
		ids := make([]string, len(list))
		for i, e := range list {
			total = total.Add(e.NetAmount)
			ids[i] = e.ID
		}
		po = &Payout{ID: uuid.NewString(), TourguideID: req.TourguideID, Amount: total, Currency: req.Currency, Status: PayoutPending, CreatedBy: adminID}
		if req.Note != "" {
			po.Note = &req.Note
		}
		if err := s.conn(ctx).Create(po).Error; err != nil {
			return err
		}
		return s.conn(ctx).Model(&Earning{}).Where("id IN ?", ids).Updates(map[string]any{"status": EarningPaidOut, "payout_id": po.ID}).Error
	})
	if err != nil {
		return nil, internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.create_payout", TargetType: "payout", TargetID: po.ID,
		Metadata: map[string]any{"amount": po.Amount.String(), "currency": po.Currency, "tourguide_id": po.TourguideID}})
	return po, nil
}

type MarkPayoutPaidRequest struct {
	Reference string `json:"reference" binding:"required,max=100"`
	Note      string `json:"note" binding:"max=500"`
}

func (s *Service) MarkPayoutPaid(ctx context.Context, adminID, id string, req MarkPayoutPaidRequest) (*Payout, error) {
	var po Payout
	err := database.InTx(ctx, s.db, func(ctx context.Context) error {
		if err := s.conn(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).First(&po, "id = ?", id).Error; err != nil {
			return err
		}
		if po.Status != PayoutPending {
			return apperr.Unprocessable("PAYOUT_NOT_PENDING", "Payout tidak dalam status pending.")
		}
		now := time.Now().UTC()
		fields := map[string]any{"status": PayoutPaid, "reference": req.Reference, "paid_at": now}
		if req.Note != "" {
			fields["note"] = req.Note
		}
		po.Status, po.Reference, po.PaidAt = PayoutPaid, &req.Reference, &now
		return s.conn(ctx).Model(&po).Updates(fields).Error
	})
	if database.IsNotFound(err) {
		return nil, apperr.ErrNotFound
	}
	if err != nil {
		return nil, internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.payout_paid", TargetType: "payout", TargetID: id, Metadata: map[string]any{"reference": req.Reference}})
	if uid, err := s.tours.GuideUserID(ctx, po.TourguideID); err == nil {
		s.notify.Send(ctx, uid, notification.Message{Type: notification.TypeAccount, Title: "Pembayaran pendapatan dikirim",
			Body: fmt.Sprintf("Pendapatan sebesar %s %s telah ditransfer (ref: %s).", po.Currency, po.Amount.String(), req.Reference)})
	}
	return &po, nil
}

func (s *Service) CancelPayout(ctx context.Context, adminID, id string) error {
	err := database.InTx(ctx, s.db, func(ctx context.Context) error {
		var po Payout
		if err := s.conn(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).First(&po, "id = ?", id).Error; err != nil {
			return err
		}
		if po.Status != PayoutPending {
			return apperr.Unprocessable("PAYOUT_NOT_PENDING", "Payout tidak dalam status pending.")
		}
		if err := s.conn(ctx).Model(&po).Update("status", PayoutCancelled).Error; err != nil {
			return err
		}
		return s.conn(ctx).Model(&Earning{}).Where("payout_id = ?", id).Updates(map[string]any{"status": EarningAvailable, "payout_id": nil}).Error
	})
	if database.IsNotFound(err) {
		return apperr.ErrNotFound
	}
	if err != nil {
		return internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.payout_cancelled", TargetType: "payout", TargetID: id})
	return nil
}

func (s *Service) ListPayouts(ctx context.Context, guideID, status string, limit, offset int) ([]Payout, int64, error) {
	q := s.conn(ctx).Model(&Payout{})
	if guideID != "" {
		q = q.Where("tourguide_id = ?", guideID)
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var total int64
	q.Count(&total)
	var out []Payout
	if err := q.Order("created_at DESC").Limit(limit).Offset(offset).Find(&out).Error; err != nil {
		return nil, 0, apperr.Internal(err)
	}
	return out, total, nil
}
