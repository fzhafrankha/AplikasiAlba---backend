package trip

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/zhafran/trevora-backend/internal/country"
	"github.com/zhafran/trevora-backend/internal/notification"
	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
	"github.com/zhafran/trevora-backend/internal/platform/types"
)

const maxTripDays = 60

var (
	ErrTripNotFound = apperr.NotFound("TRIP_NOT_FOUND", "Trip tidak ditemukan.")
	ErrTripClosed   = apperr.Unprocessable("TRIP_CLOSED", "Trip sudah selesai atau dibatalkan.")
	ErrItemNotFound = apperr.NotFound("ITINERARY_ITEM_NOT_FOUND", "Item itinerary tidak ditemukan.")
)

// Bookings is implemented by the booking module (read side).
type Bookings interface {
	TripBookingsView(ctx context.Context, travellerID, tripID string) (any, error)
	// GuideCanViewTrip reports whether guideUserID guides a confirmed booking linked to the trip.
	GuideCanViewTrip(ctx context.Context, guideUserID, tripID string) (bool, error)
	HasActiveTripBookings(ctx context.Context, tripID string) (bool, error)
}

type Service struct {
	db       *gorm.DB
	places   *country.Service
	notify   *notification.Service
	bookings Bookings
}

func NewService(db *gorm.DB, places *country.Service, notify *notification.Service) *Service {
	return &Service{db: db, places: places, notify: notify}
}

func (s *Service) SetBookings(b Bookings) { s.bookings = b }

func (s *Service) conn(ctx context.Context) *gorm.DB { return database.Conn(ctx, s.db) }

// ---- views ----

type View struct {
	ID              string           `json:"id"`
	Title           string           `json:"title"`
	CountryID       string           `json:"country_id"`
	CountryName     string           `json:"country_name"`
	DestinationID   *string          `json:"destination_id"`
	DestinationName string           `json:"destination_name,omitempty"`
	StartDate       types.Date       `json:"start_date"`
	EndDate         types.Date       `json:"end_date"`
	DurationDays    int              `json:"duration_days"`
	TravellerCount  int              `json:"traveller_count"`
	BudgetLevel     *string          `json:"budget_level"`
	BudgetAmount    *decimal.Decimal `json:"budget_amount"`
	BudgetCurrency  *string          `json:"budget_currency"`
	Preferences     []string         `json:"preferences"`
	TravelPurpose   string           `json:"travel_purpose"`
	Status          string           `json:"status"`
	CreatedAt       time.Time        `json:"created_at"`
}

type Detail struct {
	View
	Bookings  any `json:"bookings"`
	Itinerary any `json:"itinerary"`
}

func (s *Service) views(ctx context.Context, list []Trip) ([]View, error) {
	cids, dids := []string{}, []string{}
	for _, t := range list {
		cids = append(cids, t.CountryID)
		if t.DestinationID != nil {
			dids = append(dids, *t.DestinationID)
		}
	}
	cn, err := s.places.CountryNames(ctx, cids)
	if err != nil {
		return nil, err
	}
	dn, err := s.places.DestinationNames(ctx, dids)
	if err != nil {
		return nil, err
	}
	out := make([]View, len(list))
	for i := range list {
		t := &list[i]
		prefs := t.Preferences.V
		if prefs == nil {
			prefs = []string{}
		}
		v := View{ID: t.ID, Title: t.Title, CountryID: t.CountryID, CountryName: cn[t.CountryID], DestinationID: t.DestinationID,
			StartDate: t.StartDate, EndDate: t.EndDate, DurationDays: t.Days(), TravellerCount: t.TravellerCount, BudgetLevel: t.BudgetLevel,
			BudgetAmount: t.BudgetAmount, BudgetCurrency: t.BudgetCurrency, Preferences: prefs, TravelPurpose: t.TravelPurpose,
			Status: t.Status, CreatedAt: t.CreatedAt}
		if t.DestinationID != nil {
			v.DestinationName = dn[*t.DestinationID]
		}
		out[i] = v
	}
	return out, nil
}

func (s *Service) view(ctx context.Context, t *Trip) (*View, error) {
	v, err := s.views(ctx, []Trip{*t})
	if err != nil {
		return nil, err
	}
	return &v[0], nil
}

// ---- access ----

func (s *Service) load(ctx context.Context, id string) (*Trip, error) {
	var t Trip
	if err := s.conn(ctx).First(&t, "id = ?", id).Error; err != nil {
		if database.IsNotFound(err) {
			return nil, ErrTripNotFound
		}
		return nil, apperr.Internal(err)
	}
	return &t, nil
}

// Owned returns the trip only to its traveller; other users get 404.
func (s *Service) Owned(ctx context.Context, travellerID, id string) (*Trip, error) {
	t, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if t.TravellerID != travellerID {
		return nil, ErrTripNotFound
	}
	return t, nil
}

// readable allows the owner, admins, and a guide of a confirmed booking on the trip (read only).
func (s *Service) readable(ctx context.Context, p authn.Principal, id string) (*Trip, error) {
	t, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	switch {
	case p.Role == authn.RoleAdmin, t.TravellerID == p.UserID:
		return t, nil
	case p.Role == authn.RoleTourGuide && s.bookings != nil:
		if ok, err := s.bookings.GuideCanViewTrip(ctx, p.UserID, id); err == nil && ok {
			return t, nil
		}
	}
	return nil, ErrTripNotFound
}

// ---- booking.Trips ----

func (s *Service) ValidateOwnership(ctx context.Context, travellerID, tripID string) error {
	t, err := s.Owned(ctx, travellerID, tripID)
	if err != nil {
		return err
	}
	if !t.Editable() {
		return ErrTripClosed
	}
	return nil
}

func (s *Service) ValidateDate(ctx context.Context, tripID string, day time.Time) error {
	t, err := s.load(ctx, tripID)
	if err != nil {
		return err
	}
	d := types.NewDate(day)
	if d.Before(t.StartDate.Time) || d.After(t.EndDate.Time) {
		return apperr.Unprocessable("TOUR_OUTSIDE_TRIP_DATES", "Tanggal tour berada di luar tanggal trip.")
	}
	return nil
}

func (s *Service) BookingConfirmed(ctx context.Context, tripID string) error {
	return s.conn(ctx).Model(&Trip{}).Where("id = ? AND status = ?", tripID, StatusPlanning).Update("status", StatusUpcoming).Error
}

// ---- CRUD ----

type CreateRequest struct {
	CountryID      string   `json:"country_id" binding:"required,uuid"`
	DestinationID  string   `json:"destination_id" binding:"omitempty,uuid"`
	Title          string   `json:"title" binding:"omitempty,max=150"`
	StartDate      string   `json:"start_date" binding:"required,date"`
	EndDate        string   `json:"end_date" binding:"required_without=DurationDays,omitempty,date"`
	DurationDays   int      `json:"duration_days" binding:"required_without=EndDate,omitempty,min=1,max=60"`
	TravellerCount int      `json:"traveller_count" binding:"required,min=1,max=50"`
	BudgetLevel    string   `json:"budget_level" binding:"omitempty,oneof=low medium high luxury"`
	BudgetAmount   *float64 `json:"budget_amount" binding:"omitempty,min=0"`
	BudgetCurrency string   `json:"budget_currency" binding:"required_with=BudgetAmount,omitempty,currency"`
	Preferences    []string `json:"preferences" binding:"max=10,dive,oneof=nature culture shopping food adventure history family luxury budget photography"`
	TravelPurpose  string   `json:"travel_purpose" binding:"omitempty,oneof=tourism business study work transit family"`
}

type UpdateRequest struct {
	Title          *string   `json:"title" binding:"omitempty,min=1,max=150"`
	DestinationID  *string   `json:"destination_id" binding:"omitempty,uuid"`
	StartDate      *string   `json:"start_date" binding:"omitempty,date"`
	EndDate        *string   `json:"end_date" binding:"omitempty,date"`
	TravellerCount *int      `json:"traveller_count" binding:"omitempty,min=1,max=50"`
	BudgetLevel    *string   `json:"budget_level" binding:"omitempty,oneof=low medium high luxury"`
	BudgetAmount   *float64  `json:"budget_amount" binding:"omitempty,min=0"`
	BudgetCurrency *string   `json:"budget_currency" binding:"omitempty,currency"`
	Preferences    *[]string `json:"preferences" binding:"omitempty,max=10,dive,oneof=nature culture shopping food adventure history family luxury budget photography"`
	TravelPurpose  *string   `json:"travel_purpose" binding:"omitempty,oneof=tourism business study work transit family"`
}

func validateDates(start, end types.Date) error {
	today := types.NewDate(time.Now().UTC()).AddDays(-1)
	if start.Before(today.Time) {
		return apperr.Unprocessable("TRIP_IN_PAST", "Tanggal mulai trip tidak boleh di masa lalu.")
	}
	if end.Before(start.Time) {
		return apperr.ErrValidation.WithDetails("end_date harus sama atau setelah start_date")
	}
	if int(end.Sub(start.Time).Hours()/24)+1 > maxTripDays {
		return apperr.ErrValidation.WithDetails(fmt.Sprintf("durasi trip maksimal %d hari", maxTripDays))
	}
	return nil
}

func (s *Service) checkDestination(ctx context.Context, countryID, destinationID string) error {
	if destinationID == "" {
		return s.places.CountryExists(ctx, countryID)
	}
	d, err := s.places.DestinationInfo(ctx, destinationID)
	if err != nil {
		return err
	}
	if d.CountryID != countryID {
		return apperr.Unprocessable("DESTINATION_COUNTRY_MISMATCH", "Destinasi tidak berada di negara yang dipilih.")
	}
	return nil
}

func (s *Service) Create(ctx context.Context, travellerID string, req CreateRequest) (*View, error) {
	start, _ := types.ParseDate(req.StartDate)
	end := start.AddDays(req.DurationDays - 1)
	if req.EndDate != "" {
		end, _ = types.ParseDate(req.EndDate)
	}
	if err := validateDates(start, end); err != nil {
		return nil, err
	}
	if err := s.checkDestination(ctx, req.CountryID, req.DestinationID); err != nil {
		return nil, err
	}
	t := &Trip{ID: uuid.NewString(), TravellerID: travellerID, CountryID: req.CountryID, StartDate: start, EndDate: end,
		TravellerCount: req.TravellerCount, Preferences: types.NewJSON(req.Preferences), TravelPurpose: "tourism", Status: StatusPlanning}
	if req.Preferences == nil {
		t.Preferences = types.NewJSON([]string{})
	}
	if req.DestinationID != "" {
		t.DestinationID = &req.DestinationID
	}
	if req.TravelPurpose != "" {
		t.TravelPurpose = req.TravelPurpose
	}
	if req.BudgetLevel != "" {
		t.BudgetLevel = &req.BudgetLevel
	}
	if req.BudgetAmount != nil {
		d := decimal.NewFromFloat(*req.BudgetAmount).Round(2)
		t.BudgetAmount, t.BudgetCurrency = &d, &req.BudgetCurrency
	}
	t.Title = strings.TrimSpace(req.Title)
	if t.Title == "" {
		v, err := s.view(ctx, t)
		if err != nil {
			return nil, err
		}
		name := v.CountryName
		if v.DestinationName != "" {
			name = v.DestinationName + ", " + v.CountryName
		}
		t.Title = "Trip ke " + name
	}
	if err := s.conn(ctx).Create(t).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	return s.view(ctx, t)
}

func (s *Service) Update(ctx context.Context, travellerID, id string, req UpdateRequest) (*View, error) {
	t, err := s.Owned(ctx, travellerID, id)
	if err != nil {
		return nil, err
	}
	if t.Status != StatusPlanning && t.Status != StatusUpcoming {
		return nil, ErrTripClosed
	}
	f := map[string]any{}
	if req.Title != nil {
		f["title"] = strings.TrimSpace(*req.Title)
	}
	if req.DestinationID != nil {
		if err := s.checkDestination(ctx, t.CountryID, *req.DestinationID); err != nil {
			return nil, err
		}
		f["destination_id"] = *req.DestinationID
	}
	start, end := t.StartDate, t.EndDate
	if req.StartDate != nil {
		start, _ = types.ParseDate(*req.StartDate)
	}
	if req.EndDate != nil {
		end, _ = types.ParseDate(*req.EndDate)
	}
	if req.StartDate != nil || req.EndDate != nil {
		if err := validateDates(start, end); err != nil {
			return nil, err
		}
		f["start_date"], f["end_date"] = start, end
	}
	if req.TravellerCount != nil {
		f["traveller_count"] = *req.TravellerCount
	}
	if req.BudgetLevel != nil {
		f["budget_level"] = *req.BudgetLevel
	}
	if req.BudgetAmount != nil {
		f["budget_amount"] = decimal.NewFromFloat(*req.BudgetAmount).Round(2)
	}
	if req.BudgetCurrency != nil {
		f["budget_currency"] = *req.BudgetCurrency
	}
	if req.Preferences != nil {
		f["preferences"] = types.NewJSON(*req.Preferences)
	}
	if req.TravelPurpose != nil {
		f["travel_purpose"] = *req.TravelPurpose
	}
	if len(f) > 0 {
		if err := s.conn(ctx).Model(&Trip{}).Where("id = ?", id).Updates(f).Error; err != nil {
			return nil, apperr.Internal(err)
		}
	}
	t, err = s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.view(ctx, t)
}

func (s *Service) setStatus(ctx context.Context, travellerID, id string, from []string, to string) (*View, error) {
	t, err := s.Owned(ctx, travellerID, id)
	if err != nil {
		return nil, err
	}
	allowed := false
	for _, f := range from {
		allowed = allowed || t.Status == f
	}
	if !allowed {
		return nil, apperr.Unprocessable("INVALID_TRIP_STATUS", "Status trip tidak memungkinkan aksi ini.")
	}
	if err := s.conn(ctx).Model(&Trip{}).Where("id = ?", id).Update("status", to).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	t.Status = to
	return s.view(ctx, t)
}

// Confirm marks a planned trip as ready ("upcoming"), e.g. after travel preparation.
func (s *Service) Confirm(ctx context.Context, travellerID, id string) (*View, error) {
	return s.setStatus(ctx, travellerID, id, []string{StatusPlanning}, StatusUpcoming)
}

// Cancel cancels the trip. Bookings are separate contracts and must be cancelled on their own.
func (s *Service) Cancel(ctx context.Context, travellerID, id string) (*View, error) {
	if s.bookings != nil {
		active, err := s.bookings.HasActiveTripBookings(ctx, id)
		if err != nil {
			return nil, err
		}
		if active {
			return nil, apperr.Unprocessable("TRIP_HAS_ACTIVE_BOOKINGS", "Batalkan booking tour di trip ini terlebih dahulu.")
		}
	}
	return s.setStatus(ctx, travellerID, id, []string{StatusPlanning, StatusUpcoming}, StatusCancelled)
}

func (s *Service) Delete(ctx context.Context, travellerID, id string) error {
	t, err := s.Owned(ctx, travellerID, id)
	if err != nil {
		return err
	}
	if t.Status != StatusPlanning && t.Status != StatusCancelled {
		return apperr.Unprocessable("TRIP_NOT_DELETABLE", "Hanya trip planning/cancelled yang dapat dihapus.")
	}
	if s.bookings != nil {
		if active, err := s.bookings.HasActiveTripBookings(ctx, id); err != nil || active {
			return apperr.Unprocessable("TRIP_HAS_ACTIVE_BOOKINGS", "Trip masih memiliki booking aktif.")
		}
	}
	if err := s.conn(ctx).Delete(&Trip{}, "id = ?", id).Error; err != nil {
		return apperr.Internal(err)
	}
	return nil
}

func (s *Service) List(ctx context.Context, travellerID, status string, limit, offset int) ([]View, int64, error) {
	q := s.conn(ctx).Model(&Trip{}).Where("traveller_id = ?", travellerID)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, apperr.Internal(err)
	}
	var list []Trip
	order := "start_date ASC"
	if status == StatusCompleted || status == StatusCancelled {
		order = "start_date DESC"
	}
	if err := q.Order(order).Limit(limit).Offset(offset).Find(&list).Error; err != nil {
		return nil, 0, apperr.Internal(err)
	}
	out, err := s.views(ctx, list)
	return out, total, err
}

func (s *Service) Get(ctx context.Context, p authn.Principal, id string) (*Detail, error) {
	t, err := s.readable(ctx, p, id)
	if err != nil {
		return nil, err
	}
	v, err := s.view(ctx, t)
	if err != nil {
		return nil, err
	}
	d := &Detail{View: *v, Bookings: []any{}}
	if s.bookings != nil && t.TravellerID == p.UserID {
		if d.Bookings, err = s.bookings.TripBookingsView(ctx, t.TravellerID, t.ID); err != nil {
			return nil, err
		}
	}
	if d.Itinerary, err = s.itinerary(ctx, t); err != nil {
		return nil, err
	}
	return d, nil
}

// NextTrip returns the nearest active trip (Home "Upcoming Trip").
func (s *Service) NextTrip(ctx context.Context, travellerID string) (*Trip, error) {
	var t Trip
	err := s.conn(ctx).Where("traveller_id = ? AND status IN ?", travellerID, []string{StatusOngoing, StatusUpcoming, StatusPlanning}).
		Order("FIELD(status,'ongoing','upcoming','planning'), start_date").First(&t).Error
	if database.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return &t, nil
}

func (s *Service) ViewOf(ctx context.Context, t *Trip) (*View, error) { return s.view(ctx, t) }

// ---- itinerary ----

type ItemView struct {
	ID                    string             `json:"id"`
	OrderIndex            int                `json:"order_index"`
	StartTime             *types.TimeOfDay   `json:"start_time"`
	EndTime               *types.TimeOfDay   `json:"end_time"`
	Title                 string             `json:"title"`
	TouristPlaceID        *string            `json:"tourist_place_id"`
	BookingID             *string            `json:"booking_id"`
	Latitude              *decimal.Decimal   `json:"latitude"`
	Longitude             *decimal.Decimal   `json:"longitude"`
	TravelMinutesFromPrev *int               `json:"travel_minutes_from_prev"`
	Notes                 *string            `json:"notes"`
	EditedByUser          bool               `json:"edited_by_user"`
	MapsURL               string             `json:"maps_url,omitempty"`
	DirectionsURL         string             `json:"directions_url,omitempty"`
	Place                 *country.PlaceInfo `json:"tourist_place,omitempty"`
}

type DayView struct {
	ID          string      `json:"id"`
	DayNumber   int         `json:"day_number"`
	Date        *types.Date `json:"date"`
	GeneratedBy string      `json:"generated_by"`
	Items       []ItemView  `json:"items"`
}

func (s *Service) itinerary(ctx context.Context, t *Trip) ([]DayView, error) {
	var days []Itinerary
	if err := s.conn(ctx).Where("trip_id = ?", t.ID).Order("day_number").Find(&days).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]DayView, 0, len(days))
	if len(days) == 0 {
		return out, nil
	}
	ids := make([]string, len(days))
	for i, d := range days {
		ids[i] = d.ID
	}
	var items []Item
	if err := s.conn(ctx).Where("itinerary_id IN ?", ids).Order("order_index").Find(&items).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	placeIDs := []string{}
	for _, it := range items {
		if it.TouristPlaceID != nil {
			placeIDs = append(placeIDs, *it.TouristPlaceID)
		}
	}
	places := map[string]country.PlaceInfo{}
	if len(placeIDs) > 0 {
		list, err := s.places.PlacesByIDs(ctx, placeIDs)
		if err != nil {
			return nil, err
		}
		for _, p := range list {
			places[p.ID] = p
		}
	}
	byDay := map[string][]ItemView{}
	for _, it := range items {
		v := ItemView{ID: it.ID, OrderIndex: it.OrderIndex, StartTime: it.StartTime, EndTime: it.EndTime, Title: it.Title,
			TouristPlaceID: it.TouristPlaceID, BookingID: it.BookingID, Latitude: it.Latitude, Longitude: it.Longitude,
			TravelMinutesFromPrev: it.TravelMinutesFromPrev, Notes: it.Notes, EditedByUser: it.EditedByUser}
		if it.TouristPlaceID != nil {
			if p, ok := places[*it.TouristPlaceID]; ok {
				v.Place = &p
				if v.Latitude == nil {
					v.Latitude, v.Longitude = p.Latitude, p.Longitude
				}
			}
		}
		if v.Latitude != nil && v.Longitude != nil {
			v.MapsURL = fmt.Sprintf("https://www.google.com/maps/search/?api=1&query=%s,%s", v.Latitude, v.Longitude)
			v.DirectionsURL = fmt.Sprintf("https://www.google.com/maps/dir/?api=1&destination=%s,%s", v.Latitude, v.Longitude)
		}
		byDay[it.ItineraryID] = append(byDay[it.ItineraryID], v)
	}
	for _, d := range days {
		items := byDay[d.ID]
		if items == nil {
			items = []ItemView{}
		}
		out = append(out, DayView{ID: d.ID, DayNumber: d.DayNumber, Date: d.Date, GeneratedBy: d.GeneratedBy, Items: items})
	}
	return out, nil
}

func (s *Service) Itinerary(ctx context.Context, p authn.Principal, tripID string) ([]DayView, error) {
	t, err := s.readable(ctx, p, tripID)
	if err != nil {
		return nil, err
	}
	return s.itinerary(ctx, t)
}

func (s *Service) day(ctx context.Context, t *Trip, dayNumber int, generatedBy string) (*Itinerary, error) {
	if dayNumber < 1 || dayNumber > t.Days() {
		return nil, apperr.ErrValidation.WithDetails(fmt.Sprintf("day_number harus 1..%d", t.Days()))
	}
	date := t.StartDate.AddDays(dayNumber - 1)
	d := Itinerary{ID: uuid.NewString(), TripID: t.ID, DayNumber: dayNumber, Date: &date, GeneratedBy: generatedBy}
	if err := s.conn(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&d).Error; err != nil {
		return nil, err
	}
	var out Itinerary
	err := s.conn(ctx).Where("trip_id = ? AND day_number = ?", t.ID, dayNumber).First(&out).Error
	return &out, err
}

type ItemRequest struct {
	DayNumber      *int    `json:"day_number" binding:"omitempty,min=1,max=60"`
	OrderIndex     *int    `json:"order_index" binding:"omitempty,min=0,max=100"`
	Title          *string `json:"title" binding:"omitempty,min=1,max=150"`
	StartTime      *string `json:"start_time" binding:"omitempty,hhmm"`
	EndTime        *string `json:"end_time" binding:"omitempty,hhmm"`
	TouristPlaceID *string `json:"tourist_place_id" binding:"omitempty,uuid"`
	Notes          *string `json:"notes" binding:"omitempty,max=500"`
}

func (s *Service) applyItem(ctx context.Context, it *Item, req ItemRequest) error {
	if req.Title != nil {
		it.Title = strings.TrimSpace(*req.Title)
	}
	if req.StartTime != nil {
		v, _ := types.ParseTimeOfDay(*req.StartTime)
		it.StartTime = &v
	}
	if req.EndTime != nil {
		v, _ := types.ParseTimeOfDay(*req.EndTime)
		it.EndTime = &v
	}
	if req.Notes != nil {
		it.Notes = req.Notes
	}
	if req.OrderIndex != nil {
		it.OrderIndex = *req.OrderIndex
	}
	if req.TouristPlaceID != nil {
		ps, err := s.places.PlacesByIDs(ctx, []string{*req.TouristPlaceID})
		if err != nil {
			return err
		}
		if len(ps) == 0 {
			return country.ErrPlaceNotFound
		}
		it.TouristPlaceID, it.Latitude, it.Longitude = &ps[0].ID, ps[0].Latitude, ps[0].Longitude
		if it.Title == "" {
			it.Title = ps[0].Name
		}
	}
	if it.Title == "" {
		return apperr.ErrValidation.WithDetails("title atau tourist_place_id wajib diisi")
	}
	if it.StartTime != nil && it.EndTime != nil && it.EndTime.Minutes <= it.StartTime.Minutes {
		return apperr.ErrValidation.WithDetails("end_time harus setelah start_time")
	}
	return nil
}

func (s *Service) nextOrder(ctx context.Context, itineraryID string) int {
	var n int64
	s.conn(ctx).Model(&Item{}).Where("itinerary_id = ?", itineraryID).Count(&n)
	return int(n)
}

func (s *Service) AddItem(ctx context.Context, travellerID, tripID string, req ItemRequest) (*ItemView, error) {
	t, err := s.Owned(ctx, travellerID, tripID)
	if err != nil {
		return nil, err
	}
	if !t.Editable() {
		return nil, ErrTripClosed
	}
	if req.DayNumber == nil {
		return nil, apperr.ErrValidation.WithDetails("day_number wajib diisi")
	}
	d, err := s.day(ctx, t, *req.DayNumber, GeneratedManual)
	if err != nil {
		return nil, internalErr(err)
	}
	it := &Item{ID: uuid.NewString(), ItineraryID: d.ID, OrderIndex: s.nextOrder(ctx, d.ID), EditedByUser: true}
	if err := s.applyItem(ctx, it, req); err != nil {
		return nil, err
	}
	if err := s.conn(ctx).Create(it).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	return s.itemView(ctx, t, it.ID)
}

func internalErr(err error) error {
	if e, ok := apperr.As(err); ok {
		return e
	}
	return apperr.Internal(err)
}

func (s *Service) ownedItem(ctx context.Context, travellerID, itemID string) (*Trip, *Item, error) {
	var it Item
	if err := s.conn(ctx).First(&it, "id = ?", itemID).Error; err != nil {
		if database.IsNotFound(err) {
			return nil, nil, ErrItemNotFound
		}
		return nil, nil, apperr.Internal(err)
	}
	var d Itinerary
	if err := s.conn(ctx).First(&d, "id = ?", it.ItineraryID).Error; err != nil {
		return nil, nil, apperr.Internal(err)
	}
	t, err := s.Owned(ctx, travellerID, d.TripID)
	if err != nil {
		return nil, nil, ErrItemNotFound
	}
	return t, &it, nil
}

func (s *Service) itemView(ctx context.Context, t *Trip, itemID string) (*ItemView, error) {
	days, err := s.itinerary(ctx, t)
	if err != nil {
		return nil, err
	}
	for _, d := range days {
		for _, it := range d.Items {
			if it.ID == itemID {
				return &it, nil
			}
		}
	}
	return nil, ErrItemNotFound
}

// UpdateItem edits an item; AI-generated items keep generated_by on the day but are flagged as edited.
func (s *Service) UpdateItem(ctx context.Context, travellerID, itemID string, req ItemRequest) (*ItemView, error) {
	t, it, err := s.ownedItem(ctx, travellerID, itemID)
	if err != nil {
		return nil, err
	}
	if !t.Editable() {
		return nil, ErrTripClosed
	}
	if req.DayNumber != nil {
		d, err := s.day(ctx, t, *req.DayNumber, GeneratedManual)
		if err != nil {
			return nil, internalErr(err)
		}
		if d.ID != it.ItineraryID {
			it.ItineraryID, it.OrderIndex = d.ID, s.nextOrder(ctx, d.ID)
		}
	}
	if err := s.applyItem(ctx, it, req); err != nil {
		return nil, err
	}
	it.EditedByUser = true
	if err := s.conn(ctx).Save(it).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	return s.itemView(ctx, t, it.ID)
}

func (s *Service) DeleteItem(ctx context.Context, travellerID, itemID string) error {
	t, it, err := s.ownedItem(ctx, travellerID, itemID)
	if err != nil {
		return err
	}
	if !t.Editable() {
		return ErrTripClosed
	}
	if err := s.conn(ctx).Delete(&Item{}, "id = ?", it.ID).Error; err != nil {
		return apperr.Internal(err)
	}
	return nil
}

// AddPlaceToTrip implements "[Add to Trip]" on a tourist place (product.md §15).
func (s *Service) AddPlaceToTrip(ctx context.Context, travellerID, placeID, tripID string, dayNumber int, startTime string) (*ItemView, error) {
	req := ItemRequest{DayNumber: &dayNumber, TouristPlaceID: &placeID}
	if startTime != "" {
		req.StartTime = &startTime
	}
	return s.AddItem(ctx, travellerID, tripID, req)
}

// GeneratedItem is one stop produced by the AI planner.
type GeneratedItem struct {
	StartTime             string
	EndTime               string
	Title                 string
	TouristPlaceID        string
	TravelMinutesFromPrev *int
	Notes                 string
}

type GeneratedDay struct {
	DayNumber int
	Items     []GeneratedItem
}

// ReplaceGenerated rewrites AI-generated days. Days the traveller edited by hand are kept.
func (s *Service) ReplaceGenerated(ctx context.Context, travellerID, tripID string, days []GeneratedDay) ([]DayView, error) {
	t, err := s.Owned(ctx, travellerID, tripID)
	if err != nil {
		return nil, err
	}
	if !t.Editable() {
		return nil, ErrTripClosed
	}
	sort.Slice(days, func(i, j int) bool { return days[i].DayNumber < days[j].DayNumber })
	err = database.InTx(ctx, s.db, func(ctx context.Context) error {
		for _, gd := range days {
			if gd.DayNumber < 1 || gd.DayNumber > t.Days() {
				continue
			}
			d, err := s.day(ctx, t, gd.DayNumber, GeneratedAI)
			if err != nil {
				return err
			}
			var edited int64
			s.conn(ctx).Model(&Item{}).Where("itinerary_id = ? AND edited_by_user = ?", d.ID, true).Count(&edited)
			if edited > 0 {
				continue
			}
			if err := s.conn(ctx).Where("itinerary_id = ?", d.ID).Delete(&Item{}).Error; err != nil {
				return err
			}
			if err := s.conn(ctx).Model(&Itinerary{}).Where("id = ?", d.ID).Update("generated_by", GeneratedAI).Error; err != nil {
				return err
			}
			for i, gi := range gd.Items {
				it := &Item{ID: uuid.NewString(), ItineraryID: d.ID, OrderIndex: i, Title: truncate(gi.Title, 150), TravelMinutesFromPrev: gi.TravelMinutesFromPrev}
				if v, err := types.ParseTimeOfDay(gi.StartTime); err == nil {
					it.StartTime = &v
				}
				if v, err := types.ParseTimeOfDay(gi.EndTime); err == nil {
					it.EndTime = &v
				}
				if gi.Notes != "" {
					n := truncate(gi.Notes, 500)
					it.Notes = &n
				}
				if gi.TouristPlaceID != "" {
					if ps, err := s.places.PlacesByIDs(ctx, []string{gi.TouristPlaceID}); err == nil && len(ps) == 1 {
						it.TouristPlaceID, it.Latitude, it.Longitude = &ps[0].ID, ps[0].Latitude, ps[0].Longitude
					}
				}
				if it.Title == "" {
					continue
				}
				if err := s.conn(ctx).Create(it).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, internalErr(err)
	}
	return s.itinerary(ctx, t)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// ---- jobs & listeners ----

// SyncStatuses moves trips through upcoming → ongoing → completed by date (UTC calendar).
func (s *Service) SyncStatuses(ctx context.Context) error {
	today := types.NewDate(time.Now().UTC())
	if err := s.conn(ctx).Model(&Trip{}).Where("status IN ? AND start_date <= ? AND end_date >= ?",
		[]string{StatusPlanning, StatusUpcoming}, today, today).Update("status", StatusOngoing).Error; err != nil {
		return err
	}
	return s.conn(ctx).Model(&Trip{}).Where("status IN ? AND end_date < ?",
		[]string{StatusPlanning, StatusUpcoming, StatusOngoing}, today).Update("status", StatusCompleted).Error
}

// VisaRequirementChanged implements visa.UpdateListener: travellers with upcoming trips to the
// country whose nationality matches are told to re-check.
func (s *Service) VisaRequirementChanged(ctx context.Context, destCountryID, nationalityID string) {
	var rows []struct {
		ID          string
		TravellerID string
		Title       string
	}
	err := s.conn(ctx).Table("trips t").Select("t.id, t.traveller_id, t.title").
		Joins("JOIN users u ON u.id = t.traveller_id").
		Joins("LEFT JOIN traveller_profiles tp ON tp.user_id = t.traveller_id").
		Where("t.country_id = ? AND t.status IN ? AND t.deleted_at IS NULL", destCountryID, []string{StatusPlanning, StatusUpcoming}).
		Where("COALESCE(tp.passport_country_id, u.country_of_origin_id) = ?", nationalityID).Scan(&rows).Error
	if err != nil {
		logger.From(ctx).Error("visa change lookup failed", "err", err)
		return
	}
	y, w := time.Now().UTC().ISOWeek()
	week := fmt.Sprintf("%d-W%02d", y, w)
	for _, r := range rows {
		s.notify.Send(ctx, r.TravellerID, notification.Message{Type: notification.TypeVisaReminder, Title: "Informasi visa diperbarui",
			Body: fmt.Sprintf("Persyaratan visa untuk %s telah diperbarui. Cek kembali sebelum berangkat.", r.Title),
			Data: map[string]string{"trip_id": r.ID}, DedupeKey: "visa_changed:" + r.ID + ":" + week})
	}
}

// TripsStartingWithin lists active trips starting in [from, to], for document reminders.
func (s *Service) TripsStartingWithin(ctx context.Context, from, to types.Date) ([]Trip, error) {
	var out []Trip
	err := s.conn(ctx).Where("status IN ? AND start_date BETWEEN ? AND ?", []string{StatusPlanning, StatusUpcoming}, from, to).Find(&out).Error
	return out, err
}

// ---- user.AccountParticipant ----

func (s *Service) ExportUserData(ctx context.Context, userID string) (map[string]any, error) {
	var list []Trip
	if err := s.conn(ctx).Where("traveller_id = ?", userID).Find(&list).Error; err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for i := range list {
		days, err := s.itinerary(ctx, &list[i])
		if err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"trip": list[i], "itinerary": days})
	}
	return map[string]any{"trips": out}, nil
}

func (s *Service) CanDeleteUser(context.Context, string) error { return nil }

func (s *Service) AnonymizeUser(ctx context.Context, userID string) error {
	return s.conn(ctx).Where("traveller_id = ?", userID).Delete(&Trip{}).Error
}
