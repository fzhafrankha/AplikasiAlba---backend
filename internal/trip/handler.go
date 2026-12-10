package trip

import (
	"github.com/gin-gonic/gin"

	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) Routes(authed *gin.RouterGroup) {
	t := middleware.RequireRole(authn.RoleTraveller)
	authed.POST("/trips", t, h.create)
	authed.GET("/trips", t, h.list)
	authed.GET("/trips/:id", middleware.AdminPerm(authn.PermTripsRead), h.get)
	authed.PATCH("/trips/:id", t, h.update)
	authed.POST("/trips/:id/confirm", t, h.confirm)
	authed.POST("/trips/:id/cancel", t, h.cancel)
	authed.DELETE("/trips/:id", t, h.delete)
	authed.GET("/trips/:id/itinerary", middleware.AdminPerm(authn.PermTripsRead), h.itinerary)
	authed.POST("/trips/:id/itinerary/items", t, h.addItem)
	authed.PATCH("/itinerary-items/:id", t, h.updateItem)
	authed.DELETE("/itinerary-items/:id", t, h.deleteItem)
	authed.POST("/tourist-places/:id/add-to-trip", t, h.addPlace)
}

func uid(c *gin.Context) string { return middleware.Principal(c).UserID }

func (h *Handler) create(c *gin.Context) {
	var req CreateRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Create(c.Request.Context(), uid(c), req)
	response.CreatedResult(c, out, err)
}

func (h *Handler) list(c *gin.Context) {
	p := httpx.Pagination(c)
	out, total, err := h.svc.List(c.Request.Context(), uid(c), c.Query("status"), p.PerPage, p.Offset())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) withID(c *gin.Context, fn func(id string) (any, error)) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := fn(id)
	response.Result(c, out, err)
}

func (h *Handler) get(c *gin.Context) {
	h.withID(c, func(id string) (any, error) { return h.svc.Get(c.Request.Context(), middleware.Principal(c), id) })
}

func (h *Handler) update(c *gin.Context) {
	var req UpdateRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	h.withID(c, func(id string) (any, error) { return h.svc.Update(c.Request.Context(), uid(c), id, req) })
}

func (h *Handler) confirm(c *gin.Context) {
	h.withID(c, func(id string) (any, error) { return h.svc.Confirm(c.Request.Context(), uid(c), id) })
}

func (h *Handler) cancel(c *gin.Context) {
	h.withID(c, func(id string) (any, error) { return h.svc.Cancel(c.Request.Context(), uid(c), id) })
}

func (h *Handler) delete(c *gin.Context) {
	h.withID(c, func(id string) (any, error) {
		return gin.H{"deleted": true}, h.svc.Delete(c.Request.Context(), uid(c), id)
	})
}

func (h *Handler) itinerary(c *gin.Context) {
	h.withID(c, func(id string) (any, error) { return h.svc.Itinerary(c.Request.Context(), middleware.Principal(c), id) })
}

func (h *Handler) addItem(c *gin.Context) {
	var req ItemRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AddItem(c.Request.Context(), uid(c), id, req)
	response.CreatedResult(c, out, err)
}

func (h *Handler) updateItem(c *gin.Context) {
	var req ItemRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	h.withID(c, func(id string) (any, error) { return h.svc.UpdateItem(c.Request.Context(), uid(c), id, req) })
}

func (h *Handler) deleteItem(c *gin.Context) {
	h.withID(c, func(id string) (any, error) {
		return gin.H{"deleted": true}, h.svc.DeleteItem(c.Request.Context(), uid(c), id)
	})
}

type addPlaceRequest struct {
	TripID        string `json:"trip_id" binding:"required,uuid"`
	DayNumber     int    `json:"day_number" binding:"required,min=1,max=60"`
	ScheduledTime string `json:"scheduled_time" binding:"omitempty,hhmm"`
}

func (h *Handler) addPlace(c *gin.Context) {
	var req addPlaceRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AddPlaceToTrip(c.Request.Context(), uid(c), id, req.TripID, req.DayNumber, req.ScheduledTime)
	response.CreatedResult(c, out, err)
}
