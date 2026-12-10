// Package chat implements traveller/guide/admin messaging over WebSocket + REST, the admin support
// inbox, and opt-in live location sharing (product.md §31–§33, §42).
package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/booking"
	"github.com/zhafran/trevora-backend/internal/notification"
	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/types"
	"github.com/zhafran/trevora-backend/internal/upload"
	"github.com/zhafran/trevora-backend/internal/user"
)

const (
	RoomTravellerGuide = "traveller_guide"
	RoomTravellerAdmin = "traveller_admin"
	RoomGuideAdmin     = "guide_admin"

	maxTextLen = 4000
)

var ErrRoomNotFound = apperr.NotFound("CHAT_ROOM_NOT_FOUND", "Ruang chat tidak ditemukan.")

type Room struct {
	ID              string     `gorm:"primaryKey" json:"id"`
	Type            string     `json:"type"`
	ParticipantAID  string     `gorm:"column:participant_a_id" json:"participant_a_id"`
	ParticipantBID  *string    `gorm:"column:participant_b_id" json:"participant_b_id"`
	PairKey         string     `json:"pair_key"`
	BookingID       *string    `json:"booking_id"`
	Subject         *string    `json:"subject"`
	AssignedAdminID *string    `json:"assigned_admin_id"`
	LastMessageAt   *time.Time `json:"last_message_at"`
	LastSenderID    *string    `json:"last_sender_id"`
	CreatedAt       time.Time  `json:"created_at"`
}

func (Room) TableName() string { return "chat_rooms" }

func (r *Room) isSupport() bool { return r.Type == RoomTravellerAdmin || r.Type == RoomGuideAdmin }

type Message struct {
	ID         string                     `gorm:"primaryKey" json:"id"`
	ChatRoomID string                     `json:"chat_room_id"`
	SenderID   string                     `json:"sender_id"`
	Type       string                     `json:"type"`
	Content    *string                    `json:"content"`
	Metadata   types.JSON[map[string]any] `json:"metadata"`
	ReadAt     *time.Time                 `json:"read_at"`
	CreatedAt  time.Time                  `json:"created_at"`
}

type Service struct {
	db       *gorm.DB
	rdb      *redis.Client
	hub      *Hub
	users    *user.Service
	bookings *booking.Service
	uploads  *upload.Service
	notify   *notification.Service
	audit    *audit.Logger
}

func NewService(db *gorm.DB, rdb *redis.Client, hub *Hub, users *user.Service, bookings *booking.Service, uploads *upload.Service,
	notify *notification.Service, audit *audit.Logger) *Service {
	return &Service{db: db, rdb: rdb, hub: hub, users: users, bookings: bookings, uploads: uploads, notify: notify, audit: audit}
}

func (s *Service) conn(ctx context.Context) *gorm.DB { return database.Conn(ctx, s.db) }

// ---- views ----

type RoomView struct {
	ID              string       `json:"id"`
	Type            string       `json:"type"`
	BookingID       *string      `json:"booking_id"`
	Subject         *string      `json:"subject"`
	Counterpart     *user.Basic  `json:"counterpart"`
	Participants    []user.Basic `json:"participants,omitempty"`
	AssignedAdminID *string      `json:"assigned_admin_id,omitempty"`
	LastMessageAt   *time.Time   `json:"last_message_at"`
	LastMessage     *MessageView `json:"last_message"`
	UnreadCount     int64        `json:"unread_count"`
	CreatedAt       time.Time    `json:"created_at"`
}

type MessageView struct {
	ID         string         `json:"id"`
	ChatRoomID string         `json:"chat_room_id"`
	SenderID   string         `json:"sender_id"`
	Type       string         `json:"type"`
	Content    *string        `json:"content"`
	FileURL    string         `json:"file_url,omitempty"`
	Metadata   map[string]any `json:"metadata"`
	ReadAt     *time.Time     `json:"read_at"`
	CreatedAt  time.Time      `json:"created_at"`
}

func (s *Service) messageView(ctx context.Context, m *Message) MessageView {
	v := MessageView{ID: m.ID, ChatRoomID: m.ChatRoomID, SenderID: m.SenderID, Type: m.Type, Content: m.Content, Metadata: m.Metadata.V, ReadAt: m.ReadAt, CreatedAt: m.CreatedAt}
	if (m.Type == "image" || m.Type == "document") && m.Content != nil {
		v.FileURL, _ = s.uploads.SignedURL(ctx, *m.Content)
		v.Content = nil
	}
	return v
}

func (s *Service) roomViews(ctx context.Context, p authn.Principal, rooms []Room) ([]RoomView, error) {
	ids := []string{}
	for _, r := range rooms {
		ids = append(ids, r.ParticipantAID)
		if r.ParticipantBID != nil {
			ids = append(ids, *r.ParticipantBID)
		}
	}
	basics, err := s.users.Basics(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]RoomView, 0, len(rooms))
	for i := range rooms {
		r := &rooms[i]
		v := RoomView{ID: r.ID, Type: r.Type, BookingID: r.BookingID, Subject: r.Subject, LastMessageAt: r.LastMessageAt, CreatedAt: r.CreatedAt}
		other := r.ParticipantAID
		if other == p.UserID && r.ParticipantBID != nil {
			other = *r.ParticipantBID
		}
		if other != p.UserID {
			b := basics[other]
			if p.Role == authn.RoleTourGuide && b.Role == authn.RoleTraveller {
				b.Name = user.DisplayName(b.Name)
			}
			v.Counterpart = &b
		} else {
			// Support room seen by its owner: the counterpart is the support team.
			v.Counterpart = &user.Basic{Name: "Trevora Support", Role: authn.RoleAdmin}
		}
		if p.Role == authn.RoleAdmin {
			v.AssignedAdminID = r.AssignedAdminID
			v.Participants = []user.Basic{basics[r.ParticipantAID]}
		}
		var last Message
		if err := s.conn(ctx).Where("chat_room_id = ?", r.ID).Order("created_at DESC").First(&last).Error; err == nil {
			mv := s.messageView(ctx, &last)
			v.LastMessage = &mv
		}
		s.conn(ctx).Model(&Message{}).Where("chat_room_id = ? AND sender_id <> ? AND read_at IS NULL", r.ID, p.UserID).Count(&v.UnreadCount)
		out = append(out, v)
	}
	return out, nil
}

// ---- access ----

func (s *Service) room(ctx context.Context, id string) (*Room, error) {
	var r Room
	if err := s.conn(ctx).First(&r, "id = ?", id).Error; err != nil {
		if database.IsNotFound(err) {
			return nil, ErrRoomNotFound
		}
		return nil, apperr.Internal(err)
	}
	return &r, nil
}

// accessible: participants, plus any admin for support rooms.
func (s *Service) accessible(ctx context.Context, p authn.Principal, id string) (*Room, error) {
	r, err := s.room(ctx, id)
	if err != nil {
		return nil, err
	}
	if r.ParticipantAID == p.UserID || (r.ParticipantBID != nil && *r.ParticipantBID == p.UserID) {
		return r, nil
	}
	if p.Can(authn.PermSupportChat) && r.isSupport() {
		return r, nil
	}
	return nil, ErrRoomNotFound
}

// recipients returns who should receive events of the room other than the sender, and whether the
// admin role should be broadcast (unassigned support rooms).
func (s *Service) recipients(r *Room, senderID string) (users []string, broadcastAdmins bool) {
	add := func(id string) {
		if id != senderID {
			users = append(users, id)
		}
	}
	add(r.ParticipantAID)
	if r.ParticipantBID != nil {
		add(*r.ParticipantBID)
	}
	if r.isSupport() {
		if r.AssignedAdminID != nil {
			add(*r.AssignedAdminID)
		} else {
			broadcastAdmins = true
		}
	}
	return users, broadcastAdmins
}

// ---- rooms ----

type CreateRoomRequest struct {
	// Kind: "guide" (traveller<->guide via a booking) or "support" (with Trevora admins).
	Kind      string `json:"kind" binding:"required,oneof=guide support"`
	BookingID string `json:"booking_id" binding:"required_if=Kind guide,omitempty,uuid"`
	Subject   string `json:"subject" binding:"max=150"`
	// ParticipantID is used by admins to open a support room with a specific user.
	ParticipantID string `json:"participant_id" binding:"omitempty,uuid"`
}

func (s *Service) getOrCreate(ctx context.Context, r *Room) (*Room, error) {
	var existing Room
	if err := s.conn(ctx).First(&existing, "pair_key = ?", r.PairKey).Error; err == nil {
		if r.BookingID != nil && (existing.BookingID == nil || *existing.BookingID != *r.BookingID) {
			s.conn(ctx).Model(&existing).Update("booking_id", *r.BookingID)
			existing.BookingID = r.BookingID
		}
		return &existing, nil
	}
	r.ID, r.CreatedAt = uuid.NewString(), time.Now().UTC()
	if err := s.conn(ctx).Create(r).Error; err != nil {
		if database.IsDuplicate(err) {
			return s.getOrCreate(ctx, &Room{PairKey: r.PairKey, BookingID: r.BookingID})
		}
		return nil, apperr.Internal(err)
	}
	return r, nil
}

// CreateRoom gets or creates a room. Room types are derived from roles, never chosen by clients.
// Traveller<->guide rooms require a booking between them, which prevents unsolicited messages.
func (s *Service) CreateRoom(ctx context.Context, p authn.Principal, req CreateRoomRequest) (*RoomView, error) {
	var r *Room
	var err error
	switch req.Kind {
	case "guide":
		if p.Role == authn.RoleAdmin {
			return nil, apperr.ErrForbidden
		}
		traveller, guideUser, status, _, _, err2 := s.bookings.Participants(ctx, req.BookingID)
		if err2 != nil {
			return nil, err2
		}
		if p.UserID != traveller && p.UserID != guideUser {
			return nil, booking.ErrBookingNotFound
		}
		if status == booking.StatusFailed {
			return nil, apperr.Unprocessable("BOOKING_NOT_ACTIVE", "Booking tidak aktif.")
		}
		bid := req.BookingID
		r, err = s.getOrCreate(ctx, &Room{Type: RoomTravellerGuide, ParticipantAID: traveller, ParticipantBID: &guideUser,
			PairKey: "tg:" + traveller + ":" + guideUser, BookingID: &bid})
	case "support":
		owner, ownerRole := p.UserID, p.Role
		if p.Role == authn.RoleAdmin {
			if req.ParticipantID == "" {
				return nil, apperr.ErrValidation.WithDetails("participant_id wajib diisi untuk admin")
			}
			u, err2 := s.users.Get(ctx, req.ParticipantID)
			if err2 != nil {
				return nil, err2
			}
			owner, ownerRole = u.ID, u.Role
		}
		typ := RoomTravellerAdmin
		switch ownerRole {
		case authn.RoleTourGuide:
			typ = RoomGuideAdmin
		case authn.RoleAdmin:
			return nil, apperr.Unprocessable("INVALID_PARTICIPANT", "Support chat hanya untuk traveller atau tour guide.")
		}
		nr := &Room{Type: typ, ParticipantAID: owner, PairKey: typ + ":" + owner}
		if req.Subject != "" {
			nr.Subject = &req.Subject
		}
		if req.BookingID != "" {
			bid := req.BookingID
			nr.BookingID = &bid
		}
		if p.Role == authn.RoleAdmin {
			nr.AssignedAdminID = &p.UserID
		}
		r, err = s.getOrCreate(ctx, nr)
		if err == nil && req.Subject != "" {
			s.conn(ctx).Model(r).Update("subject", req.Subject)
			r.Subject = &req.Subject
		}
	}
	if err != nil {
		return nil, err
	}
	views, err := s.roomViews(ctx, p, []Room{*r})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

func (s *Service) ListRooms(ctx context.Context, p authn.Principal, limit, offset int) ([]RoomView, error) {
	var rooms []Room
	err := s.conn(ctx).Where("participant_a_id = ? OR participant_b_id = ?", p.UserID, p.UserID).
		Order("last_message_at IS NULL, last_message_at DESC").Limit(limit).Offset(offset).Find(&rooms).Error
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return s.roomViews(ctx, p, rooms)
}

// SupportInbox lists support rooms; unanswered=true keeps those whose last message is not from an admin.
func (s *Service) SupportInbox(ctx context.Context, p authn.Principal, unanswered bool, limit, offset int) ([]RoomView, int64, error) {
	q := s.conn(ctx).Model(&Room{}).Where("chat_rooms.type IN ? AND chat_rooms.last_message_at IS NOT NULL", []string{RoomTravellerAdmin, RoomGuideAdmin})
	if unanswered {
		q = q.Joins("LEFT JOIN users ls ON ls.id = chat_rooms.last_sender_id").Where("ls.role IS NULL OR ls.role <> ?", authn.RoleAdmin)
	}
	var total int64
	q.Count(&total)
	var rooms []Room
	if err := q.Select("chat_rooms.*").Order("chat_rooms.last_message_at DESC").Limit(limit).Offset(offset).Find(&rooms).Error; err != nil {
		return nil, 0, apperr.Internal(err)
	}
	out, err := s.roomViews(ctx, p, rooms)
	return out, total, err
}

func (s *Service) Assign(ctx context.Context, adminID, roomID string) error {
	r, err := s.room(ctx, roomID)
	if err != nil {
		return err
	}
	if !r.isSupport() {
		return ErrRoomNotFound
	}
	if err := s.conn(ctx).Model(r).Update("assigned_admin_id", adminID).Error; err != nil {
		return apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.assign_support_chat", TargetType: "chat_room", TargetID: roomID})
	return nil
}

// ---- messages ----

func (s *Service) History(ctx context.Context, p authn.Principal, roomID, before string, limit int) ([]MessageView, error) {
	if _, err := s.accessible(ctx, p, roomID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	q := s.conn(ctx).Where("chat_room_id = ?", roomID)
	if before != "" {
		var ref Message
		if err := s.conn(ctx).First(&ref, "id = ? AND chat_room_id = ?", before, roomID).Error; err == nil {
			q = q.Where("(created_at < ?) OR (created_at = ? AND id < ?)", ref.CreatedAt, ref.CreatedAt, ref.ID)
		}
	}
	var list []Message
	if err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&list).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]MessageView, len(list))
	for i := range list {
		out[i] = s.messageView(ctx, &list[i])
	}
	return out, nil
}

type SendRequest struct {
	ChatRoomID string         `json:"chat_room_id" binding:"omitempty,uuid"`
	Type       string         `json:"type" binding:"required,oneof=text image document location booking_reference"`
	Content    string         `json:"content" binding:"max=4000"`
	Metadata   map[string]any `json:"metadata"`
}

func floatOf(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}

func (s *Service) Send(ctx context.Context, p authn.Principal, roomID string, req SendRequest) (*MessageView, error) {
	r, err := s.accessible(ctx, p, roomID)
	if err != nil {
		return nil, err
	}
	m := &Message{ID: uuid.NewString(), ChatRoomID: r.ID, SenderID: p.UserID, Type: req.Type, CreatedAt: time.Now().UTC()}
	content := strings.TrimSpace(req.Content)
	switch req.Type {
	case "text":
		if content == "" || len([]rune(content)) > maxTextLen {
			return nil, apperr.ErrValidation.WithDetails("content wajib diisi (maks 4000 karakter)")
		}
		m.Content = &content
	case "image", "document":
		obj, err := s.uploads.Verify(ctx, p.UserID, upload.PurposeChatAttachment, content)
		if err != nil {
			return nil, err
		}
		m.Content = &obj.Key
		m.Metadata = types.NewJSON(map[string]any{"content_type": obj.ContentType, "size_bytes": obj.Size})
	case "location":
		lat, ok1 := floatOf(req.Metadata["lat"])
		lng, ok2 := floatOf(req.Metadata["lng"])
		if !ok1 || !ok2 || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
			return nil, apperr.ErrValidation.WithDetails("metadata.lat dan metadata.lng wajib valid")
		}
		meta := map[string]any{"lat": lat, "lng": lng}
		if label, ok := req.Metadata["label"].(string); ok && len(label) <= 150 {
			meta["label"] = label
		}
		m.Metadata = types.NewJSON(meta)
	case "booking_reference":
		bid, _ := req.Metadata["booking_id"].(string)
		if _, err := uuid.Parse(bid); err != nil {
			return nil, apperr.ErrValidation.WithDetails("metadata.booking_id wajib diisi")
		}
		trav, guide, _, _, _, err := s.bookings.Participants(ctx, bid)
		if err != nil {
			return nil, err
		}
		// The referenced booking must involve the sender (admins may reference any).
		if p.Role != authn.RoleAdmin && trav != p.UserID && guide != p.UserID {
			return nil, booking.ErrBookingNotFound
		}
		m.Metadata = types.NewJSON(map[string]any{"booking_id": bid})
	}
	err = database.InTx(ctx, s.db, func(ctx context.Context) error {
		if err := s.conn(ctx).Create(m).Error; err != nil {
			return err
		}
		fields := map[string]any{"last_message_at": m.CreatedAt, "last_sender_id": p.UserID}
		// The first admin to answer an unassigned support chat takes it.
		if p.Role == authn.RoleAdmin && r.isSupport() && r.AssignedAdminID == nil {
			fields["assigned_admin_id"] = p.UserID
			r.AssignedAdminID = &p.UserID
		}
		return s.conn(ctx).Model(&Room{}).Where("id = ?", r.ID).Updates(fields).Error
	})
	if err != nil {
		return nil, apperr.Internal(err)
	}
	v := s.messageView(ctx, m)
	ev := Event{Event: "message:new", Payload: v}
	users, admins := s.recipients(r, p.UserID)
	s.hub.SendToUsers(ctx, append(users, p.UserID), ev) // echo to sender's other devices
	if admins {
		s.hub.SendToAdmins(ctx, authn.PermSupportChat, ev)
	}
	s.pushOffline(ctx, p, r, users, m)
	return &v, nil
}

// pushOffline falls back to FCM for recipients without a live connection; WebSocket alone is not a
// delivery guarantee.
func (s *Service) pushOffline(ctx context.Context, sender authn.Principal, r *Room, users []string, m *Message) {
	basics, _ := s.users.Basics(ctx, []string{sender.UserID})
	name := basics[sender.UserID].Name
	if sender.Role == authn.RoleAdmin {
		name = "Trevora Support"
	}
	body := "Mengirim lampiran"
	switch m.Type {
	case "text":
		body = types.Deref(m.Content)
		if r := []rune(body); len(r) > 120 {
			body = string(r[:120]) + "…"
		}
	case "location":
		body = "Membagikan lokasi"
	case "booking_reference":
		body = "Membagikan detail booking"
	}
	for _, uid := range users {
		if s.hub.Online(ctx, uid) {
			continue
		}
		s.notify.Send(ctx, uid, notification.Message{Type: notification.TypeChatMessage, Title: name, Body: body,
			Data: map[string]string{"chat_room_id": r.ID, "message_id": m.ID}})
	}
}

func (s *Service) MarkRead(ctx context.Context, p authn.Principal, roomID string) error {
	r, err := s.accessible(ctx, p, roomID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if err := s.conn(ctx).Model(&Message{}).Where("chat_room_id = ? AND sender_id <> ? AND read_at IS NULL", roomID, p.UserID).
		Update("read_at", now).Error; err != nil {
		return apperr.Internal(err)
	}
	users, _ := s.recipients(r, p.UserID)
	s.hub.SendToUsers(ctx, users, Event{Event: "message:read", Payload: map[string]any{"chat_room_id": roomID, "reader_id": p.UserID, "read_at": now}})
	return nil
}

func (s *Service) Typing(ctx context.Context, p authn.Principal, roomID string) error {
	r, err := s.accessible(ctx, p, roomID)
	if err != nil {
		return err
	}
	users, _ := s.recipients(r, p.UserID)
	s.hub.SendToUsers(ctx, users, Event{Event: "typing", Payload: map[string]any{"chat_room_id": roomID, "user_id": p.UserID}})
	return nil
}

// ---- WebSocket tickets ----

const ticketTTL = 60 * time.Second

// IssueTicket returns a single-use token for the WebSocket handshake so access tokens never appear
// in URLs (proxy and access logs).
func (s *Service) IssueTicket(ctx context.Context, p authn.Principal) (map[string]any, error) {
	t := uuid.NewString() + uuid.NewString()
	b, _ := json.Marshal(p)
	if err := s.rdb.Set(ctx, "ws:ticket:"+t, b, ticketTTL).Err(); err != nil {
		return nil, apperr.Internal(err)
	}
	return map[string]any{"ticket": t, "expires_in": int(ticketTTL.Seconds())}, nil
}

func (s *Service) redeemTicket(ctx context.Context, t string) (*authn.Principal, error) {
	b, err := s.rdb.GetDel(ctx, "ws:ticket:"+t).Bytes()
	if err != nil {
		return nil, fmt.Errorf("invalid ticket")
	}
	var p authn.Principal
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// ---- user.AccountParticipant ----

func (s *Service) ExportUserData(ctx context.Context, userID string) (map[string]any, error) {
	var msgs []Message
	if err := s.conn(ctx).Where("sender_id = ?", userID).Order("created_at").Limit(5000).Find(&msgs).Error; err != nil {
		return nil, err
	}
	return map[string]any{"chat_messages_sent": msgs}, nil
}

func (s *Service) CanDeleteUser(context.Context, string) error { return nil }

func (s *Service) AnonymizeUser(ctx context.Context, userID string) error {
	return s.conn(ctx).Model(&Message{}).Where("sender_id = ?", userID).
		Updates(map[string]any{"content": "[pesan dihapus]", "type": "text", "metadata": nil}).Error
}
