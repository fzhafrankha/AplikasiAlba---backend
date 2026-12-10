// Package authn issues and verifies JWT access tokens and exposes the authenticated principal.
package authn

import (
	"context"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	RoleTraveller = "traveller"
	RoleTourGuide = "tour_guide"
	RoleAdmin     = "admin"

	TypeAccess = "access"
	// TypeMFA is a short-lived token proving password success, only accepted by MFA endpoints.
	TypeMFA = "mfa"
)

type Claims struct {
	Role string `json:"role"`
	Type string `json:"typ"`
	// AdminRoles holds the admin sub-roles (access tokens of admins only). Changing them revokes
	// the user's tokens, so the claim never outlives a change.
	AdminRoles []string `json:"adm,omitempty"`
	jwt.RegisteredClaims
}

type Principal struct {
	UserID     string
	Role       string
	AdminRoles []string `json:",omitempty"`
}

func (p Principal) Is(roles ...string) bool {
	for _, r := range roles {
		if p.Role == r {
			return true
		}
	}
	return false
}

type Issuer struct {
	secret    []byte
	accessTTL time.Duration
}

func NewIssuer(secret []byte, accessTTL time.Duration) *Issuer {
	return &Issuer{secret: secret, accessTTL: accessTTL}
}

func (i *Issuer) AccessTTL() time.Duration { return i.accessTTL }

func (i *Issuer) Issue(userID, role, typ string, ttl time.Duration) (string, time.Time, error) {
	return i.issue(userID, role, nil, typ, ttl)
}

func (i *Issuer) issue(userID, role string, adminRoles []string, typ string, ttl time.Duration) (string, time.Time, error) {
	now := time.Now().UTC()
	exp := now.Add(ttl)
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, Claims{
		Role:       role,
		Type:       typ,
		AdminRoles: adminRoles,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			ID:        uuid.NewString(),
			Issuer:    "trevora",
		},
	})
	s, err := tok.SignedString(i.secret)
	return s, exp, err
}

func (i *Issuer) IssueAccess(userID, role string, adminRoles []string) (string, time.Time, error) {
	return i.issue(userID, role, adminRoles, TypeAccess, i.accessTTL)
}

var ErrInvalidToken = errors.New("invalid token")

func (i *Issuer) Parse(token, wantType string) (*Claims, error) {
	c := &Claims{}
	_, err := jwt.ParseWithClaims(token, c, func(t *jwt.Token) (any, error) {
		return i.secret, nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("trevora"), jwt.WithExpirationRequired())
	if err != nil || c.Type != wantType || c.Subject == "" {
		return nil, ErrInvalidToken
	}
	return c, nil
}

type ctxKey struct{}

func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

func FromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(Principal)
	return p, ok
}

// RevokedBeforeKey holds a unix timestamp; access tokens of the user issued at or before it are
// rejected. Set on deactivation, role change and account deletion.
func RevokedBeforeKey(userID string) string { return "user:revoked_before:" + userID }
