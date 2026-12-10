package auth

import "time"

type RefreshToken struct {
	ID        string `gorm:"primaryKey"`
	UserID    string
	FamilyID  string
	TokenHash string `json:"-"`
	ExpiresAt time.Time
	RevokedAt *time.Time
	UserAgent *string
	IP        *string
	CreatedAt time.Time
}

const (
	PurposeVerifyEmail   = "verify_email"
	PurposeResetPassword = "reset_password"
	PurposeMFALogin      = "mfa_login"
	PurposeMFAEmailSetup = "mfa_email_setup"
)

type EmailOTP struct {
	ID         string `gorm:"primaryKey"`
	UserID     string
	Purpose    string
	CodeHash   string `json:"-"`
	Attempts   int
	ExpiresAt  time.Time
	ConsumedAt *time.Time
	CreatedAt  time.Time
}

func (EmailOTP) TableName() string { return "email_otps" }
