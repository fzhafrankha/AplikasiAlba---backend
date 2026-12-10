package country

import (
	"context"
	"encoding/json"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/zhafran/trevora-backend/internal/platform/database"
)

type Repository struct{ db *gorm.DB }

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) conn(ctx context.Context) *gorm.DB { return database.Conn(ctx, r.db) }

func likePattern(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s) + "%"
}

func (r *Repository) ListCountries(ctx context.Context, search string) ([]Country, error) {
	q := r.conn(ctx).Model(&Country{})
	if search != "" {
		like := likePattern(search)
		q = q.Where("name LIKE ? OR official_name LIKE ? OR iso_code = ? OR iso2 = ?", like, like, strings.ToUpper(search), strings.ToUpper(search))
	}
	var out []Country
	err := q.Order("name").Find(&out).Error
	return out, err
}

func (r *Repository) Country(ctx context.Context, id string) (*Country, error) {
	var c Country
	if err := r.conn(ctx).First(&c, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *Repository) CountriesByIDs(ctx context.Context, ids []string) ([]Country, error) {
	var out []Country
	err := r.conn(ctx).Unscoped().Where("id IN ?", ids).Find(&out).Error
	return out, err
}

func (r *Repository) Save(ctx context.Context, v any) error { return r.conn(ctx).Save(v).Error }

func (r *Repository) Create(ctx context.Context, v any) error { return r.conn(ctx).Create(v).Error }

func (r *Repository) Updates(ctx context.Context, model any, id string, fields map[string]any) error {
	return r.conn(ctx).Model(model).Where("id = ?", id).Updates(fields).Error
}

func (r *Repository) SoftDelete(ctx context.Context, model any, id string) error {
	return r.conn(ctx).Where("id = ?", id).Delete(model).Error
}

type DestinationFilter struct {
	CountryID string
	Search    string
	Interests []string
	Limit     int
	Offset    int
}

func (r *Repository) ListDestinations(ctx context.Context, f DestinationFilter) ([]Destination, int64, error) {
	q := r.conn(ctx).Model(&Destination{})
	if f.CountryID != "" {
		q = q.Where("destinations.country_id = ?", f.CountryID)
	}
	if f.Search != "" {
		like := likePattern(f.Search)
		q = q.Joins("JOIN countries ON countries.id = destinations.country_id").
			Where("destinations.name LIKE ? OR countries.name LIKE ?", like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	q = q.Select("destinations.*")
	if len(f.Interests) > 0 {
		b, _ := json.Marshal(f.Interests)
		// Rank interest matches first instead of filtering them out, so search never returns empty
		// just because tags are not curated yet.
		q = q.Order(clause.OrderBy{Expression: clause.Expr{
			SQL:  "JSON_OVERLAPS(COALESCE(destinations.tags, JSON_ARRAY()), CAST(? AS JSON)) DESC",
			Vars: []any{string(b)},
		}})
	}
	var out []Destination
	err := q.Order("destinations.popularity_score DESC, destinations.name").Limit(f.Limit).Offset(f.Offset).Find(&out).Error
	return out, total, err
}

func (r *Repository) Destination(ctx context.Context, id string) (*Destination, error) {
	var d Destination
	if err := r.conn(ctx).First(&d, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &d, nil
}

func (r *Repository) DestinationsByIDs(ctx context.Context, ids []string) ([]Destination, error) {
	var out []Destination
	err := r.conn(ctx).Unscoped().Where("id IN ?", ids).Find(&out).Error
	return out, err
}

func (r *Repository) PopularDestinations(ctx context.Context, countryID string, n int) ([]Destination, error) {
	var out []Destination
	err := r.conn(ctx).Where("country_id = ?", countryID).Order("popularity_score DESC, name").Limit(n).Find(&out).Error
	return out, err
}

type PlaceFilter struct {
	DestinationID string
	Category      string
	Search        string
	Limit, Offset int
}

func (r *Repository) ListPlaces(ctx context.Context, f PlaceFilter) ([]TouristPlace, int64, error) {
	q := r.conn(ctx).Model(&TouristPlace{})
	if f.DestinationID != "" {
		q = q.Where("destination_id = ?", f.DestinationID)
	}
	if f.Category != "" {
		q = q.Where("category = ?", f.Category)
	}
	if f.Search != "" {
		q = q.Where("name LIKE ?", likePattern(f.Search))
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []TouristPlace
	err := q.Order("rating IS NULL, rating DESC, name").Limit(f.Limit).Offset(f.Offset).Find(&out).Error
	return out, total, err
}

func (r *Repository) Place(ctx context.Context, id string) (*TouristPlace, error) {
	var p TouristPlace
	if err := r.conn(ctx).First(&p, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *Repository) PlacesByIDs(ctx context.Context, ids []string) ([]TouristPlace, error) {
	var out []TouristPlace
	err := r.conn(ctx).Where("id IN ?", ids).Find(&out).Error
	return out, err
}

func (r *Repository) CrowdPatterns(ctx context.Context, placeIDs []string) ([]CrowdPattern, error) {
	var out []CrowdPattern
	if len(placeIDs) == 0 {
		return out, nil
	}
	err := r.conn(ctx).Where("tourist_place_id IN ?", placeIDs).Order("day_of_week, hour").Find(&out).Error
	return out, err
}

func (r *Repository) ReplaceCrowdPatterns(ctx context.Context, placeID string, rows []CrowdPattern) error {
	if err := r.conn(ctx).Where("tourist_place_id = ?", placeID).Delete(&CrowdPattern{}).Error; err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	return r.conn(ctx).Create(&rows).Error
}

func (r *Repository) Count(ctx context.Context, model any, where string, args ...any) (int64, error) {
	var n int64
	q := r.conn(ctx).Model(model)
	if where != "" {
		q = q.Where(where, args...)
	}
	err := q.Count(&n).Error
	return n, err
}
