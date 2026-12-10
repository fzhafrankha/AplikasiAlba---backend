// Package tourguide owns tour guide profiles, KYC verification and tour schedules (product.md §21–§23, §36).
package tourguide

import (
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/platform/types"
)

const (
	VerificationUnsubmitted = "unsubmitted"
	VerificationPending     = "pending"
	VerificationVerified    = "verified"
	VerificationRejected    = "rejected"

	ScheduleDraft     = "draft"
	SchedulePublished = "published"
	ScheduleFull      = "full"
	ScheduleCancelled = "cancelled"
	ScheduleCompleted = "completed"
)

type Profile struct {
	ID                   string               `gorm:"primaryKey" json:"id"`
	UserID               string               `json:"user_id"`
	Bio                  *string              `json:"bio"`
	ExperienceYears      *int                 `json:"experience_years"`
	Languages            types.JSON[[]string] `json:"languages"`
	Certifications       types.JSON[[]string] `json:"certifications"`
	BasePricePerDay      *decimal.Decimal     `json:"base_price_per_day"`
	Currency             string               `json:"currency"`
	RatingAvg            decimal.Decimal      `json:"rating_avg"`
	RatingCount          int                  `json:"rating_count"`
	CommissionRate       *decimal.Decimal     `json:"commission_rate"`
	BankAccountEncrypted []byte               `json:"-"`
	VerificationStatus   string               `json:"verification_status"`
	VerificationNote     *string              `json:"verification_note"`
	VerifiedAt           *time.Time           `json:"verified_at"`
	VerifiedBy           *string              `json:"verified_by"`
	CreatedAt            time.Time            `json:"created_at"`
	UpdatedAt            time.Time            `json:"updated_at"`
}

func (Profile) TableName() string { return "tourguide_profiles" }

type VerificationDocument struct {
	ID          string         `gorm:"primaryKey" json:"id"`
	TourguideID string         `json:"tourguide_id"`
	Type        string         `json:"type"`
	FileKey     string         `json:"file_key"`
	ContentType *string        `json:"content_type"`
	CreatedAt   time.Time      `json:"created_at"`
	DeletedAt   gorm.DeletedAt `json:"-"`
}

func (VerificationDocument) TableName() string { return "tourguide_verification_documents" }

type Schedule struct {
	ID              string           `gorm:"primaryKey" json:"id"`
	TourguideID     string           `json:"tourguide_id"`
	DestinationID   string           `json:"destination_id"`
	Title           string           `json:"title"`
	Description     *string          `json:"description"`
	Category        *string          `json:"category"`
	Date            types.Date       `json:"date"`
	StartTime       types.TimeOfDay  `json:"start_time"`
	EndTime         types.TimeOfDay  `json:"end_time"`
	Timezone        string           `json:"timezone"`
	StartsAt        time.Time        `json:"starts_at"`
	EndsAt          time.Time        `json:"ends_at"`
	Capacity        int              `json:"capacity"`
	BookedCount     int              `json:"booked_count"`
	Price           decimal.Decimal  `json:"price"`
	Currency        string           `json:"currency"`
	MeetingPoint    *string          `json:"meeting_point"`
	MeetingPointLat *decimal.Decimal `json:"meeting_point_lat"`
	MeetingPointLng *decimal.Decimal `json:"meeting_point_lng"`
	Status          string           `json:"status"`
	CancelledReason *string          `json:"cancelled_reason"`
	CreatedAt       time.Time        `json:"created_at"`
	UpdatedAt       time.Time        `json:"updated_at"`
	DeletedAt       gorm.DeletedAt   `json:"-"`
}

func (Schedule) TableName() string { return "tour_schedules" }

func (s *Schedule) Remaining() int { return s.Capacity - s.BookedCount }

type BankAccount struct {
	BankName      string `json:"bank_name" binding:"required,max=100"`
	AccountNumber string `json:"account_number" binding:"required,max=50"`
	AccountHolder string `json:"account_holder" binding:"required,max=150"`
	SwiftCode     string `json:"swift_code,omitempty" binding:"omitempty,max=20"`
	Country       string `json:"country,omitempty" binding:"omitempty,len=2"`
}
