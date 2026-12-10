// Package middleware contains the global and per-route Gin middleware chain.
package middleware

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/cache"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
	"github.com/zhafran/trevora-backend/internal/platform/reqctx"
	"github.com/zhafran/trevora-backend/internal/platform/response"
)

const RequestIDHeader = "X-Request-ID"

const (
	BFFSecretHeader   = "X-Trevora-BFF-Secret"
	BFFClientIPHeader = "X-Trevora-Client-IP"
	BFFClientUAHeader = "X-Trevora-Client-UA"
	clientIPKey       = "client_ip"
	clientUAKey       = "client_ua"
)

// BFFClient trusts the browser IP and user agent forwarded by the admin dashboard BFF, but only
// when the request carries the shared secret; otherwise the headers are ignored. Without it every
// admin request would appear to come from the BFF host, defeating per-IP limits and audit IPs.
func BFFClient(secret string) gin.HandlerFunc {
	return func(c *gin.Context) {
		got := c.GetHeader(BFFSecretHeader)
		if secret != "" && got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(secret)) == 1 {
			if ip := net.ParseIP(strings.TrimSpace(c.GetHeader(BFFClientIPHeader))); ip != nil {
				c.Set(clientIPKey, ip.String())
			}
			if ua := c.GetHeader(BFFClientUAHeader); ua != "" {
				c.Set(clientUAKey, ua)
			}
		}
		c.Next()
	}
}

// ClientIP is the real client IP: the BFF-forwarded one when trusted, otherwise Gin's ClientIP.
func ClientIP(c *gin.Context) string {
	if ip := c.GetString(clientIPKey); ip != "" {
		return ip
	}
	return c.ClientIP()
}

func clientUA(c *gin.Context) string {
	if ua := c.GetString(clientUAKey); ua != "" {
		return ua
	}
	return c.Request.UserAgent()
}

// RequestContext assigns a request id and a request-scoped logger.
func RequestContext(base *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(RequestIDHeader)
		if _, err := uuid.Parse(id); err != nil {
			id = uuid.NewString()
		}
		c.Set("request_id", id)
		c.Header(RequestIDHeader, id)
		l := base.With("request_id", id)
		ctx := logger.WithContext(c.Request.Context(), l)
		ua := clientUA(c)
		if len(ua) > 255 {
			ua = ua[:255]
		}
		ctx = reqctx.With(ctx, reqctx.Meta{RequestID: id, IP: ClientIP(c), UserAgent: ua})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

func RequestID(c *gin.Context) string { return c.GetString("request_id") }

func AccessLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		attrs := []any{
			"method", c.Request.Method,
			"path", c.FullPath(),
			"status", c.Writer.Status(),
			"duration_ms", time.Since(start).Milliseconds(),
			"ip", ClientIP(c),
		}
		if p, ok := authn.FromContext(c.Request.Context()); ok {
			attrs = append(attrs, "user_id", p.UserID)
		}
		l := logger.From(c.Request.Context())
		switch {
		case c.Writer.Status() >= 500:
			l.Error("http request", attrs...)
		case c.FullPath() == "/healthz" || c.FullPath() == "/readyz":
		default:
			l.Info("http request", attrs...)
		}
	}
}

func Recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if r := recover(); r != nil {
				if err, ok := r.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(r)
				}
				logger.From(c.Request.Context()).Error("panic recovered", "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
				response.Error(c, apperr.Internal(fmt.Errorf("panic: %v", r)))
			}
		}()
		c.Next()
	}
}

func SecurityHeaders(hsts bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("Cache-Control", "no-store")
		if hsts {
			h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		}
		c.Next()
	}
}

// CORS only matters for the browser-based admin dashboard; mobile clients ignore it.
func CORS(allowed []string) gin.HandlerFunc {
	set := map[string]bool{}
	for _, o := range allowed {
		set[o] = true
	}
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" && set[origin] {
			h := c.Writer.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Vary", "Origin")
			h.Set("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Authorization,Content-Type,Idempotency-Key,X-Request-ID")
			h.Set("Access-Control-Expose-Headers", "X-Request-ID,Retry-After")
			h.Set("Access-Control-Max-Age", "600")
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

func BodyLimit(n int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, n)
		c.Next()
	}
}

type Auth struct {
	issuer *authn.Issuer
	rdb    *redis.Client
}

func NewAuth(issuer *authn.Issuer, rdb *redis.Client) *Auth { return &Auth{issuer: issuer, rdb: rdb} }

func bearer(c *gin.Context) string {
	h := c.GetHeader("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// Authenticate verifies the access token. Tokens of users disabled after issuance are rejected.
func (a *Auth) Authenticate(c *gin.Context) {
	a.authenticate(c, bearer(c))
}

// AuthenticateQuery accepts the token from ?token= for WebSocket handshakes, where mobile and
// browser clients cannot always set headers.
func (a *Auth) AuthenticateQuery(c *gin.Context) {
	tok := bearer(c)
	if tok == "" {
		tok = c.Query("token")
	}
	a.authenticate(c, tok)
}

func (a *Auth) authenticate(c *gin.Context, tok string) {
	if tok == "" {
		response.Error(c, apperr.ErrUnauthenticated)
		return
	}
	claims, err := a.issuer.Parse(tok, authn.TypeAccess)
	if err != nil {
		response.Error(c, apperr.Unauthorized("INVALID_TOKEN", "Token tidak valid atau sudah kedaluwarsa."))
		return
	}
	if ts, err := a.rdb.Get(c.Request.Context(), authn.RevokedBeforeKey(claims.Subject)).Int64(); err == nil && claims.IssuedAt != nil && claims.IssuedAt.Unix() <= ts {
		response.Error(c, apperr.Unauthorized("TOKEN_REVOKED", "Sesi sudah tidak berlaku, silakan login ulang."))
		return
	}
	p := authn.Principal{UserID: claims.Subject, Role: claims.Role, AdminRoles: claims.AdminRoles}
	c.Request = c.Request.WithContext(authn.WithPrincipal(c.Request.Context(), p))
	c.Next()
}

func RequireRole(roles ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		p, ok := authn.FromContext(c.Request.Context())
		if !ok {
			response.Error(c, apperr.ErrUnauthenticated)
			return
		}
		if !p.Is(roles...) {
			response.Error(c, apperr.ErrForbidden)
			return
		}
		c.Next()
	}
}

// AdminPerm requires admins to hold at least one of perms through their sub-roles; other roles pass
// through, so it can sit on routes shared with travellers/guides (RequireRole still gates those).
func AdminPerm(perms ...authn.Permission) gin.HandlerFunc {
	return func(c *gin.Context) {
		p, ok := authn.FromContext(c.Request.Context())
		if !ok {
			response.Error(c, apperr.ErrUnauthenticated)
			return
		}
		if p.Role == authn.RoleAdmin && !slices.ContainsFunc(perms, p.Can) {
			response.Error(c, apperr.ErrForbidden)
			return
		}
		c.Next()
	}
}

// Principal returns the authenticated user. Only call it behind Authenticate.
func Principal(c *gin.Context) authn.Principal {
	p, _ := authn.FromContext(c.Request.Context())
	return p
}

// RateLimit limits by user id when authenticated, otherwise by client IP. Redis failures fail open
// so a Redis outage degrades protection instead of taking the API down.
func RateLimit(rdb *redis.Client, name string, limit int, window time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		subject := "ip:" + ClientIP(c)
		if p, ok := authn.FromContext(c.Request.Context()); ok {
			subject = "u:" + p.UserID
		}
		ok, reset, err := cache.Allow(c.Request.Context(), rdb, name+":"+subject, limit, window)
		if err != nil {
			logger.From(c.Request.Context()).Warn("rate limiter unavailable", "err", err)
		}
		if !ok {
			c.Header("Retry-After", strconv.Itoa(int(reset.Seconds())+1))
			response.Error(c, apperr.TooMany("RATE_LIMITED", "Terlalu banyak permintaan, coba lagi nanti."))
			return
		}
		c.Next()
	}
}
