package user

import (
	"context"
	"strings"

	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/platform/database"
)

type Repository struct{ db *gorm.DB }

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) conn(ctx context.Context) *gorm.DB { return database.Conn(ctx, r.db) }

func (r *Repository) Create(ctx context.Context, u *User) error { return r.conn(ctx).Create(u).Error }

func (r *Repository) CreateTravellerProfile(ctx context.Context, p *TravellerProfile) error {
	return r.conn(ctx).Create(p).Error
}

func (r *Repository) FindByID(ctx context.Context, id string) (*User, error) {
	var u User
	if err := r.conn(ctx).First(&u, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *Repository) FindByIdentifier(ctx context.Context, identifier string) (*User, error) {
	var u User
	q := r.conn(ctx)
	if strings.Contains(identifier, "@") {
		q = q.Where("email = ?", strings.ToLower(identifier))
	} else {
		q = q.Where("phone_number = ?", identifier)
	}
	if err := q.First(&u).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *Repository) Update(ctx context.Context, id string, fields map[string]any) error {
	return r.conn(ctx).Model(&User{}).Where("id = ?", id).Updates(fields).Error
}

func (r *Repository) TravellerProfile(ctx context.Context, userID string) (*TravellerProfile, error) {
	var p TravellerProfile
	if err := r.conn(ctx).First(&p, "user_id = ?", userID).Error; err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *Repository) UpdateTravellerProfile(ctx context.Context, userID string, fields map[string]any) error {
	return r.conn(ctx).Model(&TravellerProfile{}).Where("user_id = ?", userID).Updates(fields).Error
}

func (r *Repository) FindByIDs(ctx context.Context, ids []string) ([]User, error) {
	var out []User
	if len(ids) == 0 {
		return out, nil
	}
	err := r.conn(ctx).Unscoped().Where("id IN ?", ids).Find(&out).Error
	return out, err
}

type ListFilter struct {
	Role, Status, Search string
	Limit, Offset        int
}

func (r *Repository) List(ctx context.Context, f ListFilter) ([]User, int64, error) {
	q := r.conn(ctx).Model(&User{})
	if f.Role != "" {
		q = q.Where("role = ?", f.Role)
	}
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Search != "" {
		like := "%" + escapeLike(f.Search) + "%"
		q = q.Where("name LIKE ? OR email LIKE ?", like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []User
	err := q.Order("created_at DESC").Limit(f.Limit).Offset(f.Offset).Find(&out).Error
	return out, total, err
}

func (r *Repository) CountByRole(ctx context.Context) (map[string]int64, error) {
	var rows []struct {
		Role  string
		Count int64
	}
	if err := r.conn(ctx).Model(&User{}).Select("role, COUNT(*) AS count").Group("role").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, row := range rows {
		out[row.Role] = row.Count
	}
	return out, nil
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
