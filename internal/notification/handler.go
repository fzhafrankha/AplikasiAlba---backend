package notification

import (
	"github.com/gin-gonic/gin"

	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

type deviceRequest struct {
	DeviceToken string `json:"device_token" binding:"required,max=1024"`
	Platform    string `json:"platform" binding:"required,oneof=android ios web"`
}

type deviceDeleteRequest struct {
	DeviceToken string `json:"device_token" binding:"required,max=1024"`
}

func (h *Handler) Routes(authed *gin.RouterGroup) {
	authed.POST("/me/fcm-token", h.register)
	authed.DELETE("/me/fcm-token", h.unregister)
	authed.GET("/notifications", h.list)
	authed.GET("/notifications/unread-count", h.unreadCount)
	authed.POST("/notifications/read-all", h.readAll)
	authed.POST("/notifications/:id/read", h.read)
}

func (h *Handler) register(c *gin.Context) {
	var req deviceRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	err := h.svc.RegisterDevice(c.Request.Context(), middleware.Principal(c).UserID, req.DeviceToken, req.Platform)
	response.Result(c, gin.H{"registered": true}, err)
}

func (h *Handler) unregister(c *gin.Context) {
	var req deviceDeleteRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	err := h.svc.UnregisterDevice(c.Request.Context(), middleware.Principal(c).UserID, req.DeviceToken)
	response.Result(c, gin.H{"unregistered": true}, err)
}

func (h *Handler) list(c *gin.Context) {
	p := httpx.Pagination(c)
	out, total, err := h.svc.List(c.Request.Context(), middleware.Principal(c).UserID, c.Query("unread_only") == "true", p.PerPage, p.Offset())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) unreadCount(c *gin.Context) {
	n, err := h.svc.UnreadCount(c.Request.Context(), middleware.Principal(c).UserID)
	response.Result(c, gin.H{"unread": n}, err)
}

func (h *Handler) read(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	err = h.svc.MarkRead(c.Request.Context(), middleware.Principal(c).UserID, id)
	response.Result(c, gin.H{"read": true}, err)
}

func (h *Handler) readAll(c *gin.Context) {
	err := h.svc.MarkAllRead(c.Request.Context(), middleware.Principal(c).UserID)
	response.Result(c, gin.H{"read": true}, err)
}
