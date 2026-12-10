package user

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/crypto"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/types"
	"github.com/zhafran/trevora-backend/internal/upload"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const bcryptCost = 12

var (
	ErrUserNotFound    = apperr.NotFound("USER_NOT_FOUND", "Pengguna tidak ditemukan.")
	ErrEmailTaken      = apperr.Conflict("EMAIL_ALREADY_REGISTERED", "Email sudah terdaftar.")
	ErrPhoneTaken      = apperr.Conflict("PHONE_ALREADY_REGISTERED", "Nomor telepon sudah terdaftar.")
	ErrInvalidPassword = apperr.Unauthorized("INVALID_PASSWORD", "Password salah.")
)

// GuideProfiles is implemented by the tourguide module, which owns tourguide_profiles.
type GuideProfiles interface {
	EnsureProfile(ctx context.Context, userID string) error
	ProfileForUser(ctx context.Context, userID string) (any, error)
}

// AccountParticipant lets other modules contribute to data export and account deletion (UU PDP).
type AccountParticipant interface {
	ExportUserData(ctx context.Context, userID string) (map[string]any, error)
	// CanDeleteUser returns an *apperr.Error when deletion must be refused (e.g. active bookings).
	CanDeleteUser(ctx context.Context, userID string) error
	AnonymizeUser(ctx context.Context, userID string) error
}

type Service struct {
	repo         *Repository
	db           *gorm.DB
	cipher       *crypto.Cipher
	uploads      *upload.Service
	audit        *audit.Logger
	rdb          *redis.Client
	accessTTL    time.Duration
	guides       GuideProfiles
	participants []AccountParticipant
}

func NewService(repo *Repository, db *gorm.DB, cipher *crypto.Cipher, uploads *upload.Service, audit *audit.Logger, rdb *redis.Client, accessTTL time.Duration) *Service {
	return &Service{repo: repo, db: db, cipher: cipher, uploads: uploads, audit: audit, rdb: rdb, accessTTL: accessTTL}
}

func (s *Service) SetGuideProfiles(g GuideProfiles) { s.guides = g }

func (s *Service) AddAccountParticipant(p AccountParticipant) {
	s.participants = append(s.participants, p)
}

func HashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcryptCost)
	return string(b), err
}

// dummyHash keeps login timing similar whether or not the account exists.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("timing-equalizer"), bcryptCost)

func CheckPassword(hash, pw string) bool {
	if hash == "" {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(pw))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

type CreateParams struct {
	Role              string
	AdminRoles        []string
	Name              string
	Email             string
	PhoneNumber       string
	Password          string
	CountryOfOriginID string
	DateOfBirth       string
	PreferredLanguage string
}

func (s *Service) Create(ctx context.Context, p CreateParams) (*User, error) {
	hash, err := HashPassword(p.Password)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	u := &User{
		ID:                uuid.NewString(),
		Email:             strings.ToLower(strings.TrimSpace(p.Email)),
		PasswordHash:      hash,
		Role:              p.Role,
		AdminRoles:        types.Set(p.AdminRoles),
		Status:            StatusActive,
		Name:              strings.TrimSpace(p.Name),
		PreferredLanguage: "id",
	}
	if p.PreferredLanguage != "" {
		u.PreferredLanguage = p.PreferredLanguage
	}
	if p.PhoneNumber != "" {
		u.PhoneNumber = &p.PhoneNumber
	}
	if p.CountryOfOriginID != "" {
		u.CountryOfOriginID = &p.CountryOfOriginID
	}
	if p.DateOfBirth != "" {
		d, err := types.ParseDate(p.DateOfBirth)
		if err != nil {
			return nil, apperr.ErrValidation
		}
		u.DateOfBirth = &d
	}
	err = database.InTx(ctx, s.db, func(ctx context.Context) error {
		if err := s.repo.Create(ctx, u); err != nil {
			return err
		}
		return s.ensureRoleProfile(ctx, u.ID, u.Role)
	})
	if database.IsDuplicate(err) {
		if strings.Contains(err.Error(), "phone") {
			return nil, ErrPhoneTaken
		}
		return nil, ErrEmailTaken
	}
	if err != nil {
		if e, ok := apperr.As(err); ok {
			return nil, e
		}
		if strings.Contains(err.Error(), "fk_users_country") || strings.Contains(err.Error(), "foreign key") {
			return nil, apperr.Unprocessable("INVALID_COUNTRY", "Negara asal tidak ditemukan.")
		}
		return nil, apperr.Internal(err)
	}
	return u, nil
}

func (s *Service) ensureRoleProfile(ctx context.Context, userID, role string) error {
	switch role {
	case authn.RoleTraveller:
		if _, err := s.repo.TravellerProfile(ctx, userID); err == nil {
			return nil
		}
		return s.repo.CreateTravellerProfile(ctx, &TravellerProfile{ID: uuid.NewString(), UserID: userID})
	case authn.RoleTourGuide:
		if s.guides == nil {
			return fmt.Errorf("guide profile provider not wired")
		}
		return s.guides.EnsureProfile(ctx, userID)
	}
	return nil
}

func (s *Service) Get(ctx context.Context, id string) (*User, error) {
	u, err := s.repo.FindByID(ctx, id)
	if database.IsNotFound(err) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return u, nil
}

// FindForLogin returns (nil, nil) when no account matches so callers can avoid user enumeration.
func (s *Service) FindForLogin(ctx context.Context, identifier string) (*User, error) {
	u, err := s.repo.FindByIdentifier(ctx, strings.TrimSpace(identifier))
	if database.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return u, nil
}

func (s *Service) update(ctx context.Context, id string, fields map[string]any) error {
	if err := s.repo.Update(ctx, id, fields); err != nil {
		if database.IsDuplicate(err) {
			return ErrPhoneTaken
		}
		return apperr.Internal(err)
	}
	return nil
}

func (s *Service) MarkEmailVerified(ctx context.Context, id string) error {
	return s.update(ctx, id, map[string]any{"email_verified_at": time.Now().UTC()})
}

func (s *Service) SetPassword(ctx context.Context, id, pw string) error {
	hash, err := HashPassword(pw)
	if err != nil {
		return apperr.Internal(err)
	}
	return s.update(ctx, id, map[string]any{"password_hash": hash})
}

func (s *Service) SetMFAEmail(ctx context.Context, id, email string) error {
	return s.update(ctx, id, map[string]any{"mfa_email": email, "mfa_email_verified_at": nil})
}

func (s *Service) MarkMFAEmailVerified(ctx context.Context, id string) error {
	return s.update(ctx, id, map[string]any{"mfa_email_verified_at": time.Now().UTC()})
}

func (s *Service) TouchLogin(ctx context.Context, id string) {
	_ = s.repo.Update(ctx, id, map[string]any{"last_login_at": time.Now().UTC()})
}

func (s *Service) SetTOTPSecret(ctx context.Context, id, secret string, enabled bool) error {
	enc, err := s.cipher.Encrypt(secret)
	if err != nil {
		return apperr.Internal(err)
	}
	fields := map[string]any{"totp_secret_encrypted": enc, "totp_enabled_at": nil}
	if enabled {
		fields["totp_enabled_at"] = time.Now().UTC()
	}
	return s.update(ctx, id, fields)
}

func (s *Service) EnableTOTP(ctx context.Context, id string) error {
	return s.update(ctx, id, map[string]any{"totp_enabled_at": time.Now().UTC()})
}

func (s *Service) TOTPSecret(u *User) (string, error) { return s.cipher.Decrypt(u.TOTPSecretEncrypted) }

func (s *Service) View(u *User) UserView {
	v := UserView{
		ID: u.ID, Email: u.Email, PhoneNumber: u.PhoneNumber, Role: u.Role, Status: u.Status, Name: u.Name,
		CountryOfOriginID: u.CountryOfOriginID, DateOfBirth: u.DateOfBirth, PreferredLanguage: u.PreferredLanguage,
		EmailVerified: u.EmailVerified(), MFAEnabled: u.TOTPEnabledAt != nil, CreatedAt: u.CreatedAt,
	}
	if u.Role == authn.RoleAdmin {
		v.AdminRoles = append([]string{}, u.AdminRoles...)
		for _, p := range authn.PermissionsFor(u.AdminRoles) {
			v.Permissions = append(v.Permissions, string(p))
		}
	}
	if u.ProfilePhotoKey != nil {
		v.ProfilePhotoURL = s.uploads.PublicURL(*u.ProfilePhotoKey)
	}
	return v
}

func (s *Service) Me(ctx context.Context, id string) (*MeView, error) {
	u, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	out := &MeView{UserView: s.View(u)}
	switch u.Role {
	case authn.RoleTraveller:
		p, err := s.travellerProfileView(ctx, id)
		if err != nil {
			return nil, err
		}
		out.Profile = p
	case authn.RoleTourGuide:
		p, err := s.guides.ProfileForUser(ctx, id)
		if err != nil {
			return nil, err
		}
		out.Profile = p
	}
	return out, nil
}

func (s *Service) travellerProfileView(ctx context.Context, userID string) (*TravellerProfileView, error) {
	p, err := s.repo.TravellerProfile(ctx, userID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	v := &TravellerProfileView{
		TravelPreferences:      p.TravelPreferences.V,
		PassportExpirationDate: p.PassportExpirationDate,
		PassportCountryID:      p.PassportCountryID,
	}
	if v.TravelPreferences == nil {
		v.TravelPreferences = []string{}
	}
	if len(p.PassportNumberEncrypted) > 0 {
		n, err := s.cipher.Decrypt(p.PassportNumberEncrypted)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		v.HasPassport = true
		v.PassportNumberMasked = maskPassport(n)
	}
	return v, nil
}

func (s *Service) UpdateMe(ctx context.Context, id string, req UpdateMeRequest) (*MeView, error) {
	fields := map[string]any{}
	if req.Name != nil {
		fields["name"] = strings.TrimSpace(*req.Name)
	}
	if req.PhoneNumber != nil {
		fields["phone_number"] = *req.PhoneNumber
	}
	if req.PreferredLanguage != nil {
		fields["preferred_language"] = *req.PreferredLanguage
	}
	if req.CountryOfOriginID != nil {
		fields["country_of_origin_id"] = *req.CountryOfOriginID
	}
	if req.DateOfBirth != nil {
		d, _ := types.ParseDate(*req.DateOfBirth)
		fields["date_of_birth"] = d
	}
	if req.ProfilePhotoKey != nil {
		obj, err := s.uploads.Verify(ctx, id, upload.PurposeProfilePhoto, *req.ProfilePhotoKey)
		if err != nil {
			return nil, err
		}
		fields["profile_photo_key"] = obj.Key
	}
	if len(fields) > 0 {
		if err := s.update(ctx, id, fields); err != nil {
			if strings.Contains(fmt.Sprint(err), "foreign key") {
				return nil, apperr.Unprocessable("INVALID_COUNTRY", "Negara tidak ditemukan.")
			}
			return nil, err
		}
	}
	return s.Me(ctx, id)
}

func (s *Service) UpdateTravellerProfile(ctx context.Context, id string, req UpdateTravellerProfileRequest) (*MeView, error) {
	fields := map[string]any{}
	if req.TravelPreferences != nil {
		fields["travel_preferences"] = types.NewJSON(*req.TravelPreferences)
	}
	if req.PassportNumber != nil {
		enc, err := s.cipher.Encrypt(strings.ToUpper(*req.PassportNumber))
		if err != nil {
			return nil, apperr.Internal(err)
		}
		fields["passport_number_encrypted"] = enc
	}
	if req.PassportExpirationDate != nil {
		d, _ := types.ParseDate(*req.PassportExpirationDate)
		fields["passport_expiration_date"] = d
	}
	if req.PassportCountryID != nil {
		fields["passport_country_id"] = *req.PassportCountryID
	}
	if len(fields) > 0 {
		if err := s.repo.UpdateTravellerProfile(ctx, id, fields); err != nil {
			if strings.Contains(err.Error(), "foreign key") {
				return nil, apperr.Unprocessable("INVALID_COUNTRY", "Negara paspor tidak ditemukan.")
			}
			return nil, apperr.Internal(err)
		}
	}
	return s.Me(ctx, id)
}

type Passport struct {
	Number         string
	ExpirationDate *types.Date
	CountryID      *string
}

// Passport returns the decrypted passport of userID. Only call it on behalf of the owner.
func (s *Service) Passport(ctx context.Context, userID string) (*Passport, error) {
	p, err := s.repo.TravellerProfile(ctx, userID)
	if database.IsNotFound(err) {
		return &Passport{}, nil
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	n, err := s.cipher.Decrypt(p.PassportNumberEncrypted)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return &Passport{Number: n, ExpirationDate: p.PassportExpirationDate, CountryID: p.PassportCountryID}, nil
}

// NationalityID is the passport country, falling back to country of origin.
func (s *Service) NationalityID(ctx context.Context, userID string) (string, error) {
	u, err := s.Get(ctx, userID)
	if err != nil {
		return "", err
	}
	if p, err := s.repo.TravellerProfile(ctx, userID); err == nil && p.PassportCountryID != nil {
		return *p.PassportCountryID, nil
	}
	return types.Deref(u.CountryOfOriginID), nil
}

func (s *Service) TravelPreferences(ctx context.Context, userID string) []string {
	if p, err := s.repo.TravellerProfile(ctx, userID); err == nil {
		return p.TravelPreferences.V
	}
	return nil
}

func (s *Service) Basics(ctx context.Context, ids []string) (map[string]Basic, error) {
	users, err := s.repo.FindByIDs(ctx, ids)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make(map[string]Basic, len(users))
	for _, u := range users {
		b := Basic{ID: u.ID, Name: u.Name, Role: u.Role}
		if u.ProfilePhotoKey != nil {
			b.ProfilePhotoURL = s.uploads.PublicURL(*u.ProfilePhotoKey)
		}
		out[u.ID] = b
	}
	return out, nil
}

// DisplayName is what other tour participants and guides may see (privacy rule, product.md §51).
func DisplayName(name string) string {
	parts := strings.Fields(name)
	if len(parts) <= 1 {
		return name
	}
	return parts[0] + " " + string([]rune(parts[len(parts)-1])[0]) + "."
}

// revokeAccess invalidates outstanding access tokens and refresh sessions of userID.
func (s *Service) revokeAccess(ctx context.Context, userID string) {
	_ = s.rdb.Set(ctx, authn.RevokedBeforeKey(userID), time.Now().Unix(), s.accessTTL+time.Minute).Err()
	if RevokeSessions != nil {
		_ = RevokeSessions(ctx, userID)
	}
	if DisconnectRealtime != nil {
		DisconnectRealtime(ctx, userID)
	}
}

// DisconnectRealtime is set by the app to close the user's open WebSocket connections.
var DisconnectRealtime func(ctx context.Context, userID string)

// RevokeSessions is set by the auth module so account changes can kill refresh tokens.
var RevokeSessions func(ctx context.Context, userID string) error

func (s *Service) ExportData(ctx context.Context, userID string) (map[string]any, error) {
	me, err := s.Me(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"exported_at": time.Now().UTC(), "account": me}
	if pp, err := s.Passport(ctx, userID); err == nil && pp.Number != "" {
		out["passport"] = map[string]any{"number": pp.Number, "expiration_date": pp.ExpirationDate, "country_id": pp.CountryID}
	}
	for _, p := range s.participants {
		data, err := p.ExportUserData(ctx, userID)
		if err != nil {
			return nil, err
		}
		for k, v := range data {
			out[k] = v
		}
	}
	s.audit.Record(ctx, audit.Entry{ActorID: userID, Action: "account.data_exported", TargetType: "user", TargetID: userID})
	return out, nil
}

// DeleteAccount anonymizes the account. Booking/payment rows are kept for accounting but no longer
// point to identifiable personal data.
func (s *Service) DeleteAccount(ctx context.Context, userID, password string) error {
	u, err := s.Get(ctx, userID)
	if err != nil {
		return err
	}
	if !CheckPassword(u.PasswordHash, password) {
		return ErrInvalidPassword
	}
	if u.Role == authn.RoleAdmin {
		return apperr.Unprocessable("ADMIN_CANNOT_SELF_DELETE", "Akun admin harus dinonaktifkan oleh admin lain.")
	}
	for _, p := range s.participants {
		if err := p.CanDeleteUser(ctx, userID); err != nil {
			return err
		}
	}
	err = database.InTx(ctx, s.db, func(ctx context.Context) error {
		for _, p := range s.participants {
			if err := p.AnonymizeUser(ctx, userID); err != nil {
				return err
			}
		}
		now := time.Now().UTC()
		if err := s.repo.UpdateTravellerProfile(ctx, userID, map[string]any{
			"passport_number_encrypted": nil, "passport_expiration_date": nil, "passport_country_id": nil, "travel_preferences": nil,
		}); err != nil {
			return err
		}
		return s.repo.Update(ctx, userID, map[string]any{
			"email":                 fmt.Sprintf("deleted+%s@deleted.invalid", userID),
			"phone_number":          nil,
			"name":                  "Pengguna Terhapus",
			"profile_photo_key":     nil,
			"date_of_birth":         nil,
			"password_hash":         "",
			"totp_secret_encrypted": nil,
			"totp_enabled_at":       nil,
			"mfa_email":             nil,
			"mfa_email_verified_at": nil,
			"status":                StatusInactive,
			"anonymized_at":         now,
		})
	})
	if err != nil {
		if e, ok := apperr.As(err); ok {
			return e
		}
		return apperr.Internal(err)
	}
	if u.ProfilePhotoKey != nil {
		_ = s.uploads.Delete(ctx, *u.ProfilePhotoKey)
	}
	s.revokeAccess(ctx, userID)
	s.audit.Record(ctx, audit.Entry{ActorID: userID, Action: "account.deleted", TargetType: "user", TargetID: userID})
	return nil
}

// ---- admin operations ----

func (s *Service) AdminList(ctx context.Context, f ListFilter) ([]UserView, int64, error) {
	users, total, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, 0, apperr.Internal(err)
	}
	out := make([]UserView, len(users))
	for i := range users {
		out[i] = s.View(&users[i])
	}
	return out, total, nil
}

func (s *Service) AdminCreate(ctx context.Context, actor authn.Principal, req AdminCreateUserRequest) (*UserView, error) {
	var adminRoles []string
	if req.Role == authn.RoleAdmin {
		if !actor.Can(authn.PermAdminsManage) {
			return nil, apperr.ErrForbidden
		}
		var err error
		if adminRoles, err = normalizeAdminRoles(req.AdminRoles); err != nil {
			return nil, err
		}
	}
	u, err := s.Create(ctx, CreateParams{Role: req.Role, AdminRoles: adminRoles, Name: req.Name, Email: req.Email, Password: req.Password})
	if err != nil {
		return nil, err
	}
	// Admin-created accounts are trusted for email ownership; admins still must enrol TOTP on login.
	_ = s.MarkEmailVerified(ctx, u.ID)
	s.audit.Record(ctx, audit.Entry{ActorID: actor.UserID, Action: "admin.create_user", TargetType: "user", TargetID: u.ID,
		Metadata: map[string]any{"role": req.Role, "admin_roles": adminRoles}})
	v := s.View(u)
	return &v, nil
}

var (
	ErrAdminRolesRequired = apperr.Unprocessable("ADMIN_ROLES_REQUIRED", "Admin wajib memiliki minimal satu sub-role.")
	ErrLastSuperAdmin     = apperr.Unprocessable("LAST_SUPER_ADMIN", "Harus tersisa minimal satu super admin aktif.")
)

// normalizeAdminRoles dedupes and orders sub-roles; an admin needs at least one.
func normalizeAdminRoles(in []string) ([]string, error) {
	out := []string{}
	for _, r := range authn.AdminRoles {
		if slices.Contains(in, r) {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, ErrAdminRolesRequired
	}
	return out, nil
}

func isActiveSuperAdmin(u *User) bool {
	return u.Role == authn.RoleAdmin && u.Status == StatusActive && slices.Contains(u.AdminRoles, authn.AdminSuper)
}

// ensureOtherSuperAdmin fails when u is the last active super admin, so the platform never loses
// the only accounts able to manage admins and settings. The count runs under a row lock.
func (s *Service) ensureOtherSuperAdmin(ctx context.Context, u *User) error {
	if !isActiveSuperAdmin(u) {
		return nil
	}
	var n int64
	err := database.Conn(ctx, s.db).Model(&User{}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id <> ? AND role = ? AND status = ? AND FIND_IN_SET(?, admin_roles) > 0", u.ID, authn.RoleAdmin, StatusActive, authn.AdminSuper).
		Count(&n).Error
	if err != nil {
		return apperr.Internal(err)
	}
	if n == 0 {
		return ErrLastSuperAdmin
	}
	return nil
}

// AdminSetAdminRoles replaces an admin's sub-roles (super admin only, enforced by the route).
func (s *Service) AdminSetAdminRoles(ctx context.Context, actor authn.Principal, userID string, roles []string) (*UserView, error) {
	roles, err := normalizeAdminRoles(roles)
	if err != nil {
		return nil, err
	}
	var before []string
	err = database.InTx(ctx, s.db, func(ctx context.Context) error {
		u, err := s.Get(ctx, userID)
		if err != nil {
			return err
		}
		if u.Role != authn.RoleAdmin {
			return apperr.Unprocessable("NOT_AN_ADMIN", "User ini bukan admin.")
		}
		before = u.AdminRoles
		if !slices.Contains(roles, authn.AdminSuper) {
			if actor.UserID == userID && slices.Contains(u.AdminRoles, authn.AdminSuper) {
				return apperr.Unprocessable("CANNOT_REMOVE_OWN_SUPER_ADMIN", "Tidak dapat mencabut super admin dari akun sendiri.")
			}
			if err := s.ensureOtherSuperAdmin(ctx, u); err != nil {
				return err
			}
		}
		return s.repo.Update(ctx, userID, map[string]any{"admin_roles": types.Set(roles)})
	})
	if err != nil {
		if e, ok := apperr.As(err); ok {
			return nil, e
		}
		return nil, apperr.Internal(err)
	}
	// Sub-roles live in the access token; force a fresh login so they apply immediately.
	s.revokeAccess(ctx, userID)
	s.audit.Record(ctx, audit.Entry{ActorID: actor.UserID, Action: "admin.change_admin_roles", TargetType: "user", TargetID: userID,
		Metadata: map[string]any{"from": before, "to": roles}})
	u, err := s.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	v := s.View(u)
	return &v, nil
}

func (s *Service) AdminUpdate(ctx context.Context, actor authn.Principal, userID string, req AdminUpdateUserRequest) (*UserView, error) {
	adminID := actor.UserID
	u, err := s.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	if u.Role == authn.RoleAdmin && adminID != userID && !actor.Can(authn.PermAdminsManage) {
		return nil, apperr.ErrForbidden
	}
	if adminID == userID && req.Status != nil && *req.Status != StatusActive {
		return nil, apperr.Unprocessable("CANNOT_DISABLE_SELF", "Admin tidak dapat menonaktifkan akunnya sendiri.")
	}
	if req.Status != nil && *req.Status != StatusActive {
		if err := s.ensureOtherSuperAdmin(ctx, u); err != nil {
			return nil, err
		}
	}
	fields := map[string]any{}
	if req.Name != nil {
		fields["name"] = *req.Name
	}
	if req.Status != nil {
		fields["status"] = *req.Status
	}
	if len(fields) > 0 {
		if err := s.update(ctx, userID, fields); err != nil {
			return nil, err
		}
	}
	if req.Status != nil && *req.Status != u.Status {
		if *req.Status != StatusActive {
			s.revokeAccess(ctx, userID)
		}
		s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.change_user_status", TargetType: "user", TargetID: userID,
			Metadata: map[string]any{"from": u.Status, "to": *req.Status}})
	}
	u, err = s.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	v := s.View(u)
	return &v, nil
}

func (s *Service) AdminChangeRole(ctx context.Context, actor authn.Principal, userID string, req AdminChangeRoleRequest) (*UserView, error) {
	adminID, role := actor.UserID, req.Role
	if adminID == userID {
		return nil, apperr.Unprocessable("CANNOT_CHANGE_OWN_ROLE", "Admin tidak dapat mengubah role sendiri.")
	}
	u, err := s.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	if u.Role == role {
		v := s.View(u)
		return &v, nil
	}
	// Granting or removing admin access is reserved for super admins.
	if (role == authn.RoleAdmin || u.Role == authn.RoleAdmin) && !actor.Can(authn.PermAdminsManage) {
		return nil, apperr.ErrForbidden
	}
	var adminRoles types.Set
	if role == authn.RoleAdmin {
		if adminRoles, err = normalizeAdminRoles(req.AdminRoles); err != nil {
			return nil, err
		}
	}
	err = database.InTx(ctx, s.db, func(ctx context.Context) error {
		if err := s.ensureOtherSuperAdmin(ctx, u); err != nil {
			return err
		}
		if err := s.repo.Update(ctx, userID, map[string]any{"role": role, "admin_roles": adminRoles}); err != nil {
			return err
		}
		return s.ensureRoleProfile(ctx, userID, role)
	})
	if err != nil {
		if e, ok := apperr.As(err); ok {
			return nil, e
		}
		return nil, apperr.Internal(err)
	}
	// Outstanding tokens carry the old role; force re-login.
	s.revokeAccess(ctx, userID)
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.change_role", TargetType: "user", TargetID: userID,
		Metadata: map[string]any{"from": u.Role, "to": role}})
	u.Role, u.AdminRoles = role, adminRoles
	v := s.View(u)
	return &v, nil
}

func (s *Service) CountByRole(ctx context.Context) (map[string]int64, error) {
	return s.repo.CountByRole(ctx)
}
