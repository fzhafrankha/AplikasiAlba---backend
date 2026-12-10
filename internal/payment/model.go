// Package payment implements manual bank-transfer payments (proof upload + admin review), manual
// refunds, the guide earnings ledger, manual payouts and revenue reporting (product.md §26, §41).
package payment

import (
	"time"

	"github.com/shopspring/decimal"

	"github.com/zhafran/trevora-backend/internal/booking"
	"github.com/zhafran/trevora-backend/internal/platform/types"
)

const (
	StatusSubmitted         = "submitted"
	StatusPaid              = "paid"
	StatusRejected          = "rejected"
	StatusRefunded          = "refunded"
	StatusPartiallyRefunded = "partially_refunded"

	RefundPending   = "pending"
	RefundCompleted = "completed"
	RefundCancelled = "cancelled"

	EarningPending   = "pending"
	EarningAvailable = "available"
	EarningPaidOut   = "paid_out"
	EarningReversed  = "reversed"

	PayoutPending   = "pending"
	PayoutPaid      = "paid"
	PayoutCancelled = "cancelled"
)

type BankAccount struct {
	ID            string    `gorm:"primaryKey" json:"id"`
	BankName      string    `json:"bank_name"`
	AccountNumber string    `json:"account_number"`
	AccountHolder string    `json:"account_holder"`
	Currency      string    `json:"currency"`
	SwiftCode     *string   `json:"swift_code"`
	Notes         *string   `json:"notes"`
	IsActive      bool      `json:"is_active"`
	DisplayOrder  int       `json:"display_order"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (BankAccount) TableName() string { return "platform_bank_accounts" }

type Payment struct {
	ID                string          `gorm:"primaryKey" json:"id"`
	BookingID         string          `json:"booking_id"`
	Provider          string          `json:"provider"`
	BankAccountID     string          `json:"bank_account_id"`
	Amount            decimal.Decimal `json:"amount"`
	Currency          string          `json:"currency"`
	TransferredAmount decimal.Decimal `json:"transferred_amount"`
	SenderName        string          `json:"sender_name"`
	SenderBank        string          `json:"sender_bank"`
	TransferDate      types.Date      `json:"transfer_date"`
	ProofFileKey      string          `json:"-"`
	CommissionRate    decimal.Decimal `json:"commission_rate"`
	CommissionAmount  decimal.Decimal `json:"commission_amount"`
	PayoutAmount      decimal.Decimal `json:"payout_amount"`
	RefundedAmount    decimal.Decimal `json:"refunded_amount"`
	Status            string          `json:"status"`
	SubmittedAt       time.Time       `json:"submitted_at"`
	ReviewedBy        *string         `json:"reviewed_by"`
	ReviewedAt        *time.Time      `json:"reviewed_at"`
	ReviewNote        *string         `json:"review_note"`
	PaidAt            *time.Time      `json:"paid_at"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

type RefundRow struct {
	ID                          string          `gorm:"primaryKey" json:"id"`
	PaymentID                   string          `json:"payment_id"`
	BookingID                   string          `json:"booking_id"`
	Amount                      decimal.Decimal `json:"amount"`
	Currency                    string          `json:"currency"`
	Percent                     decimal.Decimal `json:"percent"`
	PolicyTier                  string          `json:"policy_tier"`
	Reason                      *string         `json:"reason"`
	InitiatedByUserID           *string         `json:"initiated_by_user_id"`
	DestinationAccountEncrypted []byte          `json:"-"`
	Status                      string          `json:"status"`
	Reference                   *string         `json:"reference"`
	ProofFileKey                *string         `json:"-"`
	CompletedBy                 *string         `json:"completed_by"`
	CompletedAt                 *time.Time      `json:"completed_at"`
	CreatedAt                   time.Time       `json:"created_at"`
	UpdatedAt                   time.Time       `json:"updated_at"`
}

func (RefundRow) TableName() string { return "refunds" }

type Earning struct {
	ID               string          `gorm:"primaryKey" json:"id"`
	TourguideID      string          `json:"tourguide_id"`
	BookingID        string          `json:"booking_id"`
	PaymentID        string          `json:"payment_id"`
	GrossAmount      decimal.Decimal `json:"gross_amount"`
	CommissionAmount decimal.Decimal `json:"commission_amount"`
	NetAmount        decimal.Decimal `json:"net_amount"`
	Currency         string          `json:"currency"`
	Status           string          `json:"status"`
	AvailableAt      *time.Time      `json:"available_at"`
	PayoutID         *string         `json:"payout_id"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

func (Earning) TableName() string { return "guide_earnings" }

type Payout struct {
	ID          string          `gorm:"primaryKey" json:"id"`
	TourguideID string          `json:"tourguide_id"`
	Amount      decimal.Decimal `json:"amount"`
	Currency    string          `json:"currency"`
	Status      string          `json:"status"`
	Reference   *string         `json:"reference"`
	Note        *string         `json:"note"`
	CreatedBy   string          `json:"created_by"`
	PaidAt      *time.Time      `json:"paid_at"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// RefundAccount is where an admin sends a refund; stored encrypted on the refund row.
type RefundAccount = booking.RefundAccount

var zeroDecimalCurrencies = map[string]bool{"IDR": true, "VND": true, "JPY": true, "KRW": true}

// RoundAmount rounds to the currency's minor unit; IDR and similar have none.
func RoundAmount(currency string, d decimal.Decimal) decimal.Decimal {
	if zeroDecimalCurrencies[currency] {
		return d.Round(0)
	}
	return d.Round(2)
}

func IsZeroDecimal(currency string) bool { return zeroDecimalCurrencies[currency] }
