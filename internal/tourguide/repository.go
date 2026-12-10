package tourguide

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

func (r *Repository) ProfileByUser(ctx context.Context, userID string) (*Profile, error) {
	var p Profile
	if err := r.conn(ctx).First(&p, "user_id = ?", userID).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *Repository) Profile(ctx context.Context, id string) (*Profile, error) {
	var p Profile
	if err := r.conn(ctx).First(&p, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *Repository) ProfilesByIDs(ctx context.Context, ids []string) ([]Profile, error) {
	var out []Profile
	err := r.conn(ctx).Where("id IN ?", ids).Find(&out).Error
	return out, err
}

func (r *Repository) Create(ctx context.Context, v any) error { return r.conn(ctx).Create(v).Error }

func (r *Repository) UpdateProfile(ctx context.Context, id string, fields map[string]any) error {
	return r.conn(ctx).Model(&Profile{}).Where("id = ?", id).Updates(fields).Error
}

func (r *Repository) ReplaceKYCDocs(ctx context.Context, guideID string, docs []VerificationDocument) error {
	if err := r.conn(ctx).Where("tourguide_id = ?", guideID).Delete(&VerificationDocument{}).Error; err != nil {
		return err
	}
	return r.conn(ctx).Create(&docs).Error
}

func (r *Repository) KYCDocs(ctx context.Context, guideID string) ([]VerificationDocument, error) {
	var out []VerificationDocument
	err := r.conn(ctx).Where("tourguide_id = ?", guideID).Order("created_at").Find(&out).Error
	return out, err
}

func (r *Repository) ListProfiles(ctx context.Context, status string, limit, offset int) ([]Profile, int64, error) {
	q := r.conn(ctx).Model(&Profile{})
	if status != "" {
		q = q.Where("verification_status = ?", status)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []Profile
	err := q.Order("updated_at DESC").Limit(limit).Offset(offset).Find(&out).Error
	return out, total, err
}

// ---- schedules ----

func (r *Repository) Schedule(ctx context.Context, id string) (*Schedule, error) {
	var s Schedule
	if err := r.conn(ctx).First(&s, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &s, nil
}

func (r *Repository) LockSchedule(ctx context.Context, id string) (*Schedule, error) {
	var s Schedule
	if err := r.conn(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &s, nil
}

func (r *Repository) SaveSchedule(ctx context.Context, s *Schedule) error {
	return r.conn(ctx).Save(s).Error
}

func (r *Repository) UpdateSchedule(ctx context.Context, id string, fields map[string]any) error {
	return r.conn(ctx).Model(&Schedule{}).Where("id = ?", id).Updates(fields).Error
}

func (r *Repository) SoftDeleteSchedule(ctx context.Context, id string) error {
	return r.conn(ctx).Where("id = ?", id).Delete(&Schedule{}).Error
}

type ScheduleFilter struct {
	TourguideID   string
	TourguideIDs  []string
	DestinationID string
	Date          string
	Category      string
	Statuses      []string
	UpcomingOnly  bool
	BookableOnly  bool
	Currency      string
	MinPrice      *float64
	MaxPrice      *float64
	Limit, Offset int
}

func (r *Repository) scheduleQuery(ctx context.Context, f ScheduleFilter) *gorm.DB {
	q := r.conn(ctx).Model(&Schedule{})
	if f.TourguideID != "" {
		q = q.Where("tourguide_id = ?", f.TourguideID)
	}
	if len(f.TourguideIDs) > 0 {
		q = q.Where("tourguide_id IN ?", f.TourguideIDs)
	}
	if f.DestinationID != "" {
		q = q.Where("destination_id = ?", f.DestinationID)
	}
	if f.Date != "" {
		q = q.Where("date = ?", f.Date)
	}
	if f.Category != "" {
		q = q.Where("category = ?", f.Category)
	}
	if len(f.Statuses) > 0 {
		q = q.Where("status IN ?", f.Statuses)
	}
	if f.UpcomingOnly {
		q = q.Where("starts_at > ?", time.Now().UTC())
	}
	if f.BookableOnly {
		q = q.Where("booked_count < capacity")
	}
	if f.Currency != "" {
		q = q.Where("currency = ?", f.Currency)
		if f.MinPrice != nil {
			q = q.Where("price >= ?", *f.MinPrice)
		}
		if f.MaxPrice != nil {
			q = q.Where("price <= ?", *f.MaxPrice)
		}
	}
	return q
}

func (r *Repository) ListSchedules(ctx context.Context, f ScheduleFilter) ([]Schedule, int64, error) {
	q := r.scheduleQuery(ctx, f)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []Schedule
	if f.Limit == 0 {
		f.Limit = 50
	}
	err := q.Order("starts_at").Limit(f.Limit).Offset(f.Offset).Find(&out).Error
	return out, total, err
}

type GuideFilter struct {
	ScheduleFilter
	Language  string
	MinRating *float64
}

type guideRow struct {
	ID       string
	Matching int
}

// SearchGuides returns verified, active guides with at least one bookable published schedule that
// matches the schedule filter, best rated first.
func (r *Repository) SearchGuides(ctx context.Context, f GuideFilter) ([]guideRow, int64, error) {
	sub := r.scheduleQuery(ctx, f.ScheduleFilter).Select("tourguide_id, COUNT(*) AS matching").Group("tourguide_id")
	q := r.conn(ctx).Table("tourguide_profiles AS tp").
		Select("tp.id, s.matching").
		Joins("JOIN (?) AS s ON s.tourguide_id = tp.id", sub).
		Joins("JOIN users u ON u.id = tp.user_id AND u.status = 'active' AND u.deleted_at IS NULL").
		Where("tp.verification_status = ?", VerificationVerified)
	if f.Language != "" {
		q = q.Where("JSON_CONTAINS(tp.languages, JSON_QUOTE(?))", f.Language)
	}
	if f.MinRating != nil {
		q = q.Where("tp.rating_avg >= ?", *f.MinRating)
	}
	var total int64
	if err := r.conn(ctx).Table("(?) AS t", q).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []guideRow
	err := q.Order("tp.rating_avg DESC, tp.rating_count DESC, s.matching DESC").Limit(f.Limit).Offset(f.Offset).Scan(&rows).Error
	return rows, total, err
}

func (r *Repository) CountActiveForDestination(ctx context.Context, destinationID string) (int64, error) {
	var n int64
	err := r.conn(ctx).Model(&Schedule{}).Where("destination_id = ? AND status IN ? AND ends_at > ?",
		destinationID, []string{ScheduleDraft, SchedulePublished, ScheduleFull}, time.Now().UTC()).Count(&n).Error
	return n, err
}

// EndedSchedules returns published/full schedules whose end time has passed.
func (r *Repository) EndedSchedules(ctx context.Context, before time.Time, limit int) ([]Schedule, error) {
	var out []Schedule
	err := r.conn(ctx).Where("status IN ? AND ends_at < ?", []string{SchedulePublished, ScheduleFull}, before).Limit(limit).Find(&out).Error
	return out, err
}

func (r *Repository) StartingBetween(ctx context.Context, from, to time.Time) ([]Schedule, error) {
	var out []Schedule
	err := r.conn(ctx).Where("status IN ? AND starts_at >= ? AND starts_at < ? AND booked_count > 0",
		[]string{SchedulePublished, ScheduleFull}, from, to).Find(&out).Error
	return out, err
}
