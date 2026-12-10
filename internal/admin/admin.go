// Package admin holds admin-only aggregation: dashboard overview, system settings and audit logs
// (product.md §38). Resource-specific admin endpoints live in their own modules.
package admin

import (
	"context"
	"encoding/json"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/booking"
	"github.com/zhafran/trevora-backend/internal/payment"
	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
	"github.com/zhafran/trevora-backend/internal/platform/settings"
	"github.com/zhafran/trevora-backend/internal/user"
)

type Handler struct {
	db       *gorm.DB
	users    *user.Service
	bookings *booking.Service
	payments *payment.Service
	settings *settings.Service
	audit    *audit.Logger
}

func NewHandler(db *gorm.DB, users *user.Service, bookings *booking.Service, payments *payment.Service, st *settings.Service, a *audit.Logger) *Handler {
	return &Handler{db: db, users: users, bookings: bookings, payments: payments, settings: st, audit: a}
}

func (h *Handler) Routes(admin *gin.RouterGroup) {
	admin.GET("/overview", h.overview)
	admin.GET("/system/activity", h.activity)
	admin.GET("/settings", h.getSettings)
	settings := middleware.AdminPerm(authn.PermSettingsWrite)
	admin.PUT("/settings/commission-rate", settings, h.setCommission)
	admin.PUT("/settings/refund-policy", settings, h.setRefundPolicy)
	admin.PUT("/settings/supported-currencies", settings, h.setCurrencies)
	admin.PUT("/settings/booking-hold-hours", settings, h.setHold)
	admin.GET("/audit-logs", middleware.AdminPerm(authn.PermAuditRead), h.auditLogs)
	admin.GET("/users/:id/activity", middleware.AdminPerm(authn.PermUsersRead), h.userActivity)
}

type Overview struct {
	UsersByRole        map[string]int64          `json:"users_by_role"`
	BookingsByStatus   map[string]int64          `json:"bookings_by_status"`
	BookingsToday      map[string]int64          `json:"bookings_today"`
	PendingGuideReview int64                     `json:"pending_guide_verifications"`
	PendingRefunds     int64                     `json:"refunds_to_transfer"`
	PaymentsToVerify   int64                     `json:"payments_awaiting_verification"`
	OpenSupportChats   int64                     `json:"open_support_chats"`
	RevenueThisMonth   []payment.CurrencyRevenue `json:"revenue_this_month"`
}

func (h *Handler) count(ctx context.Context, table, where string, args ...any) int64 {
	var n int64
	database.Conn(ctx, h.db).Table(table).Where(where, args...).Count(&n)
	return n
}

func (h *Handler) overview(c *gin.Context) {
	ctx := c.Request.Context()
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	byRole, err := h.users.CountByRole(ctx)
	if err != nil {
		response.Error(c, apperr.Internal(err))
		return
	}
	all, err := h.bookings.CountByStatus(ctx, nil)
	if err != nil {
		response.Error(c, apperr.Internal(err))
		return
	}
	todayCounts, _ := h.bookings.CountByStatus(ctx, &today)
	rev, err := h.payments.Revenue(ctx, payment.RevenueFilter{From: &month})
	if err != nil {
		response.Error(c, err)
		return
	}
	response.OK(c, Overview{
		UsersByRole: byRole, BookingsByStatus: all, BookingsToday: todayCounts,
		PendingGuideReview: h.count(ctx, "tourguide_profiles", "verification_status = ?", "pending"),
		PendingRefunds:     h.count(ctx, "refunds", "status = ?", "pending"),
		PaymentsToVerify:   h.count(ctx, "payments", "status = ?", "submitted"),
		OpenSupportChats: h.count(ctx, "chat_rooms cr", "cr.type IN ? AND cr.last_message_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id = cr.last_sender_id AND u.role = 'admin')",
			[]string{"traveller_admin", "guide_admin"}),
		RevenueThisMonth: rev.ByCurrency,
	})
}

// activity summarises the last 24h for the "Monitor System" screen.
func (h *Handler) activity(c *gin.Context) {
	ctx := c.Request.Context()
	since := time.Now().UTC().Add(-24 * time.Hour)
	var failedLogins int64
	database.Conn(ctx, h.db).Table("audit_logs").Where("action = ? AND created_at >= ?", "auth.login_failed", since).Count(&failedLogins)
	response.OK(c, gin.H{
		"window_hours":       24,
		"new_users":          h.count(ctx, "users", "created_at >= ?", since),
		"new_bookings":       h.count(ctx, "bookings", "created_at >= ?", since),
		"payments_approved":  h.count(ctx, "payments", "paid_at >= ?", since),
		"payments_submitted": h.count(ctx, "payments", "submitted_at >= ?", since),
		"failed_logins":      failedLogins,
		"refund_token_reuse": h.count(ctx, "audit_logs", "action = ? AND created_at >= ?", "auth.refresh_token_reuse_detected", since),
		"ai_messages":        h.count(ctx, "ai_messages", "created_at >= ?", since),
		"chat_messages":      h.count(ctx, "messages", "created_at >= ?", since),
	})
}

func (h *Handler) getSettings(c *gin.Context) {
	out, err := h.settings.All(c.Request.Context())
	if err != nil {
		response.Error(c, apperr.Internal(err))
		return
	}
	response.OK(c, out)
}

func (h *Handler) put(c *gin.Context, key string, v any) {
	adminID := middleware.Principal(c).UserID
	if err := h.settings.Set(c.Request.Context(), key, v, adminID); err != nil {
		response.Error(c, apperr.Internal(err))
		return
	}
	raw, _ := json.Marshal(v)
	h.audit.Record(c.Request.Context(), audit.Entry{ActorID: adminID, Action: "admin.update_setting", TargetType: "setting",
		Metadata: map[string]any{"key": key, "value": json.RawMessage(raw)}})
	h.getSettings(c)
}

func (h *Handler) setCommission(c *gin.Context) {
	var req struct {
		Rate *float64 `json:"rate" binding:"required,min=0,max=100"`
	}
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	h.put(c, settings.KeyCommissionRateDefault, *req.Rate)
}

func (h *Handler) setRefundPolicy(c *gin.Context) {
	var req settings.RefundPolicy
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	hasZero := false
	for _, t := range req.Tiers {
		hasZero = hasZero || t.MinHoursBefore == 0
	}
	if !hasZero {
		response.Error(c, apperr.ErrValidation.WithDetails("harus ada tier dengan min_hours_before = 0"))
		return
	}
	h.put(c, settings.KeyRefundPolicy, req)
}

func (h *Handler) setCurrencies(c *gin.Context) {
	var req struct {
		Currencies []string `json:"currencies" binding:"required,min=1,max=30,dive,currency"`
	}
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	h.put(c, settings.KeySupportedCurrencies, req.Currencies)
}

func (h *Handler) setHold(c *gin.Context) {
	var req struct {
		Hours int `json:"hours" binding:"required,min=1,max=72"`
	}
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	h.put(c, settings.KeyBookingHoldHours, req.Hours)
}

func (h *Handler) auditLogs(c *gin.Context) {
	p := httpx.Pagination(c)
	f := audit.Filter{ActorUserID: c.Query("actor_user_id"), Action: c.Query("action"), Limit: p.PerPage, Offset: p.Offset()}
	if v := c.Query("date_from"); v != "" {
		if t, err := time.Parse(time.DateOnly, v); err == nil {
			f.From = &t
		}
	}
	if v := c.Query("date_to"); v != "" {
		if t, err := time.Parse(time.DateOnly, v); err == nil {
			t = t.AddDate(0, 0, 1)
			f.To = &t
		}
	}
	out, total, err := h.audit.List(c.Request.Context(), f)
	if err != nil {
		response.Error(c, apperr.Internal(err))
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) userActivity(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	ctx := c.Request.Context()
	u, err := h.users.Get(ctx, id)
	if err != nil {
		response.Error(c, err)
		return
	}
	bookings, _, err := h.bookings.AdminList(ctx, booking.Filter{TravellerID: id, Limit: 20})
	if err != nil {
		response.Error(c, err)
		return
	}
	logs, _, err := h.audit.List(ctx, audit.Filter{ActorUserID: id, Limit: 50})
	if err != nil {
		response.Error(c, apperr.Internal(err))
		return
	}
	response.OK(c, gin.H{"user": h.users.View(u), "last_login_at": u.LastLoginAt, "recent_bookings": bookings, "recent_activity": logs})
}
