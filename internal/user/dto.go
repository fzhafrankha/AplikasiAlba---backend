package user

import (
	"time"

	"github.com/zhafran/trevora-backend/internal/platform/types"
)

var TravelPreferenceOptions = []string{"nature", "culture", "shopping", "food", "adventure", "history", "family", "luxury", "budget", "photography"}

type UserView struct {
	ID                string      `json:"id"`
	Email             string      `json:"email"`
	PhoneNumber       *string     `json:"phone_number"`
	Role              string      `json:"role"`
	AdminRoles        []string    `json:"admin_roles,omitempty"`
	Permissions       []string    `json:"permissions,omitempty"`
	Status            string      `json:"status"`
	Name              string      `json:"name"`
	ProfilePhotoURL   string      `json:"profile_photo_url"`
	CountryOfOriginID *string     `json:"country_of_origin_id"`
	DateOfBirth       *types.Date `json:"date_of_birth"`
	PreferredLanguage string      `json:"preferred_language"`
	EmailVerified     bool        `json:"email_verified"`
	MFAEnabled        bool        `json:"mfa_enabled"`
	CreatedAt         time.Time   `json:"created_at"`
}

type TravellerProfileView struct {
	TravelPreferences      []string    `json:"travel_preferences"`
	HasPassport            bool        `json:"has_passport"`
	PassportNumberMasked   string      `json:"passport_number_masked"`
	PassportExpirationDate *types.Date `json:"passport_expiration_date"`
	PassportCountryID      *string     `json:"passport_country_id"`
}

type MeView struct {
	UserView
	Profile any `json:"profile"`
}

type UpdateMeRequest struct {
	Name              *string `json:"name" binding:"omitempty,min=1,max=255"`
	PhoneNumber       *string `json:"phone_number" binding:"omitempty,e164"`
	ProfilePhotoKey   *string `json:"profile_photo_key" binding:"omitempty,max=512"`
	PreferredLanguage *string `json:"preferred_language" binding:"omitempty,bcp47_language_tag"`
	DateOfBirth       *string `json:"date_of_birth" binding:"omitempty,date"`
	CountryOfOriginID *string `json:"country_of_origin_id" binding:"omitempty,uuid"`
}

type UpdateTravellerProfileRequest struct {
	TravelPreferences      *[]string `json:"travel_preferences" binding:"omitempty,max=10,dive,oneof=nature culture shopping food adventure history family luxury budget photography"`
	PassportNumber         *string   `json:"passport_number" binding:"omitempty,min=5,max=20,alphanum"`
	PassportExpirationDate *string   `json:"passport_expiration_date" binding:"omitempty,date"`
	PassportCountryID      *string   `json:"passport_country_id" binding:"omitempty,uuid"`
}

type DeleteAccountRequest struct {
	Password string `json:"password" binding:"required"`
}

type AdminUpdateUserRequest struct {
	Name   *string `json:"name" binding:"omitempty,min=1,max=255"`
	Status *string `json:"status" binding:"omitempty,oneof=active inactive suspended"`
}

type AdminChangeRoleRequest struct {
	Role string `json:"role" binding:"required,oneof=traveller tour_guide admin"`
	// AdminRoles is required when Role is admin.
	AdminRoles []string `json:"admin_roles" binding:"omitempty,max=5,dive,oneof=super_admin finance support content ops"`
}

type AdminCreateUserRequest struct {
	Role       string   `json:"role" binding:"required,oneof=traveller tour_guide admin"`
	AdminRoles []string `json:"admin_roles" binding:"omitempty,max=5,dive,oneof=super_admin finance support content ops"`
	Name       string   `json:"name" binding:"required,min=1,max=255"`
	Email      string   `json:"email" binding:"required,email,max=255"`
	Password   string   `json:"password" binding:"required,min=10,max=72"`
}

type AdminSetAdminRolesRequest struct {
	AdminRoles []string `json:"admin_roles" binding:"required,min=1,max=5,dive,oneof=super_admin finance support content ops"`
}

// Basic is the minimal public identity used by other modules (chat, booking lists).
type Basic struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Role            string `json:"role"`
	ProfilePhotoURL string `json:"profile_photo_url"`
}

func maskPassport(n string) string {
	if len(n) <= 3 {
		return "***"
	}
	return "*****" + n[len(n)-3:]
}
