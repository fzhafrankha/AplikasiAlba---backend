package payment

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
)

type Handler struct {
	svc *Service
	rdb *redis.Client
}

func NewHandler(svc *Service, rdb *redis.Client) *Handler { return &Handler{svc: svc, rdb: rdb} }

func (h *Handler) Routes(authed, admin *gin.RouterGroup) {
	traveller := middleware.RequireRole(authn.RoleTraveller)
	authed.GET("/bookings/:id/payment-instructions", traveller, h.instructions)
	authed.POST("/bookings/:id/payment-proofs", traveller, middleware.RateLimit(h.rdb, "payment-proof", 20, time.Hour), h.submitProof)
	authed.GET("/bookings/:id/payments", traveller, h.listForBooking)
	authed.GET("/bookings/:id/refunds", traveller, h.bookingRefunds)
	authed.PUT("/bookings/:id/refund-account", traveller, h.setRefundAccount)
	authed.GET("/me/earnings", middleware.RequireRole(authn.RoleTourGuide), h.myEarnings)

	banks := middleware.AdminPerm(authn.PermBankAccountsWrite)
	payRead := middleware.AdminPerm(authn.PermPaymentsRead)
	payWrite := middleware.AdminPerm(authn.PermPaymentsWrite)
	refunds := middleware.AdminPerm(authn.PermRefundsWrite)
	payouts := middleware.AdminPerm(authn.PermPayoutsWrite)
	admin.GET("/bank-accounts", banks, h.listAccounts)
	admin.POST("/bank-accounts", banks, h.createAccount)
	admin.PATCH("/bank-accounts/:id", banks, h.updateAccount)
	admin.DELETE("/bank-accounts/:id", banks, h.deleteAccount)
	admin.GET("/payments", payRead, h.adminPayments)
	admin.GET("/payments/:id", payRead, h.adminPayment)
	admin.POST("/payments/:id/approve", payWrite, h.approve)
	admin.POST("/payments/:id/reject", payWrite, h.reject)
	admin.POST("/payments/:id/refund", payWrite, h.adminRefund)
	admin.GET("/refunds", refunds, h.adminRefunds)
	admin.POST("/refunds/:id/complete", refunds, h.completeRefund)
	admin.GET("/payouts", payouts, h.listPayouts)
	admin.GET("/payouts/available", payouts, h.available)
	admin.POST("/payouts", payouts, h.createPayout)
	admin.POST("/payouts/:id/mark-paid", payouts, h.markPayoutPaid)
	admin.POST("/payouts/:id/cancel", payouts, h.cancelPayout)
	admin.GET("/revenue", middleware.AdminPerm(authn.PermRevenueRead), h.revenue)
}

func uid(c *gin.Context) string { return middleware.Principal(c).UserID }

// withID runs fn with a validated :id path parameter and renders the result.
func withID(c *gin.Context, fn func(id string) (any, error)) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := fn(id)
	response.Result(c, out, err)
}

func bind[T any](c *gin.Context) (*T, bool) {
	var req T
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return nil, false
	}
	return &req, true
}

func (h *Handler) instructions(c *gin.Context) {
	withID(c, func(id string) (any, error) { return h.svc.Instructions(c.Request.Context(), uid(c), id) })
}

func (h *Handler) submitProof(c *gin.Context) {
	req, ok := bind[SubmitProofRequest](c)
	if !ok {
		return
	}
	key := c.GetHeader("Idempotency-Key")
	if len(key) > 128 {
		response.Error(c, apperr.ErrValidation.WithDetails("Idempotency-Key maksimal 128 karakter"))
		return
	}
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.SubmitProof(c.Request.Context(), uid(c), id, key, *req)
	response.CreatedResult(c, out, err)
}

func (h *Handler) listForBooking(c *gin.Context) {
	withID(c, func(id string) (any, error) { return h.svc.ListForBooking(c.Request.Context(), uid(c), id) })
}

func (h *Handler) bookingRefunds(c *gin.Context) {
	withID(c, func(id string) (any, error) { return h.svc.BookingRefunds(c.Request.Context(), uid(c), id) })
}

func (h *Handler) setRefundAccount(c *gin.Context) {
	req, ok := bind[RefundAccount](c)
	if !ok {
		return
	}
	withID(c, func(id string) (any, error) {
		return gin.H{"saved": true}, h.svc.SetRefundAccount(c.Request.Context(), uid(c), id, *req)
	})
}

func (h *Handler) myEarnings(c *gin.Context) {
	p := httpx.Pagination(c)
	out, total, err := h.svc.GuideEarnings(c.Request.Context(), uid(c), p.PerPage, p.Offset())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

// ---- admin ----

func (h *Handler) listAccounts(c *gin.Context) {
	out, err := h.svc.ListAccounts(c.Request.Context())
	response.Result(c, out, err)
}

func (h *Handler) createAccount(c *gin.Context) {
	req, ok := bind[BankAccountRequest](c)
	if !ok {
		return
	}
	out, err := h.svc.CreateAccount(c.Request.Context(), uid(c), *req)
	response.CreatedResult(c, out, err)
}

func (h *Handler) updateAccount(c *gin.Context) {
	req, ok := bind[BankAccountRequest](c)
	if !ok {
		return
	}
	withID(c, func(id string) (any, error) { return h.svc.UpdateAccount(c.Request.Context(), uid(c), id, *req) })
}

func (h *Handler) deleteAccount(c *gin.Context) {
	withID(c, func(id string) (any, error) {
		return gin.H{"deleted": true}, h.svc.DeleteAccount(c.Request.Context(), uid(c), id)
	})
}

func dateRange(c *gin.Context, fromKey, toKey string) (*time.Time, *time.Time, error) {
	var from, to *time.Time
	if v := c.Query(fromKey); v != "" {
		t, err := time.Parse(time.DateOnly, v)
		if err != nil {
			return nil, nil, apperr.ErrValidation.WithDetails(fromKey + " harus YYYY-MM-DD")
		}
		from = &t
	}
	if v := c.Query(toKey); v != "" {
		t, err := time.Parse(time.DateOnly, v)
		if err != nil {
			return nil, nil, apperr.ErrValidation.WithDetails(toKey + " harus YYYY-MM-DD")
		}
		t = t.AddDate(0, 0, 1)
		to = &t
	}
	return from, to, nil
}

func (h *Handler) adminPayments(c *gin.Context) {
	p := httpx.Pagination(c)
	from, to, err := dateRange(c, "date_from", "date_to")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, total, err := h.svc.AdminListPayments(c.Request.Context(), AdminFilter{Status: c.Query("status"), From: from, To: to, Limit: p.PerPage, Offset: p.Offset()})
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) adminPayment(c *gin.Context) {
	withID(c, func(id string) (any, error) { return h.svc.AdminGetPayment(c.Request.Context(), id) })
}

func (h *Handler) approve(c *gin.Context) {
	var req ReviewRequest
	if c.Request.ContentLength > 0 {
		if err := httpx.BindJSON(c, &req); err != nil {
			response.Error(c, err)
			return
		}
	}
	withID(c, func(id string) (any, error) { return h.svc.Approve(c.Request.Context(), uid(c), id, req) })
}

func (h *Handler) reject(c *gin.Context) {
	req, ok := bind[RejectRequest](c)
	if !ok {
		return
	}
	withID(c, func(id string) (any, error) { return h.svc.Reject(c.Request.Context(), uid(c), id, *req) })
}

func (h *Handler) adminRefund(c *gin.Context) {
	req, ok := bind[AdminRefundRequest](c)
	if !ok {
		return
	}
	withID(c, func(id string) (any, error) {
		return gin.H{"requested": true}, h.svc.AdminRefund(c.Request.Context(), uid(c), id, *req)
	})
}

func (h *Handler) adminRefunds(c *gin.Context) {
	p := httpx.Pagination(c)
	out, total, err := h.svc.AdminListRefunds(c.Request.Context(), uid(c), c.Query("status"), p.PerPage, p.Offset())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) completeRefund(c *gin.Context) {
	req, ok := bind[CompleteRefundRequest](c)
	if !ok {
		return
	}
	withID(c, func(id string) (any, error) { return h.svc.CompleteRefund(c.Request.Context(), uid(c), id, *req) })
}

func (h *Handler) listPayouts(c *gin.Context) {
	p := httpx.Pagination(c)
	out, total, err := h.svc.ListPayouts(c.Request.Context(), c.Query("tourguide_id"), c.Query("status"), p.PerPage, p.Offset())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) available(c *gin.Context) {
	out, err := h.svc.AvailableBalances(c.Request.Context())
	response.Result(c, out, err)
}

func (h *Handler) createPayout(c *gin.Context) {
	req, ok := bind[CreatePayoutRequest](c)
	if !ok {
		return
	}
	out, err := h.svc.CreatePayout(c.Request.Context(), uid(c), *req)
	response.CreatedResult(c, out, err)
}

func (h *Handler) markPayoutPaid(c *gin.Context) {
	req, ok := bind[MarkPayoutPaidRequest](c)
	if !ok {
		return
	}
	withID(c, func(id string) (any, error) { return h.svc.MarkPayoutPaid(c.Request.Context(), uid(c), id, *req) })
}

func (h *Handler) cancelPayout(c *gin.Context) {
	withID(c, func(id string) (any, error) {
		return gin.H{"cancelled": true}, h.svc.CancelPayout(c.Request.Context(), uid(c), id)
	})
}

func (h *Handler) revenue(c *gin.Context) {
	from, to, err := dateRange(c, "from", "to")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Revenue(c.Request.Context(), RevenueFilter{From: from, To: to, TourguideID: c.Query("tourguide_id"), DestinationID: c.Query("destination_id")})
	response.Result(c, out, err)
}
