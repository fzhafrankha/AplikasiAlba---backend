// Package app wires every module into one HTTP server plus background jobs.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	sentrygin "github.com/getsentry/sentry-go/gin"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/admin"
	"github.com/zhafran/trevora-backend/internal/ai"
	"github.com/zhafran/trevora-backend/internal/auth"
	"github.com/zhafran/trevora-backend/internal/booking"
	"github.com/zhafran/trevora-backend/internal/chat"
	"github.com/zhafran/trevora-backend/internal/country"
	"github.com/zhafran/trevora-backend/internal/document"
	"github.com/zhafran/trevora-backend/internal/home"
	"github.com/zhafran/trevora-backend/internal/maps"
	"github.com/zhafran/trevora-backend/internal/notification"
	"github.com/zhafran/trevora-backend/internal/payment"
	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/config"
	"github.com/zhafran/trevora-backend/internal/platform/crypto"
	"github.com/zhafran/trevora-backend/internal/platform/jobs"
	"github.com/zhafran/trevora-backend/internal/platform/mailer"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
	"github.com/zhafran/trevora-backend/internal/platform/settings"
	"github.com/zhafran/trevora-backend/internal/platform/storage"
	"github.com/zhafran/trevora-backend/internal/tourguide"
	"github.com/zhafran/trevora-backend/internal/trip"
	"github.com/zhafran/trevora-backend/internal/upload"
	"github.com/zhafran/trevora-backend/internal/user"
	"github.com/zhafran/trevora-backend/internal/visa"
)

type App struct {
	Handler http.Handler
	Jobs    *jobs.Runner
	Hub     *chat.Hub
}

// Dependencies lets tests swap external providers.
type Dependencies struct {
	Mailer  mailer.Mailer
	Pusher  notification.Pusher
	AI      ai.Provider
	Storage storage.Storage
}

func (d *Dependencies) defaults(ctx context.Context, cfg *config.Config, log *slog.Logger) error {
	if d.Mailer == nil {
		if cfg.SMTPUsername != "" {
			m, err := mailer.NewSMTP(cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUsername, cfg.SMTPPassword, cfg.EmailFrom)
			if err != nil {
				return err
			}
			d.Mailer = m
		} else {
			d.Mailer = mailer.Log{L: log}
		}
	}
	if d.Pusher == nil {
		if len(cfg.FirebaseServiceAccountJSON) > 0 {
			fcm, err := notification.NewFCM(ctx, cfg.FirebaseServiceAccountJSON)
			if err != nil {
				return err
			}
			d.Pusher = fcm
		} else {
			d.Pusher = notification.LogPusher{L: log}
		}
	}
	if d.AI == nil {
		if cfg.AIModel != "" {
			d.AI = ai.NewOpenAI(cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel, cfg.AIVisionModel, cfg.AIMaxOutputTokens, cfg.AITimeout)
		} else {
			d.AI = ai.Unconfigured{}
		}
	}
	if d.Storage == nil {
		if cfg.R2Endpoint != "" {
			d.Storage = storage.NewS3(cfg.R2Endpoint, cfg.R2AccessKeyID, cfg.R2SecretAccessKey, cfg.R2Bucket, cfg.R2PublicBaseURL)
		} else {
			d.Storage = storage.Unconfigured{}
			log.Warn("R2_ENDPOINT not set: file uploads are disabled")
		}
	}
	return nil
}

func New(ctx context.Context, cfg *config.Config, log *slog.Logger, db *gorm.DB, rdb *redis.Client, deps Dependencies) (*App, error) {
	if err := deps.defaults(ctx, cfg, log); err != nil {
		return nil, err
	}
	cipher, err := crypto.NewCipher(cfg.EncryptionKey)
	if err != nil {
		return nil, err
	}
	issuer := authn.NewIssuer(cfg.JWTAccessSecret, cfg.AccessTokenTTL)
	auditLog := audit.New(db)
	st := settings.New(db)
	uploads := upload.NewService(deps.Storage)
	notify := notification.NewService(db, deps.Pusher)

	users := user.NewService(user.NewRepository(db), db, cipher, uploads, auditLog, rdb, cfg.AccessTokenTTL)
	// OTP codes are HMAC'd with a key derived from the encryption key.
	authSvc := auth.NewService(auth.NewRepository(db), db, users, issuer, cfg.RefreshTokenTTL, deps.Mailer, rdb, auditLog,
		[]byte(crypto.HMACHex(cfg.EncryptionKey, "trevora-otp-v1")))
	places := country.NewService(country.NewRepository(db), db, auditLog)
	visaSvc := visa.NewService(db, users, places, auditLog)
	tours := tourguide.NewService(tourguide.NewRepository(db), db, users, places, uploads, st, cipher, notify, auditLog)
	bookings := booking.NewService(booking.NewRepository(db), db, users, tours, st, notify, auditLog)
	trips := trip.NewService(db, places, notify)
	payments := payment.NewService(db, rdb, cipher, uploads, bookings, tours, users, notify, auditLog, st)
	documents := document.NewService(db, rdb, uploads, trips, visaSvc, users, notify, auditLog)
	aiSvc := ai.NewService(db, rdb, deps.AI, trips, places, tours, users)
	mapsSvc := maps.NewService(cfg.GoogleMapsAPIKey, rdb)
	hub := chat.NewHub(rdb, log)
	chatSvc := chat.NewService(db, rdb, hub, users, bookings, uploads, notify, auditLog)

	// Late-bound links between modules (interfaces, so packages never import each other in a cycle).
	users.SetGuideProfiles(tours)
	for _, p := range []user.AccountParticipant{tours, bookings, payments, trips, documents, notify, aiSvc, chatSvc} {
		users.AddAccountParticipant(p)
	}
	places.SetVisaLookup(visaSvc)
	places.SetActiveSchedules(tours)
	if cfg.GoogleMapsAPIKey != "" {
		places.SetTravelEstimator(mapsSvc)
	}
	visaSvc.SetUpdateListener(trips)
	tours.SetBookings(bookings)
	tours.SetReviews(bookings)
	bookings.SetPayments(payments)
	bookings.SetTrips(trips)
	trips.SetBookings(bookings)
	documents.SetAnalyzer(aiSvc)
	notify.SetRealtime(hub)
	user.DisconnectRealtime = hub.Disconnect

	if cfg.Env != "development" {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	r.HandleMethodNotAllowed = true
	if err := r.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		return nil, fmt.Errorf("trusted proxies: %w", err)
	}
	if cfg.ClientIPHeader != "" {
		r.TrustedPlatform = cfg.ClientIPHeader
	}
	r.Use(middleware.BFFClient(cfg.BFFSharedSecret), middleware.RequestContext(log), middleware.Recovery())
	if cfg.SentryDSN != "" {
		// Inside Recovery: Sentry reports the panic, re-panics, and Recovery renders the 500.
		r.Use(sentrygin.New(sentrygin.Options{Repanic: true}))
	}
	r.Use(middleware.AccessLog(), middleware.SecurityHeaders(cfg.IsDeployed()), middleware.CORS(cfg.CORSAllowedOrigins),
		middleware.BodyLimit(1<<20))
	r.NoRoute(func(c *gin.Context) { response.Error(c, notFoundRoute) })
	r.NoMethod(func(c *gin.Context) { response.Error(c, methodNotAllowed) })

	r.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	r.GET("/readyz", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		sqlDB, _ := db.DB()
		checks := gin.H{"database": "ok", "redis": "ok"}
		status := http.StatusOK
		if err := sqlDB.PingContext(ctx); err != nil {
			checks["database"], status = "unavailable", http.StatusServiceUnavailable
		}
		if err := rdb.Ping(ctx).Err(); err != nil {
			checks["redis"], status = "unavailable", http.StatusServiceUnavailable
		}
		c.JSON(status, gin.H{"status": map[bool]string{true: "ok", false: "degraded"}[status == http.StatusOK], "checks": checks})
	})

	authMW := middleware.NewAuth(issuer, rdb)
	v1 := r.Group("/api/v1")
	public := v1.Group("", middleware.RateLimit(rdb, "public", 120, time.Minute))
	authed := v1.Group("", authMW.Authenticate, middleware.RateLimit(rdb, "user", 300, time.Minute))
	adminG := authed.Group("/admin", middleware.RequireRole(authn.RoleAdmin))

	auth.NewHandler(authSvc, rdb).Routes(public, authed)
	user.NewHandler(users).Routes(authed, adminG)
	upload.NewService(deps.Storage).Register(authed)
	notification.NewHandler(notify).Routes(authed)
	countryH := country.NewHandler(places)
	countryH.Nationality = users.NationalityID
	countryH.Routes(authed, adminG)
	visa.NewHandler(visaSvc).Routes(authed, adminG)
	tourguide.NewHandler(tours).Routes(authed, adminG)
	booking.NewHandler(bookings, rdb).Routes(authed, adminG)
	payment.NewHandler(payments, rdb).Routes(authed, adminG)
	trip.NewHandler(trips).Routes(authed)
	document.NewHandler(documents).Routes(authed, adminG)
	ai.NewHandler(aiSvc).Routes(authed)
	maps.NewHandler(mapsSvc).Routes(authed)
	chat.NewHandler(chatSvc, cfg.CORSAllowedOrigins).Routes(public, authed, adminG)
	(&home.Handler{Users: users, Trips: trips, Documents: documents, Visa: visaSvc, Places: places, Guides: tours,
		Bookings: bookings, Payments: payments, Notify: notify}).Routes(authed)
	admin.NewHandler(db, users, bookings, payments, st, auditLog).Routes(adminG)
	broadcasts := notification.NewBroadcasts(notify, auditLog, rdb)
	broadcasts.Routes(adminG)

	runner := jobs.NewRunner(rdb, log)
	for _, j := range []jobs.Job{
		{Name: "booking-expire-holds", Schedule: "*/5 * * * *", Run: bookings.ExpireHolds},
		{Name: "booking-complete-tours", Schedule: "*/15 * * * *", Run: bookings.CompleteFinishedTours},
		{Name: "tour-reminders", Schedule: "5 * * * *", Run: bookings.SendTourReminders},
		{Name: "trip-status-sync", Schedule: "15 * * * *", Run: trips.SyncStatuses},
		{Name: "document-reminders", Schedule: "0 2 * * *", Run: documents.SendReminders},
		{Name: "auth-cleanup", Schedule: "30 3 * * *", Run: authSvc.Cleanup},
		{Name: "idempotency-cleanup", Schedule: "45 3 * * *", Run: payments.CleanupIdempotencyKeys},
		{Name: "broadcast-dispatch", Schedule: "* * * * *", Timeout: 15 * time.Minute, Run: broadcasts.Dispatch},
	} {
		if err := runner.Add(j); err != nil {
			return nil, err
		}
	}
	return &App{Handler: r, Jobs: runner, Hub: hub}, nil
}

var (
	notFoundRoute    = apperr.NotFound("ROUTE_NOT_FOUND", "Endpoint tidak ditemukan.")
	methodNotAllowed = apperr.New(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Metode HTTP tidak didukung.")
)
