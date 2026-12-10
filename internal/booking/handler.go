package booking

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
	authed.POST("/bookings", traveller, middleware.RateLimit(h.rdb, "booking-create", 20, time.Hour), h.create)
	authed.GET("/bookings", middleware.RequireRole(authn.RoleTraveller, authn.RoleTourGuide), h.listMine)
	authed.GET("/bookings/:id", middleware.AdminPerm(authn.PermBookingsRead), h.get)
	authed.GET("/bookings/:id/order-summary", traveller, h.orderSummary)
	authed.POST("/bookings/:id/cancel", middleware.RequireRole(authn.RoleTraveller, authn.RoleAdmin), middleware.AdminPerm(authn.PermBookingsCancel), h.cancel)
	authed.POST("/bookings/:id/review", traveller, h.review)

	admin.GET("/bookings", middleware.AdminPerm(authn.PermBookingsRead), h.adminList)
}

func (h *Handler) create(c *gin.Context) {
	var req CreateRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Create(c.Request.Context(), middleware.Principal(c).UserID, req)
	response.CreatedResult(c, out, err)
}

func (h *Handler) listMine(c *gin.Context) {
	p := httpx.Pagination(c)
	out, total, err := h.svc.ListMine(c.Request.Context(), middleware.Principal(c), c.Query("status"), p.PerPage, p.Offset())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) get(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Get(c.Request.Context(), middleware.Principal(c), id)
	response.Result(c, out, err)
}

func (h *Handler) orderSummary(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.OrderSummary(c.Request.Context(), middleware.Principal(c).UserID, id)
	response.Result(c, out, err)
}

func (h *Handler) cancel(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req CancelRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Cancel(c.Request.Context(), middleware.Principal(c), id, req)
	response.Result(c, out, err)
}

func (h *Handler) review(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req ReviewRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.CreateReview(c.Request.Context(), middleware.Principal(c).UserID, id, req)
	response.CreatedResult(c, out, err)
}

func parseDate(s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return nil, apperr.ErrValidation.WithDetails("format tanggal harus YYYY-MM-DD")
	}
	return &t, nil
}

func (h *Handler) adminList(c *gin.Context) {
	p := httpx.Pagination(c)
	from, err := parseDate(c.Query("date_from"))
	if err != nil {
		response.Error(c, err)
		return
	}
	to, err := parseDate(c.Query("date_to"))
	if err != nil {
		response.Error(c, err)
		return
	}
	if to != nil {
		t := to.AddDate(0, 0, 1)
		to = &t
	}
	f := Filter{TravellerID: c.Query("traveller_id"), TourguideID: c.Query("tourguide_id"), From: from, To: to, Limit: p.PerPage, Offset: p.Offset()}
	if st := c.Query("status"); st != "" {
		f.Statuses = []string{st}
	}
	if sid := c.Query("tour_schedule_id"); sid != "" {
		f.ScheduleIDs = []string{sid}
	}
	out, total, err := h.svc.AdminList(c.Request.Context(), f)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}
