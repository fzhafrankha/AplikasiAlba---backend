// Package booking owns bookings and reviews and enforces the booking state machine (docs/07 §1).
package booking

import (
	"time"

	"github.com/shopspring/decimal"
)

const (
	StatusPending              = "pending"
	StatusAwaitingVerification = "awaiting_verification"
	StatusPaid                 = "paid"
	StatusConfirmed            = "confirmed"
	StatusCompleted            = "completed"
	StatusCancelled            = "cancelled"
	StatusRefunded             = "refunded"
	StatusFailed               = "failed"

	ByTraveller = "traveller"
	ByGuide     = "tour_guide"
	ByAdmin     = "admin"
	BySystem    = "system"
)

// activeStatuses hold seats.
var activeStatuses = []string{StatusPending, StatusAwaitingVerification, StatusPaid, StatusConfirmed}

type Booking struct {
	ID               string          `gorm:"primaryKey" json:"id"`
	TourScheduleID   string          `json:"tour_schedule_id"`
	TravellerID      string          `json:"traveller_id"`
	TripID           *string         `json:"trip_id"`
	ParticipantCount int             `json:"participant_count"`
	UnitPrice        decimal.Decimal `json:"unit_price"`
	TotalPrice       decimal.Decimal `json:"total_price"`
	Currency         string          `json:"currency"`
	Status           string          `json:"status"`
	HoldExpiresAt    time.Time       `json:"hold_expires_at"`
	CancelledReason  *string         `json:"cancelled_reason"`
	CancelledBy      *string         `json:"cancelled_by"`
	CancelledAt      *time.Time      `json:"cancelled_at"`
	ConfirmedAt      *time.Time      `json:"confirmed_at"`
	CompletedAt      *time.Time      `json:"completed_at"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

func (b *Booking) HoldsSeats() bool {
	for _, s := range activeStatuses {
		if b.Status == s {
			return true
		}
	}
	return false
}

type Review struct {
	ID          string    `gorm:"primaryKey" json:"id"`
	BookingID   string    `json:"booking_id"`
	TravellerID string    `json:"traveller_id"`
	TourguideID string    `json:"tourguide_id"`
	Rating      int       `json:"rating"`
	Comment     *string   `json:"comment"`
	CreatedAt   time.Time `json:"created_at"`
}
