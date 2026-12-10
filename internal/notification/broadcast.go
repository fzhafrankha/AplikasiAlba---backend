package notification

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/cache"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
	"github.com/zhafran/trevora-backend/internal/platform/types"
)

const TypeAnnouncement = "announcement"

const (
	BroadcastQueued  = "queued"
	BroadcastSending = "sending"
	BroadcastSent    = "sent"
	BroadcastFailed  = "failed"

	SegmentTripCountry          = "trip_country"
	SegmentScheduleParticipants = "schedule_participants"
	SegmentDestinationGuides    = "destination_guides"

	broadcastBatch = 1000
)

// Audience selects broadcast recipients: either Roles, or one Segment with its id. Only active,
// non-anonymized users are included.
type Audience struct {
	Roles          []string `json:"roles,omitempty" binding:"omitempty,max=2,dive,oneof=traveller tour_guide"`
	Segment        string   `json:"segment,omitempty" binding:"omitempty,oneof=trip_country schedule_participants destination_guides"`
	CountryID      string   `json:"country_id,omitempty" binding:"omitempty,uuid"`
	TourScheduleID string   `json:"tour_schedule_id,omitempty" binding:"omitempty,uuid"`
	DestinationID  string   `json:"destination_id,omitempty" binding:"omitempty,uuid"`
}

var ErrInvalidAudience = apperr.Unprocessable("INVALID_AUDIENCE", "Target penerima tidak valid.")

// Validate enforces exactly one of Roles or Segment, and the id each segment needs.
func (a Audience) Validate() error {
	if (len(a.Roles) > 0) == (a.Segment != "") {
		return ErrInvalidAudience
	}
	switch a.Segment {
	case SegmentTripCountry:
		if a.CountryID == "" {
			return ErrInvalidAudience
		}
	case SegmentScheduleParticipants:
		if a.TourScheduleID == "" {
			return ErrInvalidAudience
		}
	case SegmentDestinationGuides:
		if a.DestinationID == "" {
			return ErrInvalidAudience
		}
	}
	return nil
}

type Broadcast struct {
	ID             string               `gorm:"primaryKey" json:"id"`
	CreatedBy      string               `json:"created_by"`
	Title          string               `json:"title"`
	Body           string               `json:"body"`
	Audience       types.JSON[Audience] `json:"audience"`
	Status         string               `json:"status"`
	RecipientCount int                  `json:"recipient_count"`
	SentCount      int                  `json:"sent_count"`
	Error          *string              `json:"error"`
	CreatedAt      time.Time            `json:"created_at"`
	StartedAt      *time.Time           `json:"started_at"`
	FinishedAt     *time.Time           `json:"finished_at"`
}

type BroadcastRequest struct {
	Title    string   `json:"title" binding:"required,min=1,max=100"`
	Body     string   `json:"body" binding:"required,min=1,max=500"`
	Audience Audience `json:"audience"`
}

type Broadcasts struct {
	svc   *Service
	audit *audit.Logger
	rdb   *redis.Client
}

func NewBroadcasts(svc *Service, auditLog *audit.Logger, rdb *redis.Client) *Broadcasts {
	return &Broadcasts{svc: svc, audit: auditLog, rdb: rdb}
}

func (b *Broadcasts) conn(ctx context.Context) *gorm.DB { return database.Conn(ctx, b.svc.db) }

// recipients builds the query selecting recipient user ids for a.
func (b *Broadcasts) recipients(ctx context.Context, a Audience) *gorm.DB {
	q := b.conn(ctx).Table("users u").Select("DISTINCT u.id").
		Where("u.status = 'active' AND u.anonymized_at IS NULL AND u.deleted_at IS NULL")
	switch a.Segment {
	case SegmentTripCountry:
		q = q.Joins("JOIN trips t ON t.traveller_id = u.id").
			Where("t.country_id = ? AND t.status IN ?", a.CountryID, []string{"planning", "upcoming", "ongoing"})
	case SegmentScheduleParticipants:
		q = q.Joins("JOIN bookings bk ON bk.traveller_id = u.id").
			Where("bk.tour_schedule_id = ? AND bk.status IN ?", a.TourScheduleID, []string{"paid", "confirmed"})
	case SegmentDestinationGuides:
		q = q.Joins("JOIN tourguide_profiles gp ON gp.user_id = u.id").
			Joins("JOIN tour_schedules ts ON ts.tourguide_id = gp.id").
			Where("ts.destination_id = ? AND ts.status IN ?", a.DestinationID, []string{"published", "full", "completed"})
	default:
		q = q.Where("u.role IN ?", a.Roles)
	}
	return q
}

func (b *Broadcasts) Preview(ctx context.Context, a Audience) (int64, error) {
	if err := a.Validate(); err != nil {
		return 0, err
	}
	var n int64
	if err := b.conn(ctx).Table("(?) r", b.recipients(ctx, a)).Count(&n).Error; err != nil {
		return 0, apperr.Internal(err)
	}
	return n, nil
}

// Create queues a broadcast; the broadcast-dispatch job delivers it.
func (b *Broadcasts) Create(ctx context.Context, actor authn.Principal, req BroadcastRequest) (*Broadcast, error) {
	n, err := b.Preview(ctx, req.Audience)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, apperr.Unprocessable("NO_RECIPIENTS", "Tidak ada penerima untuk target ini.")
	}
	if ok, _, _ := cache.Allow(ctx, b.rdb, "broadcast:"+actor.UserID, 10, time.Hour); !ok {
		return nil, apperr.TooMany("TOO_MANY_BROADCASTS", "Batas 10 broadcast per jam tercapai.")
	}
	bc := &Broadcast{
		ID: uuid.NewString(), CreatedBy: actor.UserID, Title: req.Title, Body: req.Body,
		Audience: types.NewJSON(req.Audience), Status: BroadcastQueued, RecipientCount: int(n), CreatedAt: time.Now().UTC(),
	}
	if err := b.conn(ctx).Create(bc).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	b.audit.Record(ctx, audit.Entry{ActorID: actor.UserID, Action: "admin.create_broadcast", TargetType: "broadcast", TargetID: bc.ID,
		Metadata: map[string]any{"audience": req.Audience, "recipient_count": n}})
	return bc, nil
}

var ErrBroadcastNotFound = apperr.NotFound("BROADCAST_NOT_FOUND", "Broadcast tidak ditemukan.")

func (b *Broadcasts) Get(ctx context.Context, id string) (*Broadcast, error) {
	var bc Broadcast
	err := b.conn(ctx).First(&bc, "id = ?", id).Error
	if database.IsNotFound(err) {
		return nil, ErrBroadcastNotFound
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return &bc, nil
}

func (b *Broadcasts) List(ctx context.Context, status string, limit, offset int) ([]Broadcast, int64, error) {
	q := b.conn(ctx).Model(&Broadcast{})
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, apperr.Internal(err)
	}
	out := []Broadcast{}
	err := q.Order("created_at DESC").Limit(limit).Offset(offset).Find(&out).Error
	return out, total, err
}

// Dispatch delivers queued broadcasts (job broadcast-dispatch). Recipients are resolved at send
// time; the per-broadcast dedupe key keeps a retried batch from notifying anyone twice.
func (b *Broadcasts) Dispatch(ctx context.Context) error {
	var queued []Broadcast
	// "sending" rows left behind by a crashed run are resumed; dedupe makes that safe.
	if err := b.conn(ctx).Where("status IN ?", []string{BroadcastQueued, BroadcastSending}).Order("created_at").Limit(5).Find(&queued).Error; err != nil {
		return err
	}
	for i := range queued {
		if err := b.send(ctx, &queued[i]); err != nil {
			msg := err.Error()
			if len(msg) > 500 {
				msg = msg[:500]
			}
			now := time.Now().UTC()
			b.conn(ctx).Model(&Broadcast{}).Where("id = ?", queued[i].ID).
				Updates(map[string]any{"status": BroadcastFailed, "error": msg, "finished_at": now})
			logger.From(ctx).Error("broadcast failed", "broadcast_id", queued[i].ID, "err", err)
		}
	}
	return nil
}

func (b *Broadcasts) send(ctx context.Context, bc *Broadcast) error {
	now := time.Now().UTC()
	if err := b.conn(ctx).Model(&Broadcast{}).Where("id = ?", bc.ID).
		Updates(map[string]any{"status": BroadcastSending, "started_at": now}).Error; err != nil {
		return err
	}
	var ids []string
	if err := b.recipients(ctx, bc.Audience.V).Order("u.id").Pluck("u.id", &ids).Error; err != nil {
		return fmt.Errorf("resolve recipients: %w", err)
	}
	dedupe := "broadcast:" + bc.ID
	data := map[string]string{"broadcast_id": bc.ID}
	sent := 0
	for chunk := range slices.Chunk(ids, broadcastBatch) {
		rows := make([]Notification, len(chunk))
		for i, uid := range chunk {
			rows[i] = Notification{ID: uuid.NewString(), UserID: uid, Type: TypeAnnouncement, Title: bc.Title, Body: bc.Body,
				Data: types.NewJSON(data), DedupeKey: &dedupe, CreatedAt: time.Now().UTC()}
		}
		if err := b.conn(ctx).Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(rows, 500).Error; err != nil {
			return fmt.Errorf("store notifications: %w", err)
		}
		if b.svc.realtime != nil {
			for _, n := range rows {
				b.svc.realtime.PublishToUser(ctx, n.UserID, "notification:new", n)
			}
		}
		b.pushBatch(ctx, chunk, PushMessage{Title: bc.Title, Body: bc.Body,
			Data: map[string]string{"type": TypeAnnouncement, "broadcast_id": bc.ID}})
		sent += len(chunk)
		b.conn(ctx).Model(&Broadcast{}).Where("id = ?", bc.ID).Update("sent_count", sent)
	}
	done := time.Now().UTC()
	return b.conn(ctx).Model(&Broadcast{}).Where("id = ?", bc.ID).
		Updates(map[string]any{"status": BroadcastSent, "sent_count": sent, "recipient_count": len(ids), "finished_at": done}).Error
}

// pushBatch sends one push to every device of userIDs. Push failures are logged, never fatal:
// the in-app notification is already stored.
func (b *Broadcasts) pushBatch(ctx context.Context, userIDs []string, m PushMessage) {
	var toks []FCMToken
	if err := b.conn(ctx).Where("user_id IN ?", userIDs).Find(&toks).Error; err != nil || len(toks) == 0 {
		return
	}
	raw := make([]string, len(toks))
	for i, t := range toks {
		raw[i] = t.DeviceToken
	}
	invalid, err := b.svc.pusher.Push(ctx, raw, m)
	if err != nil {
		logger.From(ctx).Warn("broadcast push failed", "err", err)
	}
	b.svc.dropTokens(ctx, invalid)
}

// ---- HTTP ----

func (b *Broadcasts) Routes(admin *gin.RouterGroup) {
	g := admin.Group("/broadcasts", middleware.AdminPerm(authn.PermBroadcastsWrite))
	g.POST("/preview", b.previewH)
	g.POST("", b.createH)
	g.GET("", b.listH)
	g.GET("/:id", b.getH)
}

func (b *Broadcasts) previewH(c *gin.Context) {
	var a Audience
	if err := httpx.BindJSON(c, &a); err != nil {
		response.Error(c, err)
		return
	}
	n, err := b.Preview(c.Request.Context(), a)
	response.Result(c, gin.H{"recipient_count": n}, err)
}

func (b *Broadcasts) createH(c *gin.Context) {
	var req BroadcastRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := b.Create(c.Request.Context(), middleware.Principal(c), req)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.JSON(c, 202, out)
}

func (b *Broadcasts) listH(c *gin.Context) {
	p := httpx.Pagination(c)
	status := c.Query("status")
	if status != "" && !slices.Contains([]string{BroadcastQueued, BroadcastSending, BroadcastSent, BroadcastFailed}, status) {
		response.Error(c, apperr.ErrValidation.WithDetails("status tidak valid"))
		return
	}
	out, total, err := b.List(c.Request.Context(), status, p.PerPage, p.Offset())
	if err != nil {
		response.Error(c, apperr.Internal(err))
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (b *Broadcasts) getH(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := b.Get(c.Request.Context(), id)
	response.Result(c, out, err)
}
