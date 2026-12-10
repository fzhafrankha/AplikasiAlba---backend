// Package config loads and validates all runtime configuration from environment variables.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env                string // development | staging | production | test
	Port               string
	PublicBaseURL      string
	DatabaseURL        string
	RedisURL           string
	CORSAllowedOrigins []string
	MigrateOnStart     bool
	RunJobs            bool
	TrustedProxies     []string
	// ClientIPHeader names a header set by the edge proxy with the real client IP (e.g. X-Real-IP).
	ClientIPHeader string
	// BFFSharedSecret authenticates the admin dashboard BFF, which forwards the browser's IP and
	// user agent in X-Trevora-Client-IP / X-Trevora-Client-UA. Empty = those headers are ignored.
	BFFSharedSecret string

	JWTAccessSecret []byte
	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	// 32-byte AES-256 key for passport numbers, bank accounts, TOTP secrets.
	EncryptionKey []byte

	SMTPHost     string
	SMTPPort     string
	SMTPUsername string
	SMTPPassword string
	EmailFrom    string

	// Any OpenAI-compatible /chat/completions endpoint.
	AIBaseURL         string
	AIAPIKey          string
	AIModel           string
	AIVisionModel     string
	AIMaxOutputTokens int
	AITimeout         time.Duration

	GoogleMapsAPIKey string

	FirebaseServiceAccountJSON []byte

	R2AccountID       string
	R2AccessKeyID     string
	R2SecretAccessKey string
	R2Bucket          string
	R2Endpoint        string
	R2PublicBaseURL   string

	SentryDSN string
}

func (c *Config) IsProduction() bool { return c.Env == "production" }
func (c *Config) IsDeployed() bool   { return c.Env == "production" || c.Env == "staging" }

// Load reads env vars. In staging/production every integration secret is mandatory so a
// misconfigured deploy fails at boot instead of at the first real request.
func Load() (*Config, error) {
	c := &Config{
		Env:                getenv("APP_ENV", "development"),
		Port:               getenv("PORT", "8080"),
		PublicBaseURL:      strings.TrimRight(getenv("PUBLIC_BASE_URL", "http://localhost:8080"), "/"),
		DatabaseURL:        os.Getenv("DATABASE_URL"),
		RedisURL:           getenv("REDIS_URL", "redis://localhost:6379/0"),
		CORSAllowedOrigins: splitList(os.Getenv("CORS_ALLOWED_ORIGINS")),
		MigrateOnStart:     getbool("MIGRATE_ON_START", false),
		RunJobs:            getbool("RUN_JOBS", true),
		TrustedProxies:     splitList(os.Getenv("TRUSTED_PROXIES")),
		ClientIPHeader:     os.Getenv("CLIENT_IP_HEADER"),
		BFFSharedSecret:    os.Getenv("BFF_SHARED_SECRET"),

		AccessTokenTTL:  getduration("ACCESS_TOKEN_TTL", 15*time.Minute),
		RefreshTokenTTL: getduration("REFRESH_TOKEN_TTL", 30*24*time.Hour),

		SMTPHost:     getenv("SMTP_HOST", "smtp.gmail.com"),
		SMTPPort:     getenv("SMTP_PORT", "587"),
		SMTPUsername: os.Getenv("SMTP_USERNAME"),
		SMTPPassword: os.Getenv("SMTP_PASSWORD"),
		EmailFrom:    getenv("EMAIL_FROM", "Trevora <no-reply@example.com>"),

		AIBaseURL:         strings.TrimRight(getenv("AI_BASE_URL", "https://api.openai.com/v1"), "/"),
		AIAPIKey:          os.Getenv("AI_API_KEY"),
		AIModel:           os.Getenv("AI_MODEL"),
		AIVisionModel:     os.Getenv("AI_VISION_MODEL"),
		AIMaxOutputTokens: getint("AI_MAX_OUTPUT_TOKENS", 8000),
		AITimeout:         getduration("AI_TIMEOUT", 120*time.Second),

		GoogleMapsAPIKey: os.Getenv("GOOGLE_MAPS_API_KEY"),

		R2AccountID:       os.Getenv("R2_ACCOUNT_ID"),
		R2AccessKeyID:     os.Getenv("R2_ACCESS_KEY_ID"),
		R2SecretAccessKey: os.Getenv("R2_SECRET_ACCESS_KEY"),
		R2Bucket:          os.Getenv("R2_BUCKET_NAME"),
		R2Endpoint:        os.Getenv("R2_ENDPOINT"),
		R2PublicBaseURL:   strings.TrimRight(os.Getenv("R2_PUBLIC_BASE_URL"), "/"),

		SentryDSN: os.Getenv("SENTRY_DSN"),
	}

	var errs []error
	switch c.Env {
	case "development", "staging", "production", "test":
	default:
		errs = append(errs, fmt.Errorf("APP_ENV must be development|staging|production|test, got %q", c.Env))
	}
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}

	c.JWTAccessSecret = []byte(os.Getenv("JWT_ACCESS_SECRET"))
	if len(c.JWTAccessSecret) < 32 {
		if c.IsDeployed() {
			errs = append(errs, errors.New("JWT_ACCESS_SECRET must be at least 32 bytes"))
		} else {
			c.JWTAccessSecret = []byte("dev-only-insecure-jwt-secret-change-me-please")
		}
	}

	if c.BFFSharedSecret != "" && len(c.BFFSharedSecret) < 32 {
		errs = append(errs, errors.New("BFF_SHARED_SECRET must be at least 32 bytes"))
	}

	if raw := os.Getenv("ENCRYPTION_KEY"); raw != "" {
		key, err := base64.StdEncoding.DecodeString(raw)
		if err != nil || len(key) != 32 {
			errs = append(errs, errors.New("ENCRYPTION_KEY must be base64 of exactly 32 bytes"))
		}
		c.EncryptionKey = key
	} else if c.IsDeployed() {
		errs = append(errs, errors.New("ENCRYPTION_KEY is required"))
	} else {
		c.EncryptionKey = []byte("dev-only-insecure-key-32-bytes!!")
	}

	if raw := os.Getenv("FIREBASE_SERVICE_ACCOUNT_JSON"); raw != "" {
		b, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			errs = append(errs, errors.New("FIREBASE_SERVICE_ACCOUNT_JSON must be base64-encoded"))
		}
		c.FirebaseServiceAccountJSON = b
	}

	if c.IsDeployed() {
		required := map[string]string{
			"SMTP_USERNAME":                 c.SMTPUsername,
			"SMTP_PASSWORD":                 c.SMTPPassword,
			"AI_MODEL":                      c.AIModel,
			"GOOGLE_MAPS_API_KEY":           c.GoogleMapsAPIKey,
			"R2_ACCESS_KEY_ID":              c.R2AccessKeyID,
			"R2_SECRET_ACCESS_KEY":          c.R2SecretAccessKey,
			"R2_BUCKET_NAME":                c.R2Bucket,
			"R2_ENDPOINT":                   c.R2Endpoint,
			"FIREBASE_SERVICE_ACCOUNT_JSON": os.Getenv("FIREBASE_SERVICE_ACCOUNT_JSON"),
			"EMAIL_FROM":                    os.Getenv("EMAIL_FROM"),
		}
		// Self-hosted OpenAI-compatible servers often need no key; the public OpenAI API does.
		if strings.Contains(c.AIBaseURL, "api.openai.com") && c.AIAPIKey == "" {
			errs = append(errs, errors.New("AI_API_KEY is required for api.openai.com"))
		}
		for k, v := range required {
			if v == "" {
				errs = append(errs, fmt.Errorf("%s is required in %s", k, c.Env))
			}
		}
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return c, nil
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func getbool(k string, def bool) bool {
	if v, err := strconv.ParseBool(os.Getenv(k)); err == nil {
		return v
	}
	return def
}

func getint(k string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return def
}

func getduration(k string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(k)); err == nil {
		return v
	}
	return def
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
