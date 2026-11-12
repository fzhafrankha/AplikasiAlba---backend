package country

import (
	"github.com/shopspring/decimal"
)

type CountrySummary struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	ISOCode   string  `json:"iso_code"`
	ISO2      string  `json:"iso2"`
	FlagURL   *string `json:"flag_url"`
	FlagEmoji *string `json:"flag_emoji"`
}

type CountryDetail struct {
	CountrySummary
	OfficialName        *string              `json:"official_name"`
	CallingCode         *string              `json:"calling_code"`
	Languages           []string             `json:"languages"`
	Currency            *string              `json:"currency"`
	Timezone            *string              `json:"timezone"`
	ClimateInfo         *string              `json:"climate_info"`
	CultureNotes        *string              `json:"culture_notes"`
	TransportationInfo  *string              `json:"transportation_info"`
	LocalRegulations    *string              `json:"local_regulations"`
	SafetyInfo          *string              `json:"safety_info"`
	EmergencyNumbers    map[string]string    `json:"emergency_numbers"`
	VisaInfo            any                  `json:"visa_info"`
	PopularDestinations []DestinationSummary `json:"popular_destinations"`
}

type DestinationSummary struct {
	ID              string           `json:"id"`
	CountryID       string           `json:"country_id"`
	Name            string           `json:"name"`
	PhotoURL        *string          `json:"photo_url"`
	Tags            []string         `json:"tags"`
	Latitude        *decimal.Decimal `json:"latitude"`
	Longitude       *decimal.Decimal `json:"longitude"`
	PopularityScore int              `json:"popularity_score"`
}

type DestinationDetail struct {
	DestinationSummary
	Description        *string               `json:"description"`
	WeatherInfo        map[string]any        `json:"weather_info"`
	TransportationInfo *string               `json:"transportation_info"`
	Country            CountrySummary        `json:"country"`
	Timezone           *string               `json:"timezone"`
	TouristPlaces      []TouristPlaceSummary `json:"tourist_places"`
	Travel             *TravelInfo           `json:"travel"`
	MapsURL            string                `json:"maps_url,omitempty"`
}

type TravelInfo struct {
	DistanceKm        float64 `json:"distance_km"`
	TravelTimeMinutes int     `json:"travel_time_minutes"`
	Mode              string  `json:"mode"`
}

type TouristPlaceSummary struct {
	ID            string           `json:"id"`
	DestinationID string           `json:"destination_id"`
	Name          string           `json:"name"`
	Category      *string          `json:"category"`
	Photo         *string          `json:"photo"`
	Rating        *decimal.Decimal `json:"rating"`
	Latitude      *decimal.Decimal `json:"latitude"`
	Longitude     *decimal.Decimal `json:"longitude"`
	CrowdSource   string           `json:"crowd_source"`
}

// Crowd always carries source; values are null when unavailable so clients cannot read an empty
// list as "not crowded" (docs/07 §6).
type Crowd struct {
	Source          string       `json:"source"`
	Label           string       `json:"label"`
	CurrentLevel    *string      `json:"current_level"`
	CurrentPercent  *int         `json:"current_percent"`
	TypicalBusyness []CrowdPoint `json:"typical_busyness"`
}

type CrowdPoint struct {
	Hour    string `json:"hour"`
	Percent int    `json:"percent"`
	Level   string `json:"level"`
}

type TouristPlaceDetail struct {
	TouristPlaceSummary
	Description   *string           `json:"description"`
	Photos        []string          `json:"photos"`
	Address       *string           `json:"address"`
	OpeningHours  map[string]string `json:"opening_hours"`
	Website       *string           `json:"website"`
	ContactPhone  *string           `json:"contact_phone"`
	EstimatedCost *decimal.Decimal  `json:"estimated_cost"`
	CostCurrency  *string           `json:"cost_currency"`
	GooglePlaceID *string           `json:"google_place_id"`
	Travel        *TravelInfo       `json:"travel"`
	MapsURL       string            `json:"maps_url,omitempty"`
	DirectionsURL string            `json:"directions_url,omitempty"`
	Crowd         Crowd             `json:"crowd"`
}

// ---- admin requests ----

type CountryRequest struct {
	Name               *string            `json:"name" binding:"omitempty,min=1,max=100"`
	OfficialName       *string            `json:"official_name" binding:"omitempty,max=200"`
	ISOCode            *string            `json:"iso_code" binding:"omitempty,len=3,alpha,uppercase"`
	ISO2               *string            `json:"iso2" binding:"omitempty,len=2,alpha,uppercase"`
	FlagURL            *string            `json:"flag_url" binding:"omitempty,url,max=512"`
	Languages          *[]string          `json:"languages" binding:"omitempty,max=30"`
	Currency           *string            `json:"currency" binding:"omitempty,currency"`
	Timezone           *string            `json:"timezone" binding:"omitempty,timezone"`
	ClimateInfo        *string            `json:"climate_info" binding:"omitempty,max=10000"`
	CultureNotes       *string            `json:"culture_notes" binding:"omitempty,max=10000"`
	TransportationInfo *string            `json:"transportation_info" binding:"omitempty,max=10000"`
	LocalRegulations   *string            `json:"local_regulations" binding:"omitempty,max=10000"`
	SafetyInfo         *string            `json:"safety_info" binding:"omitempty,max=10000"`
	EmergencyNumbers   *map[string]string `json:"emergency_numbers"`
}

type DestinationRequest struct {
	CountryID          *string         `json:"country_id" binding:"omitempty,uuid"`
	Name               *string         `json:"name" binding:"omitempty,min=1,max=100"`
	Description        *string         `json:"description" binding:"omitempty,max=10000"`
	WeatherInfo        *map[string]any `json:"weather_info"`
	TransportationInfo *string         `json:"transportation_info" binding:"omitempty,max=10000"`
	PhotoURL           *string         `json:"photo_url" binding:"omitempty,url,max=512"`
	Latitude           *float64        `json:"latitude" binding:"omitempty,latitude"`
	Longitude          *float64        `json:"longitude" binding:"omitempty,longitude"`
	Tags               *[]string       `json:"tags" binding:"omitempty,max=20,dive,max=30"`
	PopularityScore    *int            `json:"popularity_score" binding:"omitempty,min=0"`
}

type TouristPlaceRequest struct {
	DestinationID *string            `json:"destination_id" binding:"omitempty,uuid"`
	Name          *string            `json:"name" binding:"omitempty,min=1,max=150"`
	Category      *string            `json:"category" binding:"omitempty,max=50"`
	Description   *string            `json:"description" binding:"omitempty,max=10000"`
	Photos        *[]string          `json:"photos" binding:"omitempty,max=20,dive,url"`
	Address       *string            `json:"address" binding:"omitempty,max=255"`
	Latitude      *float64           `json:"latitude" binding:"omitempty,latitude"`
	Longitude     *float64           `json:"longitude" binding:"omitempty,longitude"`
	OpeningHours  *map[string]string `json:"opening_hours"`
	Rating        *float64           `json:"rating" binding:"omitempty,min=0,max=5"`
	Website       *string            `json:"website" binding:"omitempty,url,max=512"`
	ContactPhone  *string            `json:"contact_phone" binding:"omitempty,max=50"`
	EstimatedCost *float64           `json:"estimated_cost" binding:"omitempty,min=0"`
	CostCurrency  *string            `json:"cost_currency" binding:"omitempty,currency"`
	GooglePlaceID *string            `json:"google_place_id" binding:"omitempty,max=255"`
}

type CrowdPatternRequest struct {
	// Patterns replaces the whole weekly pattern. An empty list clears it (source becomes unavailable).
	Patterns []CrowdSlot `json:"patterns" binding:"max=168,dive"`
}

type CrowdSlot struct {
	DayOfWeek int `json:"day_of_week" binding:"min=0,max=6"`
	Hour      int `json:"hour" binding:"min=0,max=23"`
	Level     int `json:"level" binding:"min=0,max=100"`
}
