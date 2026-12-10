package tourguide

import (
	"time"

	"github.com/shopspring/decimal"

	"github.com/zhafran/trevora-backend/internal/platform/types"
)

type ProfileView struct {
	ID                 string           `json:"id"`
	UserID             string           `json:"user_id"`
	Name               string           `json:"name"`
	PhotoURL           string           `json:"photo_url"`
	Bio                *string          `json:"bio"`
	ExperienceYears    *int             `json:"experience_years"`
	Languages          []string         `json:"languages"`
	Certifications     []string         `json:"certifications"`
	BasePricePerDay    *decimal.Decimal `json:"base_price_per_day"`
	Currency           string           `json:"currency"`
	RatingAvg          decimal.Decimal  `json:"rating_avg"`
	RatingCount        int              `json:"rating_count"`
	VerificationStatus string           `json:"verification_status"`
}

// OwnProfileView is returned to the guide themself.
type OwnProfileView struct {
	ProfileView
	VerificationNote  *string `json:"verification_note"`
	BankAccountMasked *string `json:"bank_account_masked"`
	CommissionRate    *string `json:"commission_rate"`
}

type AdminProfileView struct {
	OwnProfileView
	Email                 string       `json:"email"`
	BankAccount           *BankAccount `json:"bank_account"`
	VerificationDocuments []KYCDocView `json:"verification_documents"`
	VerifiedAt            *time.Time   `json:"verified_at"`
	VerifiedBy            *string      `json:"verified_by"`
}

type KYCDocView struct {
	ID          string    `json:"id"`
	Type        string    `json:"type"`
	ContentType *string   `json:"content_type"`
	URL         string    `json:"url"`
	CreatedAt   time.Time `json:"created_at"`
}

type UpdateProfileRequest struct {
	Bio             *string   `json:"bio" binding:"omitempty,max=5000"`
	ExperienceYears *int      `json:"experience_years" binding:"omitempty,min=0,max=80"`
	Languages       *[]string `json:"languages" binding:"omitempty,max=20,dive,bcp47_language_tag"`
	Certifications  *[]string `json:"certifications" binding:"omitempty,max=20,dive,max=200"`
	BasePricePerDay *float64  `json:"base_price_per_day" binding:"omitempty,min=0"`
	Currency        *string   `json:"currency" binding:"omitempty,currency"`
}

type SubmitVerificationRequest struct {
	Documents   []KYCDocInput `json:"documents" binding:"required,min=1,max=10,dive"`
	BankAccount BankAccount   `json:"bank_account" binding:"required"`
}

type KYCDocInput struct {
	Type    string `json:"type" binding:"required,oneof=id_card certificate other"`
	FileKey string `json:"file_key" binding:"required,max=512"`
}

type VerifyRequest struct {
	Status string `json:"verification_status" binding:"required,oneof=verified rejected"`
	Note   string `json:"note" binding:"max=500"`
}

type CommissionRequest struct {
	// Null resets the guide to the platform default rate.
	CommissionRate *float64 `json:"commission_rate" binding:"omitempty,min=0,max=100"`
}

type ScheduleRequest struct {
	DestinationID   *string  `json:"destination_id" binding:"omitempty,uuid"`
	Title           *string  `json:"title" binding:"omitempty,min=3,max=150"`
	Description     *string  `json:"description" binding:"omitempty,max=10000"`
	Category        *string  `json:"category" binding:"omitempty,max=50"`
	Date            *string  `json:"date" binding:"omitempty,date"`
	StartTime       *string  `json:"start_time" binding:"omitempty,hhmm"`
	EndTime         *string  `json:"end_time" binding:"omitempty,hhmm"`
	Capacity        *int     `json:"capacity" binding:"omitempty,min=1,max=500"`
	Price           *float64 `json:"price" binding:"omitempty,gt=0"`
	Currency        *string  `json:"currency" binding:"omitempty,currency"`
	MeetingPoint    *string  `json:"meeting_point" binding:"omitempty,max=255"`
	MeetingPointLat *float64 `json:"meeting_point_lat" binding:"omitempty,latitude"`
	MeetingPointLng *float64 `json:"meeting_point_lng" binding:"omitempty,longitude"`
}

type CancelScheduleRequest struct {
	Reason string `json:"reason" binding:"required,min=3,max=255"`
}

type ScheduleView struct {
	ID              string           `json:"id"`
	TourguideID     string           `json:"tourguide_id"`
	DestinationID   string           `json:"destination_id"`
	DestinationName string           `json:"destination_name"`
	Title           string           `json:"title"`
	Description     *string          `json:"description"`
	Category        *string          `json:"category"`
	Date            types.Date       `json:"date"`
	StartTime       types.TimeOfDay  `json:"start_time"`
	EndTime         types.TimeOfDay  `json:"end_time"`
	Timezone        string           `json:"timezone"`
	StartsAt        time.Time        `json:"starts_at"`
	EndsAt          time.Time        `json:"ends_at"`
	DurationMinutes int              `json:"duration_minutes"`
	Capacity        int              `json:"capacity"`
	BookedCount     int              `json:"booked_count"`
	Remaining       int              `json:"remaining"`
	Price           decimal.Decimal  `json:"price"`
	Currency        string           `json:"currency"`
	MeetingPoint    *string          `json:"meeting_point"`
	MeetingPointLat *decimal.Decimal `json:"meeting_point_lat"`
	MeetingPointLng *decimal.Decimal `json:"meeting_point_lng"`
	MeetingPointMap string           `json:"meeting_point_maps_url,omitempty"`
	Status          string           `json:"status"`
	CancelledReason *string          `json:"cancelled_reason,omitempty"`
	Guide           *ProfileView     `json:"guide,omitempty"`
}

type GuideSearchResult struct {
	ProfileView
	MatchingSchedules int              `json:"matching_schedules"`
	NextSchedule      *ScheduleView    `json:"next_schedule"`
	MinPrice          *decimal.Decimal `json:"min_price"`
	MinPriceCurrency  *string          `json:"min_price_currency"`
}

type GuidePublicProfile struct {
	ProfileView
	UpcomingSchedules []ScheduleView `json:"upcoming_schedules"`
	Reviews           any            `json:"reviews"`
}
