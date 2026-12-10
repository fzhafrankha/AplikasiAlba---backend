package tourguide

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) Routes(authed, admin *gin.RouterGroup) {
	guide := middleware.RequireRole(authn.RoleTourGuide)
	guideOrAdmin := middleware.RequireRole(authn.RoleTourGuide, authn.RoleAdmin)
	schedRead := middleware.AdminPerm(authn.PermSchedulesRead)
	schedWrite := middleware.AdminPerm(authn.PermSchedulesWrite)
	guidesRead := middleware.AdminPerm(authn.PermGuidesRead)

	authed.PATCH("/me/tourguide-profile", guide, h.updateProfile)
	authed.POST("/me/tourguide-profile/verification", guide, h.submitVerification)
	authed.PUT("/me/tourguide-profile/bank-account", guide, h.updateBank)
	authed.GET("/me/tour-schedules", guide, h.mySchedules)

	authed.GET("/tour-guides", middleware.RequireRole(authn.RoleTraveller, authn.RoleAdmin), guidesRead, h.search)
	authed.GET("/tour-guides/:id", h.publicProfile)

	authed.POST("/tour-schedules", guide, h.createSchedule)
	authed.GET("/tour-schedules/:id", h.getSchedule)
	authed.PATCH("/tour-schedules/:id", guideOrAdmin, schedWrite, h.updateSchedule)
	authed.POST("/tour-schedules/:id/publish", guideOrAdmin, schedWrite, h.publish)
	authed.POST("/tour-schedules/:id/cancel", guideOrAdmin, schedWrite, h.cancel)
	authed.DELETE("/tour-schedules/:id", guideOrAdmin, schedWrite, h.delete)
	authed.GET("/tour-schedules/:id/registered-travellers", guideOrAdmin, schedRead, h.registered)

	admin.GET("/tourguides", guidesRead, h.adminList)
	admin.GET("/tourguides/:id", guidesRead, h.adminGet)
	admin.PATCH("/tourguides/:id/verify", middleware.AdminPerm(authn.PermGuidesVerify), h.adminVerify)
	admin.PATCH("/tourguides/:id/commission", middleware.AdminPerm(authn.PermGuidesCommission), h.adminCommission)
	admin.GET("/tour-schedules", schedRead, h.adminSchedules)
}

func (h *Handler) updateProfile(c *gin.Context) {
	var req UpdateProfileRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.UpdateProfile(c.Request.Context(), middleware.Principal(c).UserID, req)
	response.Result(c, out, err)
}

func (h *Handler) submitVerification(c *gin.Context) {
	var req SubmitVerificationRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.SubmitVerification(c.Request.Context(), middleware.Principal(c).UserID, req)
	response.Result(c, out, err)
}

func (h *Handler) updateBank(c *gin.Context) {
	var req BankAccount
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.UpdateBankAccount(c.Request.Context(), middleware.Principal(c).UserID, req)
	response.Result(c, out, err)
}

func (h *Handler) mySchedules(c *gin.Context) {
	p := httpx.Pagination(c)
	out, total, err := h.svc.MySchedules(c.Request.Context(), middleware.Principal(c).UserID, c.Query("status"), c.Query("upcoming") == "true", p.PerPage, p.Offset())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

type searchQuery struct {
	DestinationID string   `form:"destination_id" binding:"omitempty,uuid"`
	Date          string   `form:"date" binding:"omitempty,date"`
	Language      string   `form:"language" binding:"omitempty,max=10"`
	Category      string   `form:"category" binding:"omitempty,max=50"`
	Currency      string   `form:"currency" binding:"required_with=MinPrice MaxPrice,omitempty,currency"`
	MinPrice      *float64 `form:"min_price" binding:"omitempty,min=0"`
	MaxPrice      *float64 `form:"max_price" binding:"omitempty,min=0"`
	MinRating     *float64 `form:"min_rating" binding:"omitempty,min=0,max=5"`
}

func (h *Handler) search(c *gin.Context) {
	var q searchQuery
	if err := httpx.BindQuery(c, &q); err != nil {
		response.Error(c, err)
		return
	}
	p := httpx.Pagination(c)
	out, total, err := h.svc.Search(c.Request.Context(), GuideFilter{
		ScheduleFilter: ScheduleFilter{DestinationID: q.DestinationID, Date: q.Date, Category: q.Category, Currency: q.Currency,
			MinPrice: q.MinPrice, MaxPrice: q.MaxPrice, Limit: p.PerPage, Offset: p.Offset()},
		Language: q.Language, MinRating: q.MinRating,
	})
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) publicProfile(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.PublicProfile(c.Request.Context(), id)
	response.Result(c, out, err)
}

func (h *Handler) createSchedule(c *gin.Context) {
	var req ScheduleRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.CreateSchedule(c.Request.Context(), middleware.Principal(c).UserID, req)
	response.CreatedResult(c, out, err)
}

func (h *Handler) getSchedule(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.GetSchedule(c.Request.Context(), middleware.Principal(c), id)
	response.Result(c, out, err)
}

func (h *Handler) updateSchedule(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req ScheduleRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.UpdateSchedule(c.Request.Context(), middleware.Principal(c), id, req)
	response.Result(c, out, err)
}

func (h *Handler) publish(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Publish(c.Request.Context(), middleware.Principal(c), id)
	response.Result(c, out, err)
}

func (h *Handler) cancel(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req CancelScheduleRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Cancel(c.Request.Context(), middleware.Principal(c), id, req.Reason)
	response.Result(c, out, err)
}

func (h *Handler) delete(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	err = h.svc.Delete(c.Request.Context(), middleware.Principal(c), id)
	response.Result(c, gin.H{"deleted": true}, err)
}

func (h *Handler) registered(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.RegisteredTravellers(c.Request.Context(), middleware.Principal(c), id)
	response.Result(c, out, err)
}

func (h *Handler) adminList(c *gin.Context) {
	p := httpx.Pagination(c)
	out, total, err := h.svc.AdminList(c.Request.Context(), c.Query("verification_status"), p.PerPage, p.Offset())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) adminGet(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminGet(c.Request.Context(), middleware.Principal(c).UserID, id)
	response.Result(c, out, err)
}

func (h *Handler) adminVerify(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req VerifyRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminVerify(c.Request.Context(), middleware.Principal(c).UserID, id, req)
	response.Result(c, out, err)
}

func (h *Handler) adminCommission(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req CommissionRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminSetCommission(c.Request.Context(), middleware.Principal(c).UserID, id, req)
	response.Result(c, out, err)
}

func (h *Handler) adminSchedules(c *gin.Context) {
	p := httpx.Pagination(c)
	f := ScheduleFilter{DestinationID: c.Query("destination_id"), TourguideID: c.Query("tourguide_id"), Date: c.Query("date"), Limit: p.PerPage, Offset: p.Offset()}
	if st := c.Query("status"); st != "" {
		f.Statuses = []string{st}
	}
	f.UpcomingOnly, _ = strconv.ParseBool(c.Query("upcoming"))
	out, total, err := h.svc.AdminListSchedules(c.Request.Context(), f)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}
