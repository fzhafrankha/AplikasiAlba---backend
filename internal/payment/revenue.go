package payment

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
)

// ---- revenue ----

type RevenueFilter struct {
	From, To      *time.Time
	TourguideID   string
	DestinationID string
}

type CurrencyRevenue struct {
	Currency        string          `json:"currency"`
	TotalRevenue    decimal.Decimal `json:"total_revenue"`
	Paid            decimal.Decimal `json:"paid"`
	Pending         decimal.Decimal `json:"pending"`
	Refunded        decimal.Decimal `json:"refunded"`
	TotalCommission decimal.Decimal `json:"total_commission"`
	GuidePayouts    decimal.Decimal `json:"guide_payouts"`
}

type TourRevenue struct {
	TourScheduleID string          `json:"tour_schedule_id"`
	Title          string          `json:"title"`
	Currency       string          `json:"currency"`
	Revenue        decimal.Decimal `json:"revenue"`
	Commission     decimal.Decimal `json:"commission"`
}

type GuideRevenue struct {
	TourguideID string          `json:"tourguide_id"`
	Currency    string          `json:"currency"`
	Revenue     decimal.Decimal `json:"revenue"`
	Payout      decimal.Decimal `json:"payout"`
	Commission  decimal.Decimal `json:"commission"`
}

type Revenue struct {
	ByCurrency  []CurrencyRevenue `json:"by_currency"`
	ByTour      []TourRevenue     `json:"by_tour"`
	ByTourGuide []GuideRevenue    `json:"by_tour_guide"`
}

func (s *Service) revenueBase(ctx context.Context, f RevenueFilter) *gorm.DB {
	q := s.conn(ctx).Table("payments p").
		Joins("JOIN bookings b ON b.id = p.booking_id").
		Joins("JOIN tour_schedules ts ON ts.id = b.tour_schedule_id")
	if f.From != nil {
		q = q.Where("p.created_at >= ?", *f.From)
	}
	if f.To != nil {
		q = q.Where("p.created_at < ?", *f.To)
	}
	if f.TourguideID != "" {
		q = q.Where("ts.tourguide_id = ?", f.TourguideID)
	}
	if f.DestinationID != "" {
		q = q.Where("ts.destination_id = ?", f.DestinationID)
	}
	return q
}

// Revenue aggregates per currency; amounts in different currencies are never summed together.
func (s *Service) Revenue(ctx context.Context, f RevenueFilter) (*Revenue, error) {
	out := &Revenue{ByCurrency: []CurrencyRevenue{}, ByTour: []TourRevenue{}, ByTourGuide: []GuideRevenue{}}
	settled := []string{StatusPaid, StatusPartiallyRefunded, StatusRefunded}
	err := s.revenueBase(ctx, f).Select(`p.currency AS currency,
		COALESCE(SUM(CASE WHEN p.status IN ? THEN p.amount ELSE 0 END),0) AS total_revenue,
		COALESCE(SUM(CASE WHEN p.status IN ? THEN p.amount - p.refunded_amount ELSE 0 END),0) AS paid,
		COALESCE(SUM(CASE WHEN p.status = 'submitted' THEN p.amount ELSE 0 END),0) AS pending,
		COALESCE(SUM(p.refunded_amount),0) AS refunded,
		COALESCE(SUM(CASE WHEN p.status IN ? THEN p.commission_amount ELSE 0 END),0) AS total_commission,
		COALESCE(SUM(CASE WHEN p.status IN ? THEN p.payout_amount ELSE 0 END),0) AS guide_payouts`,
		settled, settled, settled, settled).Group("p.currency").Scan(&out.ByCurrency).Error
	if err != nil {
		return nil, apperr.Internal(err)
	}
	err = s.revenueBase(ctx, f).Select(`ts.id AS tour_schedule_id, ts.title AS title, p.currency AS currency,
		SUM(p.amount - p.refunded_amount) AS revenue, SUM(p.commission_amount) AS commission`).
		Where("p.status IN ?", settled).Group("ts.id, ts.title, p.currency").Order("revenue DESC").Limit(50).Scan(&out.ByTour).Error
	if err != nil {
		return nil, apperr.Internal(err)
	}
	err = s.revenueBase(ctx, f).Select(`ts.tourguide_id AS tourguide_id, p.currency AS currency,
		SUM(p.amount - p.refunded_amount) AS revenue, SUM(p.payout_amount) AS payout, SUM(p.commission_amount) AS commission`).
		Where("p.status IN ?", settled).Group("ts.tourguide_id, p.currency").Order("revenue DESC").Limit(50).Scan(&out.ByTourGuide).Error
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return out, nil
}
