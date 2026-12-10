package auth

import (
	"time"

	"github.com/zhafran/trevora-backend/internal/user"
)

type RegisterRequest struct {
	Role              string `json:"role" binding:"required,oneof=traveller tour_guide"`
	Name              string `json:"name" binding:"required,min=1,max=255"`
	Email             string `json:"email" binding:"required,email,max=255"`
	PhoneNumber       string `json:"phone_number" binding:"omitempty,e164"`
	Password          string `json:"password" binding:"required,min=8,max=72"`
	CountryOfOriginID string `json:"country_of_origin_id" binding:"omitempty,uuid"`
	DateOfBirth       string `json:"date_of_birth" binding:"omitempty,date"`
	PreferredLanguage string `json:"preferred_language" binding:"omitempty,bcp47_language_tag"`
}

type LoginRequest struct {
	Identifier string `json:"identifier" binding:"required,max=255"`
	Password   string `json:"password" binding:"required,max=72"`
}

type RefreshRequest struct {
	RefreshToken string `json:"refresh_token" binding:"required,max=200"`
}

type MFASetupRequest struct {
	MFAToken string `json:"mfa_token" binding:"required"`
}

type MFAVerifyRequest struct {
	MFAToken string `json:"mfa_token" binding:"required"`
	Code     string `json:"code" binding:"required,len=6,numeric"`
	// Method is "totp" (default) or "email", the backup address.
	Method string `json:"method" binding:"omitempty,oneof=totp email"`
}

type MFAEmailSent struct {
	SentTo string `json:"sent_to"`
}

type BackupEmailStatus struct {
	Email    string `json:"email"`
	Verified bool   `json:"verified"`
}

type SetBackupEmailRequest struct {
	Email           string `json:"email" binding:"required,email,max=255"`
	CurrentPassword string `json:"current_password" binding:"required,max=72"`
}

type VerifyEmailRequest struct {
	Code string `json:"code" binding:"required,len=6,numeric"`
}

type ForgotPasswordRequest struct {
	Email string `json:"email" binding:"required,email"`
}

type ResetPasswordRequest struct {
	Email       string `json:"email" binding:"required,email"`
	Code        string `json:"code" binding:"required,len=6,numeric"`
	NewPassword string `json:"new_password" binding:"required,min=8,max=72"`
}

type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password" binding:"required,max=72"`
	NewPassword     string `json:"new_password" binding:"required,min=8,max=72"`
}

type Tokens struct {
	AccessToken           string    `json:"access_token"`
	AccessTokenExpiresAt  time.Time `json:"access_token_expires_at"`
	RefreshToken          string    `json:"refresh_token"`
	RefreshTokenExpiresAt time.Time `json:"refresh_token_expires_at"`
	TokenType             string    `json:"token_type"`
}

type AuthResponse struct {
	User   *user.UserView `json:"user,omitempty"`
	Tokens *Tokens        `json:"tokens,omitempty"`
	// Set for admins: the client must complete /auth/mfa/verify (after /auth/mfa/setup when
	// MFASetupRequired) to obtain tokens.
	MFARequired       bool   `json:"mfa_required"`
	MFASetupRequired  bool   `json:"mfa_setup_required,omitempty"`
	MFAEmailAvailable bool   `json:"mfa_email_available,omitempty"`
	MFAToken          string `json:"mfa_token,omitempty"`
}

type MFASetupResponse struct {
	Secret     string `json:"secret"`
	OTPAuthURL string `json:"otpauth_url"`
}
