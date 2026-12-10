package auth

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

func (r *Repository) CreateRefreshToken(ctx context.Context, t *RefreshToken) error {
	return r.conn(ctx).Create(t).Error
}

// LockRefreshToken loads the token row FOR UPDATE so concurrent refreshes of the same token serialize.
func (r *Repository) LockRefreshToken(ctx context.Context, hash string) (*RefreshToken, error) {
	var t RefreshToken
	err := r.conn(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).First(&t, "token_hash = ?", hash).Error
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *Repository) RevokeToken(ctx context.Context, id string) error {
	return r.conn(ctx).Model(&RefreshToken{}).Where("id = ? AND revoked_at IS NULL", id).Update("revoked_at", time.Now().UTC()).Error
}

func (r *Repository) RevokeFamily(ctx context.Context, familyID string) error {
	return r.conn(ctx).Model(&RefreshToken{}).Where("family_id = ? AND revoked_at IS NULL", familyID).Update("revoked_at", time.Now().UTC()).Error
}

func (r *Repository) RevokeAllForUser(ctx context.Context, userID string) error {
	return r.conn(ctx).Model(&RefreshToken{}).Where("user_id = ? AND revoked_at IS NULL", userID).Update("revoked_at", time.Now().UTC()).Error
}

func (r *Repository) DeleteExpiredTokens(ctx context.Context, before time.Time) (int64, error) {
	res := r.conn(ctx).Where("expires_at < ?", before).Delete(&RefreshToken{})
	return res.RowsAffected, res.Error
}

func (r *Repository) CreateOTP(ctx context.Context, o *EmailOTP) error {
	return r.conn(ctx).Create(o).Error
}

// InvalidateOTPs consumes all open codes of a purpose so only the newest code is ever valid.
func (r *Repository) InvalidateOTPs(ctx context.Context, userID, purpose string) error {
	return r.conn(ctx).Model(&EmailOTP{}).
		Where("user_id = ? AND purpose = ? AND consumed_at IS NULL", userID, purpose).
		Update("consumed_at", time.Now().UTC()).Error
}

func (r *Repository) LatestOpenOTP(ctx context.Context, userID, purpose string) (*EmailOTP, error) {
	var o EmailOTP
	err := r.conn(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND purpose = ? AND consumed_at IS NULL AND expires_at > ?", userID, purpose, time.Now().UTC()).
		Order("created_at DESC").First(&o).Error
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func (r *Repository) UpdateOTP(ctx context.Context, id string, fields map[string]any) error {
	return r.conn(ctx).Model(&EmailOTP{}).Where("id = ?", id).Updates(fields).Error
}

func (r *Repository) DeleteOldOTPs(ctx context.Context, before time.Time) error {
	return r.conn(ctx).Where("created_at < ?", before).Delete(&EmailOTP{}).Error
}
