// Package settings reads and writes platform-wide configuration stored in system_settings.
package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/database"
)

const (
	KeyCommissionRateDefault = "commission_rate_default"
	KeyRefundPolicy          = "refund_policy"
	KeySupportedCurrencies   = "supported_currencies"
	KeyBookingHoldHours      = "booking_hold_hours"
)

type row struct {
	Key       string          `gorm:"column:key;primaryKey"`
	Value     json.RawMessage `gorm:"type:json"`
	UpdatedBy *string
	UpdatedAt time.Time
}

func (row) TableName() string { return "system_settings" }

type RefundTier struct {
	MinHoursBefore int     `json:"min_hours_before" binding:"min=0"`
	Percent        float64 `json:"percent" binding:"min=0,max=100"`
}

type RefundPolicy struct {
	Tiers []RefundTier `json:"tiers" binding:"required,min=1,dive"`
}

// PercentFor returns the refund percentage for a cancellation hoursBefore the tour starts, plus the
// tier label stored on the refund for traceability.
func (p RefundPolicy) PercentFor(hoursBefore float64) (decimal.Decimal, string) {
	tiers := append([]RefundTier(nil), p.Tiers...)
	sort.Slice(tiers, func(i, j int) bool { return tiers[i].MinHoursBefore > tiers[j].MinHoursBefore })
	for _, t := range tiers {
		if hoursBefore >= float64(t.MinHoursBefore) {
			return decimal.NewFromFloat(t.Percent), fmt.Sprintf(">=%dh:%v%%", t.MinHoursBefore, t.Percent)
		}
	}
	return decimal.Zero, "none:0%"
}

type Service struct{ db *gorm.DB }

func New(db *gorm.DB) *Service { return &Service{db: db} }

func (s *Service) get(ctx context.Context, key string, dst any) error {
	var r row
	if err := database.Conn(ctx, s.db).First(&r, "`key` = ?", key).Error; err != nil {
		return fmt.Errorf("load setting %s: %w", key, err)
	}
	return json.Unmarshal(r.Value, dst)
}

func (s *Service) Set(ctx context.Context, key string, v any, adminID string) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	r := row{Key: key, Value: b, UpdatedBy: &adminID, UpdatedAt: time.Now().UTC()}
	return database.Conn(ctx, s.db).Clauses(clause.OnConflict{UpdateAll: true}).Create(&r).Error
}

func (s *Service) All(ctx context.Context) (map[string]json.RawMessage, error) {
	var rows []row
	if err := database.Conn(ctx, s.db).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]json.RawMessage, len(rows))
	for _, r := range rows {
		out[r.Key] = r.Value
	}
	return out, nil
}

func (s *Service) DefaultCommissionRate(ctx context.Context) (decimal.Decimal, error) {
	var v decimal.Decimal
	err := s.get(ctx, KeyCommissionRateDefault, &v)
	return v, err
}

func (s *Service) RefundPolicy(ctx context.Context) (RefundPolicy, error) {
	var p RefundPolicy
	err := s.get(ctx, KeyRefundPolicy, &p)
	return p, err
}

func (s *Service) SupportedCurrencies(ctx context.Context) ([]string, error) {
	var v []string
	err := s.get(ctx, KeySupportedCurrencies, &v)
	return v, err
}

func (s *Service) BookingHold(ctx context.Context) (time.Duration, error) {
	var h int
	if err := s.get(ctx, KeyBookingHoldHours, &h); err != nil {
		return 0, err
	}
	return time.Duration(h) * time.Hour, nil
}

func (s *Service) EnsureCurrencySupported(ctx context.Context, cur string) error {
	list, err := s.SupportedCurrencies(ctx)
	if err != nil {
		return err
	}
	if slices.Contains(list, cur) {
		return nil
	}
	return apperr.Unprocessable("CURRENCY_NOT_SUPPORTED", "Mata uang tidak didukung.").WithDetails(map[string]any{"supported": list})
}
