// Package trip owns traveller-created trips and their day-by-day itineraries (product.md §10, §27–§29).
package trip

import (
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/platform/types"
)

const (
	StatusPlanning  = "planning"
	StatusUpcoming  = "upcoming"
	StatusOngoing   = "ongoing"
	StatusCompleted = "completed"
	StatusCancelled = "cancelled"

	GeneratedAI     = "ai"
	GeneratedManual = "manual"
)

type Trip struct {
	ID             string               `gorm:"primaryKey" json:"id"`
	TravellerID    string               `json:"traveller_id"`
	CountryID      string               `json:"country_id"`
	DestinationID  *string              `json:"destination_id"`
	Title          string               `json:"title"`
	StartDate      types.Date           `json:"start_date"`
	EndDate        types.Date           `json:"end_date"`
	TravellerCount int                  `json:"traveller_count"`
	BudgetLevel    *string              `json:"budget_level"`
	BudgetAmount   *decimal.Decimal     `json:"budget_amount"`
	BudgetCurrency *string              `json:"budget_currency"`
	Preferences    types.JSON[[]string] `json:"preferences"`
	TravelPurpose  string               `json:"travel_purpose"`
	Status         string               `json:"status"`
	CreatedAt      time.Time            `json:"created_at"`
	UpdatedAt      time.Time            `json:"updated_at"`
	DeletedAt      gorm.DeletedAt       `json:"-"`
}

func (t *Trip) Days() int { return int(t.EndDate.Sub(t.StartDate.Time).Hours()/24) + 1 }

func (t *Trip) Editable() bool {
	return t.Status == StatusPlanning || t.Status == StatusUpcoming || t.Status == StatusOngoing
}

type Itinerary struct {
	ID          string      `gorm:"primaryKey" json:"id"`
	TripID      string      `json:"trip_id"`
	DayNumber   int         `json:"day_number"`
	Date        *types.Date `json:"date"`
	GeneratedBy string      `json:"generated_by"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

type Item struct {
	ID                    string           `gorm:"primaryKey" json:"id"`
	ItineraryID           string           `json:"itinerary_id"`
	OrderIndex            int              `json:"order_index"`
	StartTime             *types.TimeOfDay `json:"start_time"`
	EndTime               *types.TimeOfDay `json:"end_time"`
	Title                 string           `json:"title"`
	TouristPlaceID        *string          `json:"tourist_place_id"`
	BookingID             *string          `json:"booking_id"`
	Latitude              *decimal.Decimal `json:"latitude"`
	Longitude             *decimal.Decimal `json:"longitude"`
	TravelMinutesFromPrev *int             `json:"travel_minutes_from_prev"`
	Notes                 *string          `json:"notes"`
	EditedByUser          bool             `json:"edited_by_user"`
	CreatedAt             time.Time        `json:"created_at"`
	UpdatedAt             time.Time        `json:"updated_at"`
}

func (Item) TableName() string { return "itinerary_items" }
