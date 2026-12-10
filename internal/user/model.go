package user

import (
	"time"

	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/platform/types"
)

const (
	StatusActive    = "active"
	StatusInactive  = "inactive"
	StatusSuspended = "suspended"
)

type User struct {
	ID                  string `gorm:"primaryKey"`
	Email               string
	PhoneNumber         *string
	PasswordHash        string `json:"-"`
	Role                string
	AdminRoles          types.Set // admin sub-roles; empty for traveller/tour_guide
	Status              string
	Name                string
	ProfilePhotoKey     *string
	CountryOfOriginID   *string
	DateOfBirth         *types.Date
	PreferredLanguage   string
	EmailVerifiedAt     *time.Time
	TOTPSecretEncrypted []byte     `gorm:"column:totp_secret_encrypted" json:"-"`
	TOTPEnabledAt       *time.Time `gorm:"column:totp_enabled_at"`
	LastLoginAt         *time.Time
	AnonymizedAt        *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
	DeletedAt           gorm.DeletedAt
}

func (u *User) EmailVerified() bool { return u.EmailVerifiedAt != nil }

type TravellerProfile struct {
	ID                      string `gorm:"primaryKey"`
	UserID                  string
	TravelPreferences       types.JSON[[]string]
	PassportNumberEncrypted []byte `json:"-"`
	PassportExpirationDate  *types.Date
	PassportCountryID       *string
	CreatedAt               time.Time
	UpdatedAt               time.Time
}
