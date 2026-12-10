// Package country owns countries, destinations, tourist places and crowd patterns (product.md §12–§17).
package country

import (
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/platform/types"
)

type Country struct {
	ID                 string `gorm:"primaryKey"`
	Name               string
	OfficialName       *string
	ISOCode            string `gorm:"column:iso_code"`
	ISO2               string `gorm:"column:iso2"`
	FlagURL            *string
	FlagEmoji          *string
	CallingCode        *string
	Languages          types.JSON[[]string]
	Currency           *string
	Timezone           *string
	ClimateInfo        *string
	CultureNotes       *string
	TransportationInfo *string
	LocalRegulations   *string
	SafetyInfo         *string
	EmergencyNumbers   types.JSON[map[string]string]
	CreatedAt          time.Time
	UpdatedAt          time.Time
	DeletedAt          gorm.DeletedAt
}

type Destination struct {
	ID                 string `gorm:"primaryKey"`
	CountryID          string
	Name               string
	Description        *string
	WeatherInfo        types.JSON[map[string]any]
	TransportationInfo *string
	PhotoURL           *string
	Latitude           *decimal.Decimal
	Longitude          *decimal.Decimal
	Tags               types.JSON[[]string]
	PopularityScore    int
	CreatedAt          time.Time
	UpdatedAt          time.Time
	DeletedAt          gorm.DeletedAt
}

const (
	CrowdActual      = "actual"
	CrowdEstimated   = "estimated"
	CrowdUnavailable = "unavailable"
)

type TouristPlace struct {
	ID              string `gorm:"primaryKey"`
	DestinationID   string
	Name            string
	Category        *string
	Description     *string
	Photos          types.JSON[[]string]
	Address         *string
	Latitude        *decimal.Decimal
	Longitude       *decimal.Decimal
	OpeningHours    types.JSON[map[string]string]
	Rating          *decimal.Decimal
	Website         *string
	ContactPhone    *string
	EstimatedCost   *decimal.Decimal
	CostCurrency    *string
	GooglePlaceID   *string
	CrowdDataSource string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	DeletedAt       gorm.DeletedAt
}

type CrowdPattern struct {
	ID             string `gorm:"primaryKey"`
	TouristPlaceID string
	DayOfWeek      int // 0 = Sunday
	Hour           int
	Level          int // 0-100
	CreatedAt      time.Time
	UpdatedAt      time.Time
}
