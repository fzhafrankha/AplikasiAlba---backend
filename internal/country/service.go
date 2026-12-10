package country

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/types"
)

var (
	ErrCountryNotFound     = apperr.NotFound("COUNTRY_NOT_FOUND", "Negara tidak ditemukan.")
	ErrDestinationNotFound = apperr.NotFound("DESTINATION_NOT_FOUND", "Destinasi tidak ditemukan.")
	ErrPlaceNotFound       = apperr.NotFound("TOURIST_PLACE_NOT_FOUND", "Tempat wisata tidak ditemukan.")
)

// TravelEstimator is implemented by the maps module (Google Routes).
type TravelEstimator interface {
	Travel(ctx context.Context, fromLat, fromLng, toLat, toLng float64) (*TravelInfo, error)
}

// VisaLookup is implemented by the visa module.
type VisaLookup interface {
	Summary(ctx context.Context, destinationCountryID, nationalityCountryID string) (any, error)
}

// ActiveSchedules lets deletion of a destination be refused while tours still use it.
type ActiveSchedules interface {
	CountActiveForDestination(ctx context.Context, destinationID string) (int64, error)
}

type Service struct {
	repo      *Repository
	db        *gorm.DB
	audit     *audit.Logger
	travel    TravelEstimator
	visa      VisaLookup
	schedules ActiveSchedules
}

func NewService(repo *Repository, db *gorm.DB, audit *audit.Logger) *Service {
	return &Service{repo: repo, db: db, audit: audit}
}

func (s *Service) SetTravelEstimator(t TravelEstimator) { s.travel = t }
func (s *Service) SetVisaLookup(v VisaLookup)           { s.visa = v }
func (s *Service) SetActiveSchedules(a ActiveSchedules) { s.schedules = a }

func notFound(err error, nf *apperr.Error) error {
	if database.IsNotFound(err) {
		return nf
	}
	return apperr.Internal(err)
}

// ---- views ----

func countrySummary(c *Country) CountrySummary {
	return CountrySummary{ID: c.ID, Name: c.Name, ISOCode: c.ISOCode, ISO2: c.ISO2, FlagURL: c.FlagURL, FlagEmoji: c.FlagEmoji}
}

func destinationSummary(d *Destination) DestinationSummary {
	tags := d.Tags.V
	if tags == nil {
		tags = []string{}
	}
	return DestinationSummary{ID: d.ID, CountryID: d.CountryID, Name: d.Name, PhotoURL: d.PhotoURL, Tags: tags,
		Latitude: d.Latitude, Longitude: d.Longitude, PopularityScore: d.PopularityScore}
}

func placeSummary(p *TouristPlace) TouristPlaceSummary {
	v := TouristPlaceSummary{ID: p.ID, DestinationID: p.DestinationID, Name: p.Name, Category: p.Category, Rating: p.Rating,
		Latitude: p.Latitude, Longitude: p.Longitude, CrowdSource: p.CrowdDataSource}
	if len(p.Photos.V) > 0 {
		v.Photo = &p.Photos.V[0]
	}
	return v
}

// ---- countries ----

func (s *Service) ListCountries(ctx context.Context, search string) ([]CountrySummary, error) {
	list, err := s.repo.ListCountries(ctx, strings.TrimSpace(search))
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]CountrySummary, len(list))
	for i := range list {
		out[i] = countrySummary(&list[i])
	}
	return out, nil
}

func (s *Service) GetCountry(ctx context.Context, id, nationalityID string) (*CountryDetail, error) {
	c, err := s.repo.Country(ctx, id)
	if err != nil {
		return nil, notFound(err, ErrCountryNotFound)
	}
	pop, err := s.repo.PopularDestinations(ctx, id, 10)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	d := &CountryDetail{
		CountrySummary: countrySummary(c), OfficialName: c.OfficialName, CallingCode: c.CallingCode, Languages: c.Languages.V,
		Currency: c.Currency, Timezone: c.Timezone, ClimateInfo: c.ClimateInfo, CultureNotes: c.CultureNotes,
		TransportationInfo: c.TransportationInfo, LocalRegulations: c.LocalRegulations, SafetyInfo: c.SafetyInfo,
		EmergencyNumbers: c.EmergencyNumbers.V, PopularDestinations: make([]DestinationSummary, len(pop)),
	}
	for i := range pop {
		d.PopularDestinations[i] = destinationSummary(&pop[i])
	}
	if s.visa != nil && nationalityID != "" && nationalityID != id {
		d.VisaInfo, _ = s.visa.Summary(ctx, id, nationalityID)
	}
	return d, nil
}

func (s *Service) CountryExists(ctx context.Context, id string) error {
	if _, err := s.repo.Country(ctx, id); err != nil {
		return notFound(err, ErrCountryNotFound)
	}
	return nil
}

func (s *Service) CountryTimezone(ctx context.Context, id string) (*time.Location, error) {
	c, err := s.repo.Country(ctx, id)
	if err != nil {
		return nil, notFound(err, ErrCountryNotFound)
	}
	return loadTZ(types.Deref(c.Timezone)), nil
}

func loadTZ(name string) *time.Location {
	if name == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return loc
}

// CountryNames maps ids to names, used by other modules for display.
func (s *Service) CountryNames(ctx context.Context, ids []string) (map[string]string, error) {
	list, err := s.repo.CountriesByIDs(ctx, ids)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make(map[string]string, len(list))
	for _, c := range list {
		out[c.ID] = c.Name
	}
	return out, nil
}

// ---- destinations ----

func (s *Service) ListDestinations(ctx context.Context, f DestinationFilter) ([]DestinationSummary, int64, error) {
	list, total, err := s.repo.ListDestinations(ctx, f)
	if err != nil {
		return nil, 0, apperr.Internal(err)
	}
	out := make([]DestinationSummary, len(list))
	for i := range list {
		out[i] = destinationSummary(&list[i])
	}
	return out, total, nil
}

type Point struct{ Lat, Lng float64 }

func (s *Service) estimate(ctx context.Context, from *Point, lat, lng *decimal.Decimal) *TravelInfo {
	if from == nil || lat == nil || lng == nil || s.travel == nil {
		return nil
	}
	t, err := s.travel.Travel(ctx, from.Lat, from.Lng, lat.InexactFloat64(), lng.InexactFloat64())
	if err != nil {
		return nil
	}
	return t
}

func mapsURL(lat, lng *decimal.Decimal) string {
	if lat == nil || lng == nil {
		return ""
	}
	return fmt.Sprintf("https://www.google.com/maps/search/?api=1&query=%s,%s", lat.String(), lng.String())
}

func directionsURL(lat, lng *decimal.Decimal) string {
	if lat == nil || lng == nil {
		return ""
	}
	return fmt.Sprintf("https://www.google.com/maps/dir/?api=1&destination=%s,%s", lat.String(), lng.String())
}

func (s *Service) GetDestination(ctx context.Context, id string, from *Point) (*DestinationDetail, error) {
	d, err := s.repo.Destination(ctx, id)
	if err != nil {
		return nil, notFound(err, ErrDestinationNotFound)
	}
	c, err := s.repo.Country(ctx, d.CountryID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	places, _, err := s.repo.ListPlaces(ctx, PlaceFilter{DestinationID: id, Limit: 20})
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := &DestinationDetail{
		DestinationSummary: destinationSummary(d), Description: d.Description, WeatherInfo: d.WeatherInfo.V,
		TransportationInfo: d.TransportationInfo, Country: countrySummary(c), Timezone: c.Timezone,
		TouristPlaces: make([]TouristPlaceSummary, len(places)), Travel: s.estimate(ctx, from, d.Latitude, d.Longitude),
		MapsURL: mapsURL(d.Latitude, d.Longitude),
	}
	for i := range places {
		out.TouristPlaces[i] = placeSummary(&places[i])
	}
	return out, nil
}

type DestinationInfo struct {
	ID        string
	CountryID string
	Name      string
	Timezone  *time.Location
	Lat, Lng  *decimal.Decimal
}

// DestinationInfo is used by tour schedules and trips to validate and localize times.
func (s *Service) DestinationInfo(ctx context.Context, id string) (*DestinationInfo, error) {
	d, err := s.repo.Destination(ctx, id)
	if err != nil {
		return nil, notFound(err, ErrDestinationNotFound)
	}
	loc, err := s.CountryTimezone(ctx, d.CountryID)
	if err != nil {
		return nil, err
	}
	return &DestinationInfo{ID: d.ID, CountryID: d.CountryID, Name: d.Name, Timezone: loc, Lat: d.Latitude, Lng: d.Longitude}, nil
}

func (s *Service) DestinationNames(ctx context.Context, ids []string) (map[string]string, error) {
	list, err := s.repo.DestinationsByIDs(ctx, ids)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make(map[string]string, len(list))
	for _, d := range list {
		out[d.ID] = d.Name
	}
	return out, nil
}

// ---- tourist places ----

func (s *Service) ListPlaces(ctx context.Context, f PlaceFilter) ([]TouristPlaceSummary, int64, error) {
	list, total, err := s.repo.ListPlaces(ctx, f)
	if err != nil {
		return nil, 0, apperr.Internal(err)
	}
	out := make([]TouristPlaceSummary, len(list))
	for i := range list {
		out[i] = placeSummary(&list[i])
	}
	return out, total, nil
}

func (s *Service) GetPlace(ctx context.Context, id string, from *Point) (*TouristPlaceDetail, error) {
	p, err := s.repo.Place(ctx, id)
	if err != nil {
		return nil, notFound(err, ErrPlaceNotFound)
	}
	d, err := s.repo.Destination(ctx, p.DestinationID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	loc, _ := s.CountryTimezone(ctx, d.CountryID)
	crowd, err := s.crowdFor(ctx, p, loc, time.Now())
	if err != nil {
		return nil, err
	}
	photos := p.Photos.V
	if photos == nil {
		photos = []string{}
	}
	return &TouristPlaceDetail{
		TouristPlaceSummary: placeSummary(p), Description: p.Description, Photos: photos, Address: p.Address,
		OpeningHours: p.OpeningHours.V, Website: p.Website, ContactPhone: p.ContactPhone, EstimatedCost: p.EstimatedCost,
		CostCurrency: p.CostCurrency, GooglePlaceID: p.GooglePlaceID, Travel: s.estimate(ctx, from, p.Latitude, p.Longitude),
		MapsURL: mapsURL(p.Latitude, p.Longitude), DirectionsURL: directionsURL(p.Latitude, p.Longitude), Crowd: *crowd,
	}, nil
}

// PlaceInfo is the planning view of a place consumed by the AI and itinerary modules.
type PlaceInfo struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Category      string            `json:"category,omitempty"`
	Latitude      *decimal.Decimal  `json:"latitude,omitempty"`
	Longitude     *decimal.Decimal  `json:"longitude,omitempty"`
	OpeningHours  map[string]string `json:"opening_hours,omitempty"`
	Rating        *decimal.Decimal  `json:"rating,omitempty"`
	EstimatedCost *decimal.Decimal  `json:"estimated_cost,omitempty"`
	CostCurrency  *string           `json:"cost_currency,omitempty"`
	// Crowd is nil when no data exists so the AI is never handed invented busyness.
	Crowd *Crowd `json:"crowd"`
}

func (s *Service) PlacesForPlanning(ctx context.Context, destinationID string, limit int, day time.Time) ([]PlaceInfo, error) {
	places, _, err := s.repo.ListPlaces(ctx, PlaceFilter{DestinationID: destinationID, Limit: limit})
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return s.placeInfos(ctx, places, day)
}

func (s *Service) PlacesByIDs(ctx context.Context, ids []string) ([]PlaceInfo, error) {
	places, err := s.repo.PlacesByIDs(ctx, ids)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return s.placeInfos(ctx, places, time.Now())
}

func (s *Service) placeInfos(ctx context.Context, places []TouristPlace, day time.Time) ([]PlaceInfo, error) {
	ids := make([]string, len(places))
	for i, p := range places {
		ids[i] = p.ID
	}
	patterns, err := s.repo.CrowdPatterns(ctx, ids)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	byPlace := map[string][]CrowdPattern{}
	for _, cp := range patterns {
		byPlace[cp.TouristPlaceID] = append(byPlace[cp.TouristPlaceID], cp)
	}
	out := make([]PlaceInfo, len(places))
	for i := range places {
		p := &places[i]
		info := PlaceInfo{ID: p.ID, Name: p.Name, Category: types.Deref(p.Category), Latitude: p.Latitude, Longitude: p.Longitude,
			OpeningHours: p.OpeningHours.V, Rating: p.Rating, EstimatedCost: p.EstimatedCost, CostCurrency: p.CostCurrency}
		if c := buildCrowd(p.CrowdDataSource, byPlace[p.ID], day); c.Source != CrowdUnavailable {
			info.Crowd = &c
		}
		out[i] = info
	}
	return out, nil
}

// ---- crowd ----

func crowdLevel(pct int) string {
	switch {
	case pct < 35:
		return "low"
	case pct < 65:
		return "medium"
	case pct < 85:
		return "high"
	default:
		return "very_high"
	}
}

func (s *Service) crowdFor(ctx context.Context, p *TouristPlace, loc *time.Location, now time.Time) (*Crowd, error) {
	patterns, err := s.repo.CrowdPatterns(ctx, []string{p.ID})
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if loc == nil {
		loc = time.UTC
	}
	c := buildCrowd(p.CrowdDataSource, patterns, now.In(loc))
	return &c, nil
}

// buildCrowd turns stored patterns into the API shape for the local day/hour of at. There is no
// live provider yet, so "actual" is never produced here.
func buildCrowd(source string, patterns []CrowdPattern, at time.Time) Crowd {
	if source == CrowdUnavailable || len(patterns) == 0 {
		return Crowd{Source: CrowdUnavailable, Label: "Data Tidak Tersedia"}
	}
	dow := int(at.Weekday())
	c := Crowd{Source: CrowdEstimated, TypicalBusyness: []CrowdPoint{}}
	for _, cp := range patterns {
		if cp.DayOfWeek != dow {
			continue
		}
		pt := CrowdPoint{Hour: fmt.Sprintf("%02d:00", cp.Hour), Percent: cp.Level, Level: crowdLevel(cp.Level)}
		c.TypicalBusyness = append(c.TypicalBusyness, pt)
		if cp.Hour == at.Hour() {
			lvl, pct := pt.Level, pt.Percent
			c.CurrentLevel, c.CurrentPercent = &lvl, &pct
		}
	}
	if len(c.TypicalBusyness) == 0 {
		return Crowd{Source: CrowdUnavailable, Label: "Data Tidak Tersedia"}
	}
	c.Label = "Perkiraan"
	if c.CurrentLevel != nil {
		c.Label = "Perkiraan: " + *c.CurrentLevel
	}
	return c
}

// ---- admin CMS ----

func setStr(fields map[string]any, col string, v *string) {
	if v != nil {
		fields[col] = strings.TrimSpace(*v)
	}
}

func decPtr(f *float64) *decimal.Decimal {
	if f == nil {
		return nil
	}
	d := decimal.NewFromFloat(*f)
	return &d
}

func (s *Service) AdminCreateCountry(ctx context.Context, adminID string, req CountryRequest) (*CountryDetail, error) {
	if req.Name == nil || req.ISOCode == nil || req.ISO2 == nil {
		return nil, apperr.ErrValidation.WithDetails("name, iso_code, iso2 wajib diisi")
	}
	c := &Country{ID: uuid.NewString(), Name: *req.Name, ISOCode: *req.ISOCode, ISO2: *req.ISO2}
	if err := s.repo.Create(ctx, c); err != nil {
		if database.IsDuplicate(err) {
			return nil, apperr.Conflict("COUNTRY_EXISTS", "Kode ISO negara sudah ada.")
		}
		return nil, apperr.Internal(err)
	}
	req.Name, req.ISOCode, req.ISO2 = nil, nil, nil
	return s.AdminUpdateCountry(ctx, adminID, c.ID, req)
}

func (s *Service) AdminUpdateCountry(ctx context.Context, adminID, id string, req CountryRequest) (*CountryDetail, error) {
	if _, err := s.repo.Country(ctx, id); err != nil {
		return nil, notFound(err, ErrCountryNotFound)
	}
	f := map[string]any{}
	setStr(f, "name", req.Name)
	setStr(f, "official_name", req.OfficialName)
	setStr(f, "iso_code", req.ISOCode)
	setStr(f, "iso2", req.ISO2)
	setStr(f, "flag_url", req.FlagURL)
	setStr(f, "currency", req.Currency)
	setStr(f, "timezone", req.Timezone)
	setStr(f, "climate_info", req.ClimateInfo)
	setStr(f, "culture_notes", req.CultureNotes)
	setStr(f, "transportation_info", req.TransportationInfo)
	setStr(f, "local_regulations", req.LocalRegulations)
	setStr(f, "safety_info", req.SafetyInfo)
	if req.Languages != nil {
		f["languages"] = types.NewJSON(*req.Languages)
	}
	if req.EmergencyNumbers != nil {
		f["emergency_numbers"] = types.NewJSON(*req.EmergencyNumbers)
	}
	if len(f) > 0 {
		if err := s.repo.Updates(ctx, &Country{}, id, f); err != nil {
			if database.IsDuplicate(err) {
				return nil, apperr.Conflict("COUNTRY_EXISTS", "Kode ISO negara sudah ada.")
			}
			return nil, apperr.Internal(err)
		}
		s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.update_country", TargetType: "country", TargetID: id})
	}
	return s.GetCountry(ctx, id, "")
}

func (s *Service) destinationFields(req DestinationRequest) map[string]any {
	f := map[string]any{}
	setStr(f, "country_id", req.CountryID)
	setStr(f, "name", req.Name)
	setStr(f, "description", req.Description)
	setStr(f, "transportation_info", req.TransportationInfo)
	setStr(f, "photo_url", req.PhotoURL)
	if req.WeatherInfo != nil {
		f["weather_info"] = types.NewJSON(*req.WeatherInfo)
	}
	if req.Tags != nil {
		tags := make([]string, len(*req.Tags))
		for i, t := range *req.Tags {
			tags[i] = strings.ToLower(strings.TrimSpace(t))
		}
		f["tags"] = types.NewJSON(tags)
	}
	if req.Latitude != nil {
		f["latitude"] = decPtr(req.Latitude)
	}
	if req.Longitude != nil {
		f["longitude"] = decPtr(req.Longitude)
	}
	if req.PopularityScore != nil {
		f["popularity_score"] = *req.PopularityScore
	}
	return f
}

func (s *Service) AdminCreateDestination(ctx context.Context, adminID string, req DestinationRequest) (*DestinationDetail, error) {
	if req.CountryID == nil || req.Name == nil {
		return nil, apperr.ErrValidation.WithDetails("country_id dan name wajib diisi")
	}
	if err := s.CountryExists(ctx, *req.CountryID); err != nil {
		return nil, err
	}
	d := &Destination{ID: uuid.NewString(), CountryID: *req.CountryID, Name: *req.Name}
	if err := s.repo.Create(ctx, d); err != nil {
		return nil, apperr.Internal(err)
	}
	if err := s.repo.Updates(ctx, &Destination{}, d.ID, s.destinationFields(req)); err != nil {
		return nil, apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.create_destination", TargetType: "destination", TargetID: d.ID})
	return s.GetDestination(ctx, d.ID, nil)
}

func (s *Service) AdminUpdateDestination(ctx context.Context, adminID, id string, req DestinationRequest) (*DestinationDetail, error) {
	if _, err := s.repo.Destination(ctx, id); err != nil {
		return nil, notFound(err, ErrDestinationNotFound)
	}
	if req.CountryID != nil {
		if err := s.CountryExists(ctx, *req.CountryID); err != nil {
			return nil, err
		}
	}
	if f := s.destinationFields(req); len(f) > 0 {
		if err := s.repo.Updates(ctx, &Destination{}, id, f); err != nil {
			return nil, apperr.Internal(err)
		}
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.update_destination", TargetType: "destination", TargetID: id})
	return s.GetDestination(ctx, id, nil)
}

func (s *Service) AdminDeleteDestination(ctx context.Context, adminID, id string) error {
	if _, err := s.repo.Destination(ctx, id); err != nil {
		return notFound(err, ErrDestinationNotFound)
	}
	if s.schedules != nil {
		n, err := s.schedules.CountActiveForDestination(ctx, id)
		if err != nil {
			return apperr.Internal(err)
		}
		if n > 0 {
			return apperr.Unprocessable("DESTINATION_IN_USE", "Destinasi masih dipakai jadwal tour aktif.")
		}
	}
	if err := s.repo.SoftDelete(ctx, &Destination{}, id); err != nil {
		return apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.delete_destination", TargetType: "destination", TargetID: id})
	return nil
}

func (s *Service) placeFields(req TouristPlaceRequest) map[string]any {
	f := map[string]any{}
	setStr(f, "destination_id", req.DestinationID)
	setStr(f, "name", req.Name)
	setStr(f, "category", req.Category)
	setStr(f, "description", req.Description)
	setStr(f, "address", req.Address)
	setStr(f, "website", req.Website)
	setStr(f, "contact_phone", req.ContactPhone)
	setStr(f, "cost_currency", req.CostCurrency)
	setStr(f, "google_place_id", req.GooglePlaceID)
	if req.Photos != nil {
		f["photos"] = types.NewJSON(*req.Photos)
	}
	if req.OpeningHours != nil {
		f["opening_hours"] = types.NewJSON(*req.OpeningHours)
	}
	if req.Latitude != nil {
		f["latitude"] = decPtr(req.Latitude)
	}
	if req.Longitude != nil {
		f["longitude"] = decPtr(req.Longitude)
	}
	if req.Rating != nil {
		f["rating"] = decPtr(req.Rating)
	}
	if req.EstimatedCost != nil {
		f["estimated_cost"] = decPtr(req.EstimatedCost)
	}
	return f
}

func (s *Service) AdminCreatePlace(ctx context.Context, adminID string, req TouristPlaceRequest) (*TouristPlaceDetail, error) {
	if req.DestinationID == nil || req.Name == nil {
		return nil, apperr.ErrValidation.WithDetails("destination_id dan name wajib diisi")
	}
	if _, err := s.repo.Destination(ctx, *req.DestinationID); err != nil {
		return nil, notFound(err, ErrDestinationNotFound)
	}
	p := &TouristPlace{ID: uuid.NewString(), DestinationID: *req.DestinationID, Name: *req.Name, CrowdDataSource: CrowdUnavailable}
	if err := s.repo.Create(ctx, p); err != nil {
		return nil, apperr.Internal(err)
	}
	if err := s.repo.Updates(ctx, &TouristPlace{}, p.ID, s.placeFields(req)); err != nil {
		return nil, apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.create_tourist_place", TargetType: "tourist_place", TargetID: p.ID})
	return s.GetPlace(ctx, p.ID, nil)
}

func (s *Service) AdminUpdatePlace(ctx context.Context, adminID, id string, req TouristPlaceRequest) (*TouristPlaceDetail, error) {
	if _, err := s.repo.Place(ctx, id); err != nil {
		return nil, notFound(err, ErrPlaceNotFound)
	}
	if req.DestinationID != nil {
		if _, err := s.repo.Destination(ctx, *req.DestinationID); err != nil {
			return nil, notFound(err, ErrDestinationNotFound)
		}
	}
	if f := s.placeFields(req); len(f) > 0 {
		if err := s.repo.Updates(ctx, &TouristPlace{}, id, f); err != nil {
			return nil, apperr.Internal(err)
		}
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.update_tourist_place", TargetType: "tourist_place", TargetID: id})
	return s.GetPlace(ctx, id, nil)
}

func (s *Service) AdminDeletePlace(ctx context.Context, adminID, id string) error {
	if _, err := s.repo.Place(ctx, id); err != nil {
		return notFound(err, ErrPlaceNotFound)
	}
	if err := s.repo.SoftDelete(ctx, &TouristPlace{}, id); err != nil {
		return apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.delete_tourist_place", TargetType: "tourist_place", TargetID: id})
	return nil
}

// AdminSetCrowdPatterns replaces a place's weekly estimate. Admin-entered data is always labelled
// "estimated"; clearing it marks the place "unavailable".
func (s *Service) AdminSetCrowdPatterns(ctx context.Context, adminID, placeID string, req CrowdPatternRequest) (*TouristPlaceDetail, error) {
	if _, err := s.repo.Place(ctx, placeID); err != nil {
		return nil, notFound(err, ErrPlaceNotFound)
	}
	seen := map[[2]int]bool{}
	rows := make([]CrowdPattern, 0, len(req.Patterns))
	for _, p := range req.Patterns {
		k := [2]int{p.DayOfWeek, p.Hour}
		if seen[k] {
			return nil, apperr.ErrValidation.WithDetails(fmt.Sprintf("slot duplikat day_of_week=%d hour=%d", p.DayOfWeek, p.Hour))
		}
		seen[k] = true
		rows = append(rows, CrowdPattern{ID: uuid.NewString(), TouristPlaceID: placeID, DayOfWeek: p.DayOfWeek, Hour: p.Hour, Level: p.Level})
	}
	source := CrowdEstimated
	if len(rows) == 0 {
		source = CrowdUnavailable
	}
	err := database.InTx(ctx, s.db, func(ctx context.Context) error {
		if err := s.repo.ReplaceCrowdPatterns(ctx, placeID, rows); err != nil {
			return err
		}
		return s.repo.Updates(ctx, &TouristPlace{}, placeID, map[string]any{"crowd_data_source": source})
	})
	if err != nil {
		return nil, apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.set_crowd_patterns", TargetType: "tourist_place", TargetID: placeID,
		Metadata: map[string]any{"slots": len(rows)}})
	return s.GetPlace(ctx, placeID, nil)
}

func (s *Service) CountDestinations(ctx context.Context) (int64, error) {
	return s.repo.Count(ctx, &Destination{}, "")
}
