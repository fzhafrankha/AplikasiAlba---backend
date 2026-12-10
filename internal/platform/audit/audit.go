// Package audit records security-relevant and admin actions into audit_logs.
package audit

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
	"github.com/zhafran/trevora-backend/internal/platform/reqctx"
)

type Log struct {
	ID          string          `gorm:"primaryKey" json:"id"`
	ActorUserID *string         `json:"actor_user_id"`
	Action      string          `json:"action"`
	TargetType  *string         `json:"target_type"`
	TargetID    *string         `json:"target_id"`
	Metadata    json.RawMessage `gorm:"type:json" json:"metadata"`
	IP          *string         `json:"ip"`
	RequestID   *string         `json:"request_id"`
	CreatedAt   time.Time       `json:"created_at"`
}

func (Log) TableName() string { return "audit_logs" }

type Logger struct{ db *gorm.DB }

func New(db *gorm.DB) *Logger { return &Logger{db: db} }

type Entry struct {
	ActorID    string
	Action     string
	TargetType string
	TargetID   string
	Metadata   map[string]any
}

func strp(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Record writes an audit entry, joining the caller's transaction if any. Failures are logged, not
// returned: losing an audit row must not roll back a refund or a role change already made.
func (l *Logger) Record(ctx context.Context, e Entry) {
	meta := reqctx.From(ctx)
	var raw json.RawMessage
	if e.Metadata != nil {
		raw, _ = json.Marshal(e.Metadata)
	}
	row := Log{
		ID:          uuid.NewString(),
		ActorUserID: strp(e.ActorID),
		Action:      e.Action,
		TargetType:  strp(e.TargetType),
		TargetID:    strp(e.TargetID),
		Metadata:    raw,
		IP:          strp(meta.IP),
		RequestID:   strp(meta.RequestID),
		CreatedAt:   time.Now().UTC(),
	}
	if err := database.Conn(ctx, l.db).Create(&row).Error; err != nil {
		logger.From(ctx).Error("audit log write failed", "action", e.Action, "err", err)
	}
}

type Filter struct {
	ActorUserID string
	Action      string
	From, To    *time.Time
	Limit       int
	Offset      int
}

func (l *Logger) List(ctx context.Context, f Filter) ([]Log, int64, error) {
	q := database.Conn(ctx, l.db).Model(&Log{})
	if f.ActorUserID != "" {
		q = q.Where("actor_user_id = ?", f.ActorUserID)
	}
	if f.Action != "" {
		q = q.Where("action = ?", f.Action)
	}
	if f.From != nil {
		q = q.Where("created_at >= ?", *f.From)
	}
	if f.To != nil {
		q = q.Where("created_at < ?", *f.To)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []Log
	err := q.Order("created_at DESC").Limit(f.Limit).Offset(f.Offset).Find(&out).Error
	return out, total, err
}
