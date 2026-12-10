package auth

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/cache"
	"github.com/zhafran/trevora-backend/internal/platform/crypto"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
	"github.com/zhafran/trevora-backend/internal/platform/mailer"
	"github.com/zhafran/trevora-backend/internal/platform/reqctx"
	"github.com/zhafran/trevora-backend/internal/user"
)

const (
	otpTTL         = 10 * time.Minute
	otpMaxAttempts = 5
	mfaTokenTTL    = 5 * time.Minute
	totpIssuer     = "Trevora Admin"
)

var (
	ErrInvalidCredentials = apperr.Unauthorized("INVALID_CREDENTIALS", "Email/nomor telepon atau password salah.")
	ErrAccountInactive    = apperr.Forbidden("ACCOUNT_INACTIVE", "Akun tidak aktif. Hubungi admin.")
	ErrInvalidRefresh     = apperr.Unauthorized("INVALID_REFRESH_TOKEN", "Refresh token tidak valid.")
	ErrInvalidOTP         = apperr.BadRequest("INVALID_OTP", "Kode verifikasi salah atau sudah kedaluwarsa.")
	ErrInvalidMFAToken    = apperr.Unauthorized("INVALID_MFA_TOKEN", "Sesi MFA tidak valid, silakan login ulang.")
	ErrInvalidTOTP        = apperr.Unauthorized("INVALID_TOTP", "Kode authenticator salah.")
)

type Service struct {
	repo       *Repository
	db         *gorm.DB
	users      *user.Service
	issuer     *authn.Issuer
	refreshTTL time.Duration
	mail       mailer.Mailer
	rdb        *redis.Client
	audit      *audit.Logger
	otpKey     []byte
}

func NewService(repo *Repository, db *gorm.DB, users *user.Service, issuer *authn.Issuer, refreshTTL time.Duration,
	mail mailer.Mailer, rdb *redis.Client, audit *audit.Logger, otpKey []byte) *Service {
	s := &Service{repo: repo, db: db, users: users, issuer: issuer, refreshTTL: refreshTTL, mail: mail, rdb: rdb, audit: audit, otpKey: otpKey}
	user.RevokeSessions = func(ctx context.Context, userID string) error { return repo.RevokeAllForUser(ctx, userID) }
	return s
}

func (s *Service) Register(ctx context.Context, req RegisterRequest) (*AuthResponse, error) {
	u, err := s.users.Create(ctx, user.CreateParams{
		Role: req.Role, Name: req.Name, Email: req.Email, PhoneNumber: req.PhoneNumber, Password: req.Password,
		CountryOfOriginID: req.CountryOfOriginID, DateOfBirth: req.DateOfBirth, PreferredLanguage: req.PreferredLanguage,
	})
	if err != nil {
		return nil, err
	}
	if err := s.sendOTP(ctx, u, PurposeVerifyEmail, u.Email); err != nil {
		// Registration succeeded; the client can request another code.
		logger.From(ctx).Warn("sending verification email failed", "user_id", u.ID, "err", err)
	}
	tokens, err := s.issueTokens(ctx, u, "")
	if err != nil {
		return nil, err
	}
	v := s.users.View(u)
	return &AuthResponse{User: &v, Tokens: tokens}, nil
}

func (s *Service) Login(ctx context.Context, req LoginRequest) (*AuthResponse, error) {
	ident := strings.ToLower(strings.TrimSpace(req.Identifier))
	if ok, _, _ := cache.Allow(ctx, s.rdb, "login:"+ident, 10, 15*time.Minute); !ok {
		return nil, apperr.TooMany("TOO_MANY_LOGIN_ATTEMPTS", "Terlalu banyak percobaan login. Coba lagi dalam 15 menit.")
	}
	u, err := s.users.FindForLogin(ctx, ident)
	if err != nil {
		return nil, err
	}
	if u == nil || u.AnonymizedAt != nil {
		user.CheckPassword("", req.Password)
		return nil, ErrInvalidCredentials
	}
	if !user.CheckPassword(u.PasswordHash, req.Password) {
		s.audit.Record(ctx, audit.Entry{ActorID: u.ID, Action: "auth.login_failed", TargetType: "user", TargetID: u.ID})
		return nil, ErrInvalidCredentials
	}
	if u.Status != user.StatusActive {
		return nil, ErrAccountInactive
	}
	if u.Role == authn.RoleAdmin {
		tok, _, err := s.issuer.Issue(u.ID, u.Role, authn.TypeMFA, mfaTokenTTL)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		return &AuthResponse{MFARequired: true, MFASetupRequired: u.TOTPEnabledAt == nil, MFAEmailAvailable: hasBackupEmail(u), MFAToken: tok}, nil
	}
	return s.completeLogin(ctx, u)
}

func (s *Service) completeLogin(ctx context.Context, u *user.User) (*AuthResponse, error) {
	tokens, err := s.issueTokens(ctx, u, "")
	if err != nil {
		return nil, err
	}
	s.users.TouchLogin(ctx, u.ID)
	s.audit.Record(ctx, audit.Entry{ActorID: u.ID, Action: "auth.login", TargetType: "user", TargetID: u.ID})
	v := s.users.View(u)
	return &AuthResponse{User: &v, Tokens: tokens}, nil
}

func (s *Service) mfaUser(ctx context.Context, mfaToken string) (*user.User, error) {
	claims, err := s.issuer.Parse(mfaToken, authn.TypeMFA)
	if err != nil {
		return nil, ErrInvalidMFAToken
	}
	u, err := s.users.Get(ctx, claims.Subject)
	if err != nil || u.Status != user.StatusActive || u.Role != authn.RoleAdmin {
		return nil, ErrInvalidMFAToken
	}
	return u, nil
}

// SetupMFA creates (or recreates, while not yet confirmed) the admin's TOTP secret.
func (s *Service) SetupMFA(ctx context.Context, req MFASetupRequest) (*MFASetupResponse, error) {
	u, err := s.mfaUser(ctx, req.MFAToken)
	if err != nil {
		return nil, err
	}
	if u.TOTPEnabledAt != nil {
		return nil, apperr.Conflict("MFA_ALREADY_ENABLED", "Authenticator sudah aktif.")
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: totpIssuer, AccountName: u.Email})
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if err := s.users.SetTOTPSecret(ctx, u.ID, key.Secret(), false); err != nil {
		return nil, err
	}
	return &MFASetupResponse{Secret: key.Secret(), OTPAuthURL: key.URL()}, nil
}

func (s *Service) VerifyMFA(ctx context.Context, req MFAVerifyRequest) (*AuthResponse, error) {
	u, err := s.mfaUser(ctx, req.MFAToken)
	if err != nil {
		return nil, err
	}
	if ok, _, _ := cache.Allow(ctx, s.rdb, "mfa:"+u.ID, 5, 5*time.Minute); !ok {
		return nil, apperr.TooMany("TOO_MANY_MFA_ATTEMPTS", "Terlalu banyak percobaan. Coba lagi nanti.")
	}
	if req.Method == mfaMethodEmail {
		if !hasBackupEmail(u) {
			return nil, ErrMFAEmailUnavailable
		}
		if err := s.checkOTP(ctx, u.ID, PurposeMFALogin, req.Code); err != nil {
			s.audit.Record(ctx, audit.Entry{ActorID: u.ID, Action: "auth.mfa_failed", TargetType: "user", TargetID: u.ID})
			return nil, err
		}
		s.audit.Record(ctx, audit.Entry{ActorID: u.ID, Action: "auth.mfa_email_used", TargetType: "user", TargetID: u.ID})
		return s.completeLogin(ctx, u)
	}
	secret, err := s.users.TOTPSecret(u)
	if err != nil || secret == "" {
		return nil, apperr.Unprocessable("MFA_NOT_SETUP", "Authenticator belum diatur.")
	}
	if !totp.Validate(req.Code, secret) {
		s.audit.Record(ctx, audit.Entry{ActorID: u.ID, Action: "auth.mfa_failed", TargetType: "user", TargetID: u.ID})
		return nil, ErrInvalidTOTP
	}
	// Reject replay of a code inside its validity window.
	if ok, _ := s.rdb.SetNX(ctx, fmt.Sprintf("totp:used:%s:%s", u.ID, req.Code), 1, 90*time.Second).Result(); !ok {
		return nil, ErrInvalidTOTP
	}
	if u.TOTPEnabledAt == nil {
		if err := s.users.EnableTOTP(ctx, u.ID); err != nil {
			return nil, err
		}
		s.audit.Record(ctx, audit.Entry{ActorID: u.ID, Action: "auth.mfa_enabled", TargetType: "user", TargetID: u.ID})
	}
	return s.completeLogin(ctx, u)
}

func (s *Service) issueTokens(ctx context.Context, u *user.User, familyID string) (*Tokens, error) {
	access, accessExp, err := s.issuer.IssueAccess(u.ID, u.Role, u.AdminRoles)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if familyID == "" {
		familyID = uuid.NewString()
	}
	raw := crypto.RandomToken(32)
	meta := reqctx.From(ctx)
	rt := &RefreshToken{
		ID: uuid.NewString(), UserID: u.ID, FamilyID: familyID, TokenHash: crypto.SHA256Hex(raw),
		ExpiresAt: time.Now().UTC().Add(s.refreshTTL), UserAgent: nonEmpty(meta.UserAgent), IP: nonEmpty(meta.IP),
	}
	if err := s.repo.CreateRefreshToken(ctx, rt); err != nil {
		return nil, apperr.Internal(err)
	}
	return &Tokens{AccessToken: access, AccessTokenExpiresAt: accessExp, RefreshToken: raw, RefreshTokenExpiresAt: rt.ExpiresAt, TokenType: "Bearer"}, nil
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Refresh rotates the refresh token. Presenting an already-rotated token means it leaked: every
// session of the user is revoked.
func (s *Service) Refresh(ctx context.Context, raw string) (*AuthResponse, error) {
	var out *AuthResponse
	var reuseUserID string
	err := database.InTx(ctx, s.db, func(ctx context.Context) error {
		rt, err := s.repo.LockRefreshToken(ctx, crypto.SHA256Hex(raw))
		if database.IsNotFound(err) {
			return ErrInvalidRefresh
		}
		if err != nil {
			return err
		}
		if rt.RevokedAt != nil {
			reuseUserID = rt.UserID
			return s.repo.RevokeAllForUser(ctx, rt.UserID)
		}
		if time.Now().After(rt.ExpiresAt) {
			return ErrInvalidRefresh
		}
		u, err := s.users.Get(ctx, rt.UserID)
		if err != nil {
			return ErrInvalidRefresh
		}
		if u.Status != user.StatusActive {
			return ErrAccountInactive
		}
		if err := s.repo.RevokeToken(ctx, rt.ID); err != nil {
			return err
		}
		tokens, err := s.issueTokens(ctx, u, rt.FamilyID)
		if err != nil {
			return err
		}
		v := s.users.View(u)
		out = &AuthResponse{User: &v, Tokens: tokens}
		return nil
	})
	if reuseUserID != "" && err == nil {
		s.audit.Record(ctx, audit.Entry{ActorID: reuseUserID, Action: "auth.refresh_token_reuse_detected", TargetType: "user", TargetID: reuseUserID})
		return nil, ErrInvalidRefresh
	}
	if err != nil {
		if e, ok := apperr.As(err); ok {
			return nil, e
		}
		return nil, apperr.Internal(err)
	}
	return out, nil
}

// Logout revokes the session family the refresh token belongs to (this device only).
func (s *Service) Logout(ctx context.Context, userID, raw string) error {
	return database.InTx(ctx, s.db, func(ctx context.Context) error {
		rt, err := s.repo.LockRefreshToken(ctx, crypto.SHA256Hex(raw))
		if database.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return apperr.Internal(err)
		}
		if rt.UserID != userID {
			return nil
		}
		return s.repo.RevokeFamily(ctx, rt.FamilyID)
	})
}

func (s *Service) LogoutAll(ctx context.Context, userID string) error {
	if err := s.repo.RevokeAllForUser(ctx, userID); err != nil {
		return apperr.Internal(err)
	}
	return nil
}

// ---- email OTP ----

func (s *Service) sendOTP(ctx context.Context, u *user.User, purpose, to string) error {
	if ok, reset, _ := cache.Allow(ctx, s.rdb, "otp-cooldown:"+purpose+":"+u.ID, 1, time.Minute); !ok {
		return apperr.TooMany("OTP_COOLDOWN", fmt.Sprintf("Tunggu %d detik sebelum meminta kode baru.", int(reset.Seconds())+1))
	}
	if ok, _, _ := cache.Allow(ctx, s.rdb, "otp-hourly:"+purpose+":"+u.ID, 5, time.Hour); !ok {
		return apperr.TooMany("OTP_LIMIT", "Terlalu banyak permintaan kode. Coba lagi dalam 1 jam.")
	}
	code := crypto.RandomDigits(6)
	err := database.InTx(ctx, s.db, func(ctx context.Context) error {
		if err := s.repo.InvalidateOTPs(ctx, u.ID, purpose); err != nil {
			return err
		}
		return s.repo.CreateOTP(ctx, &EmailOTP{
			ID: uuid.NewString(), UserID: u.ID, Purpose: purpose,
			CodeHash: crypto.HMACHex(s.otpKey, u.ID+":"+purpose+":"+code), ExpiresAt: time.Now().UTC().Add(otpTTL),
		})
	})
	if err != nil {
		return apperr.Internal(err)
	}
	msg := otpEmail(u, purpose, code)
	msg.To = to
	return s.mail.Send(ctx, msg)
}

// otpEmailHTML uses tables and inline styles because mail clients drop stylesheets.
// Verbs: heading, name, intro, code, minutes. The colours are the app's.
const otpEmailHTML = `<!DOCTYPE html>
<html lang="id"><body style="margin:0;padding:0;background:#FBF7EE;font-family:Arial,Helvetica,sans-serif;color:#1F2A2E">
<table role="presentation" width="100%%" cellpadding="0" cellspacing="0" style="background:#FBF7EE;padding:24px 12px"><tr><td align="center">
<table role="presentation" width="100%%" cellpadding="0" cellspacing="0" style="max-width:480px;background:#FFFFFF;border-radius:16px;overflow:hidden">
<tr><td style="background:#0B6F6A;padding:20px 28px;font-size:24px;font-weight:900;letter-spacing:-1px;color:#FFFFFF">TREVORA</td></tr>
<tr><td style="padding:28px">
<h1 style="margin:0 0 16px;font-size:20px">%s</h1>
<p style="margin:0 0 8px">Halo %s,</p>
<p style="margin:0 0 20px">%s</p>
<p style="margin:0 0 20px;padding:16px;background:#FBF7EE;border:2px dashed #FF6B57;border-radius:12px;text-align:center;font-size:32px;font-weight:bold;letter-spacing:8px">%s</p>
<p style="margin:0;font-size:13px;color:#5B6669">Kode berlaku %d menit. Jangan bagikan kode ini kepada siapa pun. Abaikan email ini jika Anda tidak memintanya.</p>
</td></tr></table>
</td></tr></table>
</body></html>`

func otpEmail(u *user.User, purpose, code string) mailer.Message {
	subject, heading := "Kode verifikasi email Trevora", "Verifikasi email"
	intro := "Gunakan kode berikut untuk memverifikasi email Anda:"
	switch purpose {
	case PurposeResetPassword:
		subject, heading = "Kode reset password Trevora", "Atur ulang kata sandi"
		intro = "Gunakan kode berikut untuk mengatur ulang kata sandi Anda:"
	case PurposeMFALogin:
		subject, heading = "Kode masuk dasbor admin Trevora", "Masuk dasbor admin"
		intro = "Gunakan kode berikut untuk masuk ke dasbor admin. Jika bukan Anda yang mencoba masuk, segera ganti kata sandi."
	case PurposeMFAEmailSetup:
		subject, heading = "Kode email cadangan Trevora", "Konfirmasi email cadangan"
		intro = "Gunakan kode berikut untuk menjadikan alamat ini email cadangan akun admin Trevora:"
	}
	minutes := int(otpTTL.Minutes())
	text := fmt.Sprintf("Halo %s,\n\n%s\n\n%s\n\nKode berlaku %d menit. Jangan bagikan kode ini kepada siapa pun. Abaikan email ini jika Anda tidak memintanya.", u.Name, intro, code, minutes)
	html := fmt.Sprintf(otpEmailHTML, heading, htmlEscape(u.Name), intro, code, minutes)
	return mailer.Message{To: u.Email, Subject: subject, Text: text, HTML: html}
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;").Replace(s)
}

// checkOTP validates and consumes the newest open code. A wrong guess increments the attempt
// counter (committed even though the check fails) and burns the code after otpMaxAttempts.
func (s *Service) checkOTP(ctx context.Context, userID, purpose, code string) error {
	mismatch := false
	err := database.InTx(ctx, s.db, func(ctx context.Context) error {
		o, err := s.repo.LatestOpenOTP(ctx, userID, purpose)
		if database.IsNotFound(err) {
			return ErrInvalidOTP
		}
		if err != nil {
			return apperr.Internal(err)
		}
		if o.Attempts >= otpMaxAttempts {
			return ErrInvalidOTP
		}
		if !crypto.ConstantTimeEqual(o.CodeHash, crypto.HMACHex(s.otpKey, userID+":"+purpose+":"+code)) {
			mismatch = true
			fields := map[string]any{"attempts": o.Attempts + 1}
			if o.Attempts+1 >= otpMaxAttempts {
				fields["consumed_at"] = time.Now().UTC()
			}
			return s.repo.UpdateOTP(ctx, o.ID, fields)
		}
		return s.repo.UpdateOTP(ctx, o.ID, map[string]any{"consumed_at": time.Now().UTC()})
	})
	if err != nil {
		if e, ok := apperr.As(err); ok {
			return e
		}
		return apperr.Internal(err)
	}
	if mismatch {
		return ErrInvalidOTP
	}
	return nil
}

func (s *Service) SendEmailVerification(ctx context.Context, userID string) error {
	u, err := s.users.Get(ctx, userID)
	if err != nil {
		return err
	}
	if u.EmailVerified() {
		return apperr.Conflict("EMAIL_ALREADY_VERIFIED", "Email sudah terverifikasi.")
	}
	return s.sendOTP(ctx, u, PurposeVerifyEmail, u.Email)
}

func (s *Service) VerifyEmail(ctx context.Context, userID, code string) error {
	u, err := s.users.Get(ctx, userID)
	if err != nil {
		return err
	}
	if u.EmailVerified() {
		return nil
	}
	if err := s.checkOTP(ctx, userID, PurposeVerifyEmail, code); err != nil {
		return err
	}
	return s.users.MarkEmailVerified(ctx, userID)
}

// ForgotPassword never reveals whether the email exists.
func (s *Service) ForgotPassword(ctx context.Context, email string) error {
	u, err := s.users.FindForLogin(ctx, strings.ToLower(email))
	if err != nil || u == nil || u.Status != user.StatusActive || u.AnonymizedAt != nil {
		return err
	}
	if err := s.sendOTP(ctx, u, PurposeResetPassword, u.Email); err != nil {
		if e, ok := apperr.As(err); ok && e.Status == 429 {
			return nil
		}
		logger.From(ctx).Error("send reset email failed", "user_id", u.ID, "err", err)
	}
	return nil
}

func (s *Service) ResetPassword(ctx context.Context, req ResetPasswordRequest) error {
	u, err := s.users.FindForLogin(ctx, strings.ToLower(req.Email))
	if err != nil {
		return err
	}
	if u == nil {
		return ErrInvalidOTP
	}
	if ok, _, _ := cache.Allow(ctx, s.rdb, "reset:"+u.ID, 10, time.Hour); !ok {
		return apperr.TooMany("TOO_MANY_ATTEMPTS", "Terlalu banyak percobaan. Coba lagi nanti.")
	}
	if err := s.checkOTP(ctx, u.ID, PurposeResetPassword, req.Code); err != nil {
		return err
	}
	if err := s.users.SetPassword(ctx, u.ID, req.NewPassword); err != nil {
		return err
	}
	// Email ownership is proven by the code.
	if !u.EmailVerified() {
		_ = s.users.MarkEmailVerified(ctx, u.ID)
	}
	_ = s.repo.RevokeAllForUser(ctx, u.ID)
	s.audit.Record(ctx, audit.Entry{ActorID: u.ID, Action: "auth.password_reset", TargetType: "user", TargetID: u.ID})
	return nil
}

func (s *Service) ChangePassword(ctx context.Context, userID string, req ChangePasswordRequest) error {
	u, err := s.users.Get(ctx, userID)
	if err != nil {
		return err
	}
	if !user.CheckPassword(u.PasswordHash, req.CurrentPassword) {
		return user.ErrInvalidPassword
	}
	if err := s.users.SetPassword(ctx, userID, req.NewPassword); err != nil {
		return err
	}
	_ = s.repo.RevokeAllForUser(ctx, userID)
	s.audit.Record(ctx, audit.Entry{ActorID: userID, Action: "auth.password_changed", TargetType: "user", TargetID: userID})
	return nil
}

// Cleanup removes expired refresh tokens and old OTP rows (scheduled job).
func (s *Service) Cleanup(ctx context.Context) error {
	if _, err := s.repo.DeleteExpiredTokens(ctx, time.Now().UTC().Add(-24*time.Hour)); err != nil {
		return err
	}
	return s.repo.DeleteOldOTPs(ctx, time.Now().UTC().Add(-7*24*time.Hour))
}
