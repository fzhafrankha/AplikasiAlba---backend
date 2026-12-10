package booking

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/zhafran/trevora-backend/internal/platform/database"
)

type Repository struct{ db *gorm.DB }

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) conn(ctx context.Context) *gorm.DB { return database.Conn(ctx, r.db) }

func (r *Repository) Create(ctx context.Context, v any) error { return r.conn(ctx).Create(v).Error }

func (r *Repository) Get(ctx context.Context, id string) (*Booking, error) {
	var b Booking
	if err := r.conn(ctx).First(&b, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &b, nil
}

func (r *Repository) Lock(ctx context.Context, id string) (*Booking, error) {
	var b Booking
	if err := r.conn(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).First(&b, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &b, nil
}

func (r *Repository) Update(ctx context.Context, id string, fields map[string]any) error {
	return r.conn(ctx).Model(&Booking{}).Where("id = ?", id).Updates(fields).Error
}

type Filter struct {
	TravellerID   string
	ScheduleIDs   []string
	TourguideID   string
	TripID        string
	Statuses      []string
	From, To      *time.Time
	Limit, Offset int
}

func (r *Repository) List(ctx context.Context, f Filter) ([]Booking, int64, error) {
	q := r.conn(ctx).Model(&Booking{})
	if f.TravellerID != "" {
		q = q.Where("bookings.traveller_id = ?", f.TravellerID)
	}
	if len(f.ScheduleIDs) > 0 {
		q = q.Where("bookings.tour_schedule_id IN ?", f.ScheduleIDs)
	}
	if f.TourguideID != "" {
		q = q.Joins("JOIN tour_schedules ts ON ts.id = bookings.tour_schedule_id").Where("ts.tourguide_id = ?", f.TourguideID)
	}
	if f.TripID != "" {
		q = q.Where("bookings.trip_id = ?", f.TripID)
	}
	if len(f.Statuses) > 0 {
		q = q.Where("bookings.status IN ?", f.Statuses)
	}
	if f.From != nil {
		q = q.Where("bookings.created_at >= ?", *f.From)
	}
	if f.To != nil {
		q = q.Where("bookings.created_at < ?", *f.To)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if f.Limit == 0 {
		f.Limit = 1000
	}
	var out []Booking
	err := q.Select("bookings.*").Order("bookings.created_at DESC").Limit(f.Limit).Offset(f.Offset).Find(&out).Error
	return out, total, err
}

func (r *Repository) HasActiveForSchedule(ctx context.Context, travellerID, scheduleID string) (bool, error) {
	var n int64
	err := r.conn(ctx).Model(&Booking{}).Where("traveller_id = ? AND tour_schedule_id = ? AND status IN ?", travellerID, scheduleID, activeStatuses).Count(&n).Error
	return n > 0, err
}

func (r *Repository) ExpiredHolds(ctx context.Context, now time.Time, limit int) ([]Booking, error) {
	var out []Booking
	// Bookings with a proof under review keep their seats until an admin decides.
	err := r.conn(ctx).Where("status = ? AND hold_expires_at < ?", StatusPending, now).Limit(limit).Find(&out).Error
	return out, err
}

func (r *Repository) CreateReview(ctx context.Context, rv *Review) error {
	return r.conn(ctx).Create(rv).Error
}

func (r *Repository) ReviewByBooking(ctx context.Context, bookingID string) (*Review, error) {
	var rv Review
	if err := r.conn(ctx).First(&rv, "booking_id = ?", bookingID).Error; err != nil {
		return nil, err
	}
	return &rv, nil
}

func (r *Repository) GuideReviews(ctx context.Context, guideID string, limit int) ([]Review, error) {
	var out []Review
	err := r.conn(ctx).Where("tourguide_id = ?", guideID).Order("created_at DESC").Limit(limit).Find(&out).Error
	return out, err
}

func (r *Repository) ReviewsByTraveller(ctx context.Context, travellerID string) ([]Review, error) {
	var out []Review
	err := r.conn(ctx).Where("traveller_id = ?", travellerID).Find(&out).Error
	return out, err
}

func (r *Repository) CountByStatus(ctx context.Context, since *time.Time) (map[string]int64, error) {
	var rows []struct {
		Status string
		Count  int64
	}
	q := r.conn(ctx).Model(&Booking{}).Select("status, COUNT(*) AS count").Group("status")
	if since != nil {
		q = q.Where("created_at >= ?", *since)
	}
	if err := q.Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, row := range rows {
		out[row.Status] = row.Count
	}
	return out, nil
}
