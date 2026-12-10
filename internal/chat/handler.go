package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
)

type Handler struct {
	svc      *Service
	upgrader websocket.Upgrader
}

// NewHandler: allowedOrigins restricts browser origins; native mobile clients send no Origin.
func NewHandler(svc *Service, allowedOrigins []string) *Handler {
	set := map[string]bool{}
	for _, o := range allowedOrigins {
		set[o] = true
	}
	return &Handler{svc: svc, upgrader: websocket.Upgrader{
		ReadBufferSize: 4096, WriteBufferSize: 4096,
		CheckOrigin: func(r *http.Request) bool {
			o := r.Header.Get("Origin")
			return o == "" || set[o]
		},
	}}
}

func (h *Handler) Routes(public, authed, admin *gin.RouterGroup) {
	public.GET("/ws", h.ws)
	authed.POST("/ws/ticket", h.ticket)

	// Admins only take part in support rooms, so every chat route needs the support permission.
	support := middleware.AdminPerm(authn.PermSupportChat)
	authed.GET("/chat-rooms", support, h.listRooms)
	authed.POST("/chat-rooms", support, h.createRoom)
	authed.GET("/chat-rooms/:id/messages", support, h.history)
	authed.POST("/chat-rooms/:id/messages", support, h.send)
	authed.POST("/chat-rooms/:id/messages/read", support, h.read)

	party := middleware.RequireRole(authn.RoleTraveller, authn.RoleTourGuide)
	authed.GET("/bookings/:id/location-sharing", party, h.sharingState)
	authed.POST("/bookings/:id/location-sharing", party, h.startSharing)
	authed.DELETE("/bookings/:id/location-sharing", party, h.stopSharing)
	authed.PUT("/bookings/:id/location", party, h.updateLocation)

	admin.GET("/support-inbox", support, h.inbox)
	admin.GET("/chat-rooms/:id/messages", support, h.history)
	admin.POST("/chat-rooms/:id/assign", support, h.assign)
}

func (h *Handler) ticket(c *gin.Context) {
	out, err := h.svc.IssueTicket(c.Request.Context(), middleware.Principal(c))
	response.Result(c, out, err)
}

type inbound struct {
	Event   string          `json:"event"`
	Payload json.RawMessage `json:"payload"`
}

const maxFrame = 16 << 10

// ws upgrades with a single-use ticket from POST /ws/ticket.
func (h *Handler) ws(c *gin.Context) {
	p, err := h.svc.redeemTicket(c.Request.Context(), c.Query("ticket"))
	if err != nil {
		response.Error(c, apperr.Unauthorized("INVALID_WS_TICKET", "Tiket WebSocket tidak valid atau kedaluwarsa."))
		return
	}
	conn, err := h.upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	cl := &client{userID: p.UserID, role: p.Role, adminRoles: p.AdminRoles, conn: conn, send: make(chan []byte, sendBuffer)}
	h.svc.hub.register(cl)
	go h.svc.hub.writePump(cl)
	l := logger.From(c.Request.Context()).With("user_id", p.UserID)
	// The request context ends when the handler returns; the read loop gets its own.
	ctx := logger.WithContext(authn.WithPrincipal(context.Background(), *p), l)
	defer h.svc.hub.unregister(cl)

	conn.SetReadLimit(maxFrame)
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(pongWait)) })
	cl.emit(Event{Event: "connected", Payload: map[string]any{"user_id": p.UserID}})
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var in inbound
		if err := json.Unmarshal(data, &in); err != nil {
			cl.emit(Event{Event: "error", Payload: map[string]string{"code": "INVALID_EVENT", "message": "Format event tidak valid."}})
			continue
		}
		h.dispatch(ctx, *p, cl, in)
	}
}

func (h *Handler) dispatch(ctx context.Context, p authn.Principal, cl *client, in inbound) {
	fail := func(err error, ref string) {
		e, ok := apperr.As(err)
		if !ok {
			e = apperr.Internal(err)
			logger.From(ctx).Error("websocket event failed", "event", in.Event, "err", err)
		}
		cl.emit(Event{Event: "error", Payload: map[string]any{"code": e.Code, "message": e.Message, "ref": ref}})
	}
	switch in.Event {
	case "message:send":
		var req struct {
			SendRequest
			ClientMessageID string `json:"client_message_id"`
		}
		if err := json.Unmarshal(in.Payload, &req); err != nil || req.ChatRoomID == "" {
			fail(apperr.ErrValidation, req.ClientMessageID)
			return
		}
		m, err := h.svc.Send(ctx, p, req.ChatRoomID, req.SendRequest)
		if err != nil {
			fail(err, req.ClientMessageID)
			return
		}
		cl.emit(Event{Event: "message:ack", Payload: map[string]any{"client_message_id": req.ClientMessageID, "message": m}})
	case "typing":
		var req struct {
			ChatRoomID string `json:"chat_room_id"`
		}
		_ = json.Unmarshal(in.Payload, &req)
		if err := h.svc.Typing(ctx, p, req.ChatRoomID); err != nil {
			fail(err, "")
		}
	case "message:read":
		var req struct {
			ChatRoomID string `json:"chat_room_id"`
		}
		_ = json.Unmarshal(in.Payload, &req)
		if err := h.svc.MarkRead(ctx, p, req.ChatRoomID); err != nil {
			fail(err, "")
		}
	case "location:update":
		var req struct {
			BookingID string `json:"booking_id"`
			UpdateLocationRequest
		}
		if err := json.Unmarshal(in.Payload, &req); err != nil || req.Lat < -90 || req.Lat > 90 || req.Lng < -180 || req.Lng > 180 {
			fail(apperr.ErrValidation, "")
			return
		}
		if err := h.svc.UpdateLocation(ctx, p, req.BookingID, req.UpdateLocationRequest); err != nil {
			fail(err, "")
		}
	case "ping":
		cl.emit(Event{Event: "pong", Payload: map[string]any{"at": time.Now().UTC()}})
	default:
		fail(apperr.BadRequest("UNKNOWN_EVENT", "Event tidak dikenal."), "")
	}
}

func (h *Handler) listRooms(c *gin.Context) {
	p := httpx.Pagination(c)
	out, err := h.svc.ListRooms(c.Request.Context(), middleware.Principal(c), p.PerPage, p.Offset())
	response.Result(c, out, err)
}

func (h *Handler) createRoom(c *gin.Context) {
	var req CreateRoomRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.CreateRoom(c.Request.Context(), middleware.Principal(c), req)
	response.Result(c, out, err)
}

func (h *Handler) history(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	out, err := h.svc.History(c.Request.Context(), middleware.Principal(c), id, c.Query("before"), limit)
	response.Result(c, out, err)
}

func (h *Handler) send(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req SendRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Send(c.Request.Context(), middleware.Principal(c), id, req)
	response.CreatedResult(c, out, err)
}

func (h *Handler) read(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	err = h.svc.MarkRead(c.Request.Context(), middleware.Principal(c), id)
	response.Result(c, gin.H{"read": true}, err)
}

func (h *Handler) inbox(c *gin.Context) {
	p := httpx.Pagination(c)
	out, total, err := h.svc.SupportInbox(c.Request.Context(), middleware.Principal(c), c.Query("unanswered") == "true", p.PerPage, p.Offset())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) assign(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	err = h.svc.Assign(c.Request.Context(), middleware.Principal(c).UserID, id)
	response.Result(c, gin.H{"assigned": true}, err)
}

func (h *Handler) bookingCall(c *gin.Context, fn func(id string) (any, error)) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := fn(id)
	response.Result(c, out, err)
}

func (h *Handler) sharingState(c *gin.Context) {
	h.bookingCall(c, func(id string) (any, error) {
		return h.svc.SharingState(c.Request.Context(), middleware.Principal(c), id)
	})
}

func (h *Handler) startSharing(c *gin.Context) {
	var req StartSharingRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	h.bookingCall(c, func(id string) (any, error) {
		return h.svc.StartSharing(c.Request.Context(), middleware.Principal(c), id, req)
	})
}

func (h *Handler) stopSharing(c *gin.Context) {
	h.bookingCall(c, func(id string) (any, error) {
		return gin.H{"stopped": true}, h.svc.StopSharing(c.Request.Context(), middleware.Principal(c), id)
	})
}

func (h *Handler) updateLocation(c *gin.Context) {
	var req UpdateLocationRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	h.bookingCall(c, func(id string) (any, error) {
		return gin.H{"updated": true}, h.svc.UpdateLocation(c.Request.Context(), middleware.Principal(c), id, req)
	})
}
