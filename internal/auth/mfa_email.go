package auth

// The admin's backup second factor: a code mailed to a second address, for when the authenticator is
// not at hand. It never replaces enrolling TOTP, and it never goes to the account address, which
// already receives password resets.

import (
	"context"
	"strings"
	"time"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/cache"
	"github.com/zhafran/trevora-backend/internal/user"
)

const mfaMethodEmail = "email"

var (
	ErrMFAEmailUnavailable = apperr.Unprocessable("MFA_EMAIL_UNAVAILABLE", "Email cadangan belum diatur.")
	ErrMFAEmailSame        = apperr.Unprocessable("MFA_EMAIL_SAME", "Email cadangan harus berbeda dari email akun.")
)

func hasBackupEmail(u *user.User) bool {
	return u.TOTPEnabledAt != nil && u.MFAEmail != nil && u.MFAEmailVerifiedAt != nil && !strings.EqualFold(*u.MFAEmail, u.Email)
}

func maskEmail(email string) string {
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" {
		return "***"
	}
	return local[:1] + "***@" + domain
}

func (s *Service) SendMFAEmail(ctx context.Context, req MFASetupRequest) (*MFAEmailSent, error) {
	u, err := s.mfaUser(ctx, req.MFAToken)
	if err != nil {
		return nil, err
	}
	if !hasBackupEmail(u) {
		return nil, ErrMFAEmailUnavailable
	}
	if err := s.sendOTP(ctx, u, PurposeMFALogin, *u.MFAEmail); err != nil {
		return nil, err
	}
	s.audit.Record(ctx, audit.Entry{ActorID: u.ID, Action: "auth.mfa_email_sent", TargetType: "user", TargetID: u.ID})
	return &MFAEmailSent{SentTo: maskEmail(*u.MFAEmail)}, nil
}

func (s *Service) BackupEmail(ctx context.Context, userID string) (*BackupEmailStatus, error) {
	u, err := s.users.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := &BackupEmailStatus{Verified: u.MFAEmailVerifiedAt != nil}
	if u.MFAEmail != nil {
		out.Email = *u.MFAEmail
	}
	return out, nil
}

// SetBackupEmail stores a new, unverified address once its code is on the way. The current password
// is required so a stolen session alone cannot add a way to sign in.
func (s *Service) SetBackupEmail(ctx context.Context, userID string, req SetBackupEmailRequest) error {
	u, err := s.users.Get(ctx, userID)
	if err != nil {
		return err
	}
	if ok, _, _ := cache.Allow(ctx, s.rdb, "mfa-email-setup:"+u.ID, 10, time.Hour); !ok {
		return apperr.TooMany("TOO_MANY_ATTEMPTS", "Terlalu banyak percobaan. Coba lagi nanti.")
	}
	if !user.CheckPassword(u.PasswordHash, req.CurrentPassword) {
		return user.ErrInvalidPassword
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if strings.EqualFold(email, u.Email) {
		return ErrMFAEmailSame
	}
	// Send first: if the cooldown refuses, the stored address and its open code stay as they were.
	if err := s.sendOTP(ctx, u, PurposeMFAEmailSetup, email); err != nil {
		return err
	}
	// A login code mailed to the old address must not outlive the change.
	if err := s.repo.InvalidateOTPs(ctx, u.ID, PurposeMFALogin); err != nil {
		return apperr.Internal(err)
	}
	if err := s.users.SetMFAEmail(ctx, u.ID, email); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Entry{ActorID: u.ID, Action: "auth.mfa_email_changed", TargetType: "user", TargetID: u.ID})
	return nil
}

func (s *Service) VerifyBackupEmail(ctx context.Context, userID, code string) error {
	if err := s.checkOTP(ctx, userID, PurposeMFAEmailSetup, code); err != nil {
		return err
	}
	if err := s.users.MarkMFAEmailVerified(ctx, userID); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Entry{ActorID: userID, Action: "auth.mfa_email_verified", TargetType: "user", TargetID: userID})
	return nil
}
