package ai

import (
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) Routes(authed *gin.RouterGroup) {
	// AI calls cost money per request: tight per-user limits on top of the global one.
	g := authed.Group("", middleware.RequireRole(authn.RoleTraveller),
		middleware.RateLimit(h.svc.rdb, "ai-minute", 10, time.Minute),
		middleware.RateLimit(h.svc.rdb, "ai-day", 200, 24*time.Hour))
	g.POST("/ai/recommendations", h.recommend)
	g.POST("/ai/chat", h.chat)
	g.POST("/trips/:id/itinerary/generate", h.generate)
	g.POST("/trips/:id/itinerary/regenerate", h.generate)

	t := authed.Group("", middleware.RequireRole(authn.RoleTraveller))
	t.GET("/ai/conversations", h.conversations)
	t.GET("/ai/conversations/:id/messages", h.messages)
	t.DELETE("/ai/conversations/:id", h.deleteConversation)
}

type recommendRequest struct {
	TripID string `json:"trip_id" binding:"required,uuid"`
	Fresh  bool   `json:"fresh"`
}

func (h *Handler) recommend(c *gin.Context) {
	var req recommendRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Recommend(c.Request.Context(), middleware.Principal(c).UserID, req.TripID, req.Fresh)
	response.Result(c, out, err)
}

func (h *Handler) generate(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.GenerateItinerary(c.Request.Context(), middleware.Principal(c).UserID, id)
	response.Result(c, out, err)
}

func (h *Handler) chat(c *gin.Context) {
	var req ChatRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Chat(c.Request.Context(), middleware.Principal(c).UserID, req)
	response.Result(c, out, err)
}

func (h *Handler) conversations(c *gin.Context) {
	p := httpx.Pagination(c)
	out, err := h.svc.Conversations(c.Request.Context(), middleware.Principal(c).UserID, p.PerPage, p.Offset())
	response.Result(c, out, err)
}

func (h *Handler) messages(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Messages(c.Request.Context(), middleware.Principal(c).UserID, id)
	response.Result(c, out, err)
}

func (h *Handler) deleteConversation(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	err = h.svc.DeleteConversation(c.Request.Context(), middleware.Principal(c).UserID, id)
	response.Result(c, gin.H{"deleted": true}, err)
}
