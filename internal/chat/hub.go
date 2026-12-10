package chat

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"

	"github.com/zhafran/trevora-backend/internal/platform/authn"
)

const (
	busChannel   = "ws:events"
	presenceTTL  = 75 * time.Second
	writeWait    = 10 * time.Second
	pongWait     = 60 * time.Second
	pingInterval = 30 * time.Second
	sendBuffer   = 64
)

// Event is the envelope on the wire: {"event": "...", "payload": {...}}.
type Event struct {
	Event   string `json:"event"`
	Payload any    `json:"payload"`
}

// busMsg is what instances exchange over Redis. Users targets user ids; Role targets every
// connected user with that role (admin support queue), narrowed to admins holding Perm if set.
type busMsg struct {
	Users []string        `json:"users,omitempty"`
	Role  string          `json:"role,omitempty"`
	Perm  string          `json:"perm,omitempty"`
	Data  json.RawMessage `json:"data"`
	// Kick closes the targeted users' connections instead of delivering Data.
	Kick bool `json:"kick,omitempty"`
}

type client struct {
	userID     string
	role       string
	adminRoles []string
	conn       *websocket.Conn
	send       chan []byte
}

// Hub keeps this instance's connections and relays events published by any instance through
// Redis pub/sub, so the API can run with several replicas.
type Hub struct {
	mu    sync.RWMutex
	users map[string]map[*client]struct{}
	rdb   *redis.Client
	log   *slog.Logger
}

func NewHub(rdb *redis.Client, log *slog.Logger) *Hub {
	return &Hub{users: map[string]map[*client]struct{}{}, rdb: rdb, log: log}
}

// Run consumes the Redis bus until ctx ends.
func (h *Hub) Run(ctx context.Context) {
	for ctx.Err() == nil {
		sub := h.rdb.Subscribe(ctx, busChannel)
		ch := sub.Channel()
	loop:
		for {
			select {
			case <-ctx.Done():
				_ = sub.Close()
				return
			case m, ok := <-ch:
				if !ok {
					break loop
				}
				var bm busMsg
				if err := json.Unmarshal([]byte(m.Payload), &bm); err == nil {
					h.deliverLocal(bm)
				}
			}
		}
		_ = sub.Close()
		h.log.Warn("websocket bus disconnected, retrying")
		time.Sleep(time.Second)
	}
}

func (h *Hub) deliverLocal(bm busMsg) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if bm.Kick {
		for _, uid := range bm.Users {
			for c := range h.users[uid] {
				_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "session revoked"), time.Now().Add(time.Second))
				_ = c.conn.Close()
			}
		}
		return
	}
	push := func(c *client) {
		select {
		case c.send <- bm.Data:
		default:
			// Slow consumer: drop the event rather than block the hub. Messages are persisted and
			// the client resyncs history on reconnect.
		}
	}
	for _, uid := range bm.Users {
		for c := range h.users[uid] {
			push(c)
		}
	}
	if bm.Role != "" {
		for _, conns := range h.users {
			for c := range conns {
				if c.role == bm.Role && (bm.Perm == "" || c.principal().Can(authn.Permission(bm.Perm))) {
					push(c)
				}
			}
		}
	}
}

func (h *Hub) publish(ctx context.Context, bm busMsg) {
	b, _ := json.Marshal(bm)
	if err := h.rdb.Publish(ctx, busChannel, b).Err(); err != nil {
		h.log.Warn("publish websocket event failed, delivering locally", "err", err)
		h.deliverLocal(bm)
	}
}

func (h *Hub) SendToUsers(ctx context.Context, users []string, ev Event) {
	data, _ := json.Marshal(ev)
	h.publish(ctx, busMsg{Users: users, Data: data})
}

func (h *Hub) SendToRole(ctx context.Context, role string, ev Event) {
	data, _ := json.Marshal(ev)
	h.publish(ctx, busMsg{Role: role, Data: data})
}

// SendToAdmins delivers ev to every connected admin holding perm.
func (h *Hub) SendToAdmins(ctx context.Context, perm authn.Permission, ev Event) {
	data, _ := json.Marshal(ev)
	h.publish(ctx, busMsg{Role: authn.RoleAdmin, Perm: string(perm), Data: data})
}

func (c *client) principal() authn.Principal {
	return authn.Principal{UserID: c.userID, Role: c.role, AdminRoles: c.adminRoles}
}

// Disconnect closes every connection of userID on all instances (account disabled or deleted).
func (h *Hub) Disconnect(ctx context.Context, userID string) {
	h.publish(ctx, busMsg{Users: []string{userID}, Kick: true})
}

// PublishToUser implements notification.Realtime.
func (h *Hub) PublishToUser(ctx context.Context, userID, event string, payload any) {
	h.SendToUsers(ctx, []string{userID}, Event{Event: event, Payload: payload})
}

func presenceKey(userID string) string { return "presence:" + userID }

// Online reports whether the user has a live connection on any instance.
func (h *Hub) Online(ctx context.Context, userID string) bool {
	n, err := h.rdb.Exists(ctx, presenceKey(userID)).Result()
	return err == nil && n > 0
}

func (h *Hub) register(c *client) {
	h.mu.Lock()
	if h.users[c.userID] == nil {
		h.users[c.userID] = map[*client]struct{}{}
	}
	h.users[c.userID][c] = struct{}{}
	h.mu.Unlock()
	h.rdb.Set(context.Background(), presenceKey(c.userID), 1, presenceTTL)
}

func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	last := false
	if conns, ok := h.users[c.userID]; ok {
		delete(conns, c)
		if len(conns) == 0 {
			delete(h.users, c.userID)
			last = true
		}
	}
	h.mu.Unlock()
	close(c.send)
	if last {
		// Another instance may still hold a connection; it refreshes presence on its next ping.
		h.rdb.Del(context.Background(), presenceKey(c.userID))
	}
}

// CloseAll disconnects every local client (graceful shutdown); clients reconnect elsewhere.
func (h *Hub) CloseAll() {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, conns := range h.users {
		for c := range conns {
			_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseServiceRestart, "server restarting"), time.Now().Add(time.Second))
			_ = c.conn.Close()
		}
	}
}

func (h *Hub) writePump(c *client) {
	ticker := time.NewTicker(pingInterval)
	defer func() {
		ticker.Stop()
		_ = c.conn.Close()
	}()
	for {
		select {
		case msg, ok := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				_ = c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
			h.rdb.Set(context.Background(), presenceKey(c.userID), 1, presenceTTL)
		}
	}
}

func (c *client) emit(ev Event) {
	b, _ := json.Marshal(ev)
	select {
	case c.send <- b:
	default:
	}
}
