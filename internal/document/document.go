// Package document implements the document checker (product.md §18). Documents are private to
// their owner; every access is ownership-checked, never protected by id secrecy alone.
package document

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/notification"
	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
	"github.com/zhafran/trevora-backend/internal/platform/types"
	"github.com/zhafran/trevora-backend/internal/trip"
	"github.com/zhafran/trevora-backend/internal/upload"
	"github.com/zhafran/trevora-backend/internal/user"
	"github.com/zhafran/trevora-backend/internal/visa"
)

const OCRDisclaimer = "Hasil pembacaan otomatis bersifat bantuan administratif, bukan keputusan final keabsahan dokumen."

var ErrDocumentNotFound = apperr.NotFound("DOCUMENT_NOT_FOUND", "Dokumen tidak ditemukan.")

// defaultChecklist is used when no official visa data exists for the route; it is labelled as such.
var defaultChecklist = []string{"passport", "flight_ticket", "hotel_booking", "travel_insurance"}

type Document struct {
	ID               string `gorm:"primaryKey"`
	TravellerID      string
	TripID           *string
	Type             string
	FileKey          string
	ContentType      *string
	Status           string
	VerifiedBy       *string
	VerifiedAt       *time.Time
	RejectionReason  *string
	OCRExtractedData types.JSON[map[string]any] `gorm:"column:ocr_extracted_data"`
	OCRConfidence    *decimal.Decimal           `gorm:"column:ocr_confidence"`
	OCRAnalyzedAt    *time.Time                 `gorm:"column:ocr_analyzed_at"`
	CreatedAt        time.Time
	UpdatedAt        time.Time
	DeletedAt        gorm.DeletedAt
}

type OCRResult struct {
	Fields     map[string]any
	Confidence float64
	// TypeMatches is the model's opinion whether the image is the declared document type.
	TypeMatches bool
}

// Analyzer is implemented by the AI module (vision model, images only).
type Analyzer interface {
	AnalyzeDocument(ctx context.Context, fileURL, contentType, docType string) (*OCRResult, error)
}

type Service struct {
	db       *gorm.DB
	rdb      *redis.Client
	uploads  *upload.Service
	trips    *trip.Service
	visa     *visa.Service
	users    *user.Service
	notify   *notification.Service
	audit    *audit.Logger
	analyzer Analyzer
}

func NewService(db *gorm.DB, rdb *redis.Client, uploads *upload.Service, trips *trip.Service, v *visa.Service, users *user.Service,
	notify *notification.Service, audit *audit.Logger) *Service {
	return &Service{db: db, rdb: rdb, uploads: uploads, trips: trips, visa: v, users: users, notify: notify, audit: audit}
}

func (s *Service) SetAnalyzer(a Analyzer) { s.analyzer = a }

func (s *Service) conn(ctx context.Context) *gorm.DB { return database.Conn(ctx, s.db) }

type View struct {
	ID               string           `json:"id"`
	TripID           *string          `json:"trip_id"`
	Type             string           `json:"type"`
	ContentType      *string          `json:"content_type"`
	Status           string           `json:"status"`
	VerifiedBy       *string          `json:"verified_by"`
	VerifiedAt       *time.Time       `json:"verified_at"`
	RejectionReason  *string          `json:"rejection_reason"`
	OCRExtractedData map[string]any   `json:"ocr_extracted_data"`
	OCRConfidence    *decimal.Decimal `json:"ocr_confidence"`
	FileURL          string           `json:"file_url,omitempty"`
	CreatedAt        time.Time        `json:"created_at"`
	Disclaimer       string           `json:"disclaimer,omitempty"`
}

func toView(d *Document) View {
	v := View{ID: d.ID, TripID: d.TripID, Type: d.Type, ContentType: d.ContentType, Status: d.Status, VerifiedBy: d.VerifiedBy,
		VerifiedAt: d.VerifiedAt, RejectionReason: d.RejectionReason, OCRExtractedData: d.OCRExtractedData.V, OCRConfidence: d.OCRConfidence,
		CreatedAt: d.CreatedAt}
	if d.OCRAnalyzedAt != nil {
		v.Disclaimer = OCRDisclaimer
	}
	return v
}

func (s *Service) owned(ctx context.Context, travellerID, id string) (*Document, error) {
	var d Document
	// Ownership is part of the query: another user's id is indistinguishable from a missing one.
	err := s.conn(ctx).First(&d, "id = ? AND traveller_id = ?", id, travellerID).Error
	if database.IsNotFound(err) {
		return nil, ErrDocumentNotFound
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return &d, nil
}

// ---- requirements & checklist ----

type RequirementsRequest struct {
	DestinationCountryID string `json:"destination_country_id" binding:"required,uuid"`
	NationalityCountryID string `json:"nationality_country_id" binding:"omitempty,uuid"`
	TravelPurpose        string `json:"travel_purpose" binding:"omitempty,oneof=tourism business study work transit family"`
}

type Requirements struct {
	Required     []string `json:"required"`
	Source       string   `json:"source"` // official_visa_data | default_checklist
	VisaRequired *bool    `json:"visa_required"`
	Message      string   `json:"message,omitempty"`
}

func (s *Service) requirements(ctx context.Context, dest, nat, purpose string) (*Requirements, error) {
	docs, visaReq, ok, err := s.visa.RequiredDocuments(ctx, dest, nat, purpose)
	if err != nil {
		return nil, err
	}
	if !ok {
		return &Requirements{Required: append([]string(nil), defaultChecklist...), Source: "default_checklist",
			Message: visa.ErrVisaNotAvailable.Message}, nil
	}
	req := append([]string(nil), docs...)
	if !slices.Contains(req, "passport") {
		req = append([]string{"passport"}, req...)
	}
	if visaReq && !slices.Contains(req, "visa") {
		req = append(req, "visa")
	}
	return &Requirements{Required: req, Source: "official_visa_data", VisaRequired: &visaReq}, nil
}

func (s *Service) CheckRequirements(ctx context.Context, travellerID string, req RequirementsRequest) (*Requirements, error) {
	nat := req.NationalityCountryID
	if nat == "" {
		var err error
		if nat, err = s.users.NationalityID(ctx, travellerID); err != nil {
			return nil, err
		}
	}
	return s.requirements(ctx, req.DestinationCountryID, nat, req.TravelPurpose)
}

type ChecklistItem struct {
	Type       string  `json:"type"`
	Complete   bool    `json:"complete"`
	Status     string  `json:"status"` // missing | uploaded | verified | rejected
	DocumentID *string `json:"document_id"`
}

type Checklist struct {
	TripID         string          `json:"trip_id"`
	Required       []string        `json:"required"`
	Uploaded       []string        `json:"uploaded"`
	Items          []ChecklistItem `json:"items"`
	CompletedCount int             `json:"completed_count"`
	TotalCount     int             `json:"total_count"`
	Source         string          `json:"source"`
	VisaRequired   *bool           `json:"visa_required"`
}

// TripChecklist counts a required type as complete when an uploaded or verified document exists,
// attached to the trip or general (trip_id NULL, e.g. a passport). Rejected ones do not count.
func (s *Service) TripChecklist(ctx context.Context, travellerID, tripID string) (*Checklist, error) {
	t, err := s.trips.Owned(ctx, travellerID, tripID)
	if err != nil {
		return nil, err
	}
	nat, err := s.users.NationalityID(ctx, travellerID)
	if err != nil {
		return nil, err
	}
	reqs, err := s.requirements(ctx, t.CountryID, nat, t.TravelPurpose)
	if err != nil {
		return nil, err
	}
	var docs []Document
	if err := s.conn(ctx).Where("traveller_id = ? AND (trip_id = ? OR trip_id IS NULL)", travellerID, tripID).
		Order("created_at DESC").Find(&docs).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	best := map[string]*Document{}
	rank := map[string]int{"verified": 3, "uploaded": 2, "rejected": 1}
	for i := range docs {
		d := &docs[i]
		if cur, ok := best[d.Type]; !ok || rank[d.Status] > rank[cur.Status] {
			best[d.Type] = d
		}
	}
	out := &Checklist{TripID: tripID, Required: reqs.Required, Uploaded: []string{}, Items: []ChecklistItem{},
		TotalCount: len(reqs.Required), Source: reqs.Source, VisaRequired: reqs.VisaRequired}
	for _, typ := range reqs.Required {
		it := ChecklistItem{Type: typ, Status: "missing"}
		if d, ok := best[typ]; ok {
			it.Status, it.DocumentID = d.Status, &d.ID
			it.Complete = d.Status != "rejected"
		}
		if it.Complete {
			out.CompletedCount++
			out.Uploaded = append(out.Uploaded, typ)
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

// ---- CRUD ----

type CreateRequest struct {
	Type    string `json:"type" binding:"required,oneof=passport visa flight_ticket hotel_booking travel_insurance identity_card photo bank_statement other"`
	FileKey string `json:"file_key" binding:"required,max=512"`
	TripID  string `json:"trip_id" binding:"omitempty,uuid"`
}

func (s *Service) Create(ctx context.Context, travellerID string, req CreateRequest) (*View, error) {
	if req.TripID != "" {
		if _, err := s.trips.Owned(ctx, travellerID, req.TripID); err != nil {
			return nil, err
		}
	}
	obj, err := s.uploads.Verify(ctx, travellerID, upload.PurposeDocument, req.FileKey)
	if err != nil {
		return nil, err
	}
	d := &Document{ID: uuid.NewString(), TravellerID: travellerID, Type: req.Type, FileKey: obj.Key, ContentType: &obj.ContentType, Status: "uploaded"}
	if req.TripID != "" {
		d.TripID = &req.TripID
	}
	if err := s.conn(ctx).Create(d).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	v := toView(d)
	return &v, nil
}

func (s *Service) List(ctx context.Context, travellerID, tripID, typ string) ([]View, error) {
	q := s.conn(ctx).Where("traveller_id = ?", travellerID)
	if tripID != "" {
		q = q.Where("trip_id = ? OR trip_id IS NULL", tripID)
	}
	if typ != "" {
		q = q.Where("type = ?", typ)
	}
	var list []Document
	if err := q.Order("created_at DESC").Limit(200).Find(&list).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]View, len(list))
	for i := range list {
		out[i] = toView(&list[i])
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, travellerID, id string) (*View, error) {
	d, err := s.owned(ctx, travellerID, id)
	if err != nil {
		return nil, err
	}
	v := toView(d)
	if v.FileURL, err = s.uploads.SignedURL(ctx, d.FileKey); err != nil {
		return nil, apperr.Upstream("STORAGE_UNAVAILABLE", err)
	}
	return &v, nil
}

type UpdateRequest struct {
	// Confirmed is the traveller's own "this data is correct" confirmation; it never overrides an
	// admin rejection.
	Confirmed        *bool           `json:"confirmed"`
	TripID           *string         `json:"trip_id" binding:"omitempty,uuid"`
	OCRExtractedData *map[string]any `json:"ocr_extracted_data"`
}

func (s *Service) Update(ctx context.Context, travellerID, id string, req UpdateRequest) (*View, error) {
	d, err := s.owned(ctx, travellerID, id)
	if err != nil {
		return nil, err
	}
	f := map[string]any{}
	if req.TripID != nil {
		if _, err := s.trips.Owned(ctx, travellerID, *req.TripID); err != nil {
			return nil, err
		}
		f["trip_id"] = *req.TripID
	}
	if req.OCRExtractedData != nil {
		f["ocr_extracted_data"] = types.NewJSON(*req.OCRExtractedData)
	}
	if req.Confirmed != nil && *req.Confirmed {
		if d.Status == "rejected" {
			return nil, apperr.Unprocessable("DOCUMENT_REJECTED", "Dokumen ditolak admin. Unggah ulang dokumen yang benar.")
		}
		if d.VerifiedBy == nil || *d.VerifiedBy != "admin" {
			f["status"], f["verified_by"], f["verified_at"] = "verified", "traveller", time.Now().UTC()
		}
	}
	if len(f) > 0 {
		if err := s.conn(ctx).Model(&Document{}).Where("id = ?", id).Updates(f).Error; err != nil {
			return nil, apperr.Internal(err)
		}
	}
	d, err = s.owned(ctx, travellerID, id)
	if err != nil {
		return nil, err
	}
	v := toView(d)
	return &v, nil
}

func (s *Service) Delete(ctx context.Context, travellerID, id string) error {
	d, err := s.owned(ctx, travellerID, id)
	if err != nil {
		return err
	}
	if err := s.conn(ctx).Delete(&Document{}, "id = ?", d.ID).Error; err != nil {
		return apperr.Internal(err)
	}
	if err := s.uploads.Delete(ctx, d.FileKey); err != nil {
		logger.From(ctx).Warn("delete document object failed", "document_id", d.ID, "err", err)
	}
	return nil
}

type AnalyzeResponse struct {
	Document               View           `json:"document"`
	OCRExtractedData       map[string]any `json:"ocr_extracted_data"`
	OCRConfidence          float64        `json:"ocr_confidence"`
	TypeMatches            bool           `json:"type_matches"`
	SuggestedProfileUpdate map[string]any `json:"suggested_profile_update,omitempty"`
	Disclaimer             string         `json:"disclaimer"`
}

// Analyze runs OCR. The status never changes because of OCR: it only pre-fills data (docs/00 #3).
func (s *Service) Analyze(ctx context.Context, travellerID, id string) (*AnalyzeResponse, error) {
	if s.analyzer == nil {
		return nil, apperr.New(503, "OCR_UNAVAILABLE", "Fitur pembacaan dokumen belum tersedia.")
	}
	d, err := s.owned(ctx, travellerID, id)
	if err != nil {
		return nil, err
	}
	// OpenAI-compatible providers broadly accept images only; PDFs stay valid for the checklist.
	if !strings.HasPrefix(types.Deref(d.ContentType), "image/") {
		return nil, apperr.Unprocessable("OCR_UNSUPPORTED_FILE", "Analisis otomatis hanya untuk gambar (JPG, PNG, WebP).")
	}
	url, err := s.uploads.SignedURL(ctx, d.FileKey)
	if err != nil {
		return nil, apperr.Upstream("STORAGE_UNAVAILABLE", err)
	}
	res, err := s.analyzer.AnalyzeDocument(ctx, url, types.Deref(d.ContentType), d.Type)
	if err != nil {
		return nil, err
	}
	conf := decimal.NewFromFloat(res.Confidence).Round(3)
	now := time.Now().UTC()
	if err := s.conn(ctx).Model(&Document{}).Where("id = ?", d.ID).Updates(map[string]any{
		"ocr_extracted_data": types.NewJSON(res.Fields), "ocr_confidence": conf, "ocr_analyzed_at": now,
	}).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	d.OCRExtractedData, d.OCRConfidence, d.OCRAnalyzedAt = types.NewJSON(res.Fields), &conf, &now
	out := &AnalyzeResponse{Document: toView(d), OCRExtractedData: res.Fields, OCRConfidence: res.Confidence, TypeMatches: res.TypeMatches, Disclaimer: OCRDisclaimer}
	if d.Type == "passport" {
		sug := map[string]any{}
		for _, k := range []string{"passport_number", "expiration_date", "nationality"} {
			if v, ok := res.Fields[k]; ok && v != nil && v != "" {
				sug[k] = v
			}
		}
		if len(sug) > 0 {
			out.SuggestedProfileUpdate = sug
		}
	}
	return out, nil
}

// ---- admin review ----

type AdminReviewRequest struct {
	Status string `json:"status" binding:"required,oneof=verified rejected"`
	Reason string `json:"reason" binding:"required_if=Status rejected,max=255"`
}

func (s *Service) AdminList(ctx context.Context, status, travellerID string, limit, offset int) ([]View, int64, error) {
	q := s.conn(ctx).Model(&Document{})
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if travellerID != "" {
		q = q.Where("traveller_id = ?", travellerID)
	}
	var total int64
	q.Count(&total)
	var list []Document
	if err := q.Order("created_at DESC").Limit(limit).Offset(offset).Find(&list).Error; err != nil {
		return nil, 0, apperr.Internal(err)
	}
	out := make([]View, len(list))
	for i := range list {
		out[i] = toView(&list[i])
	}
	return out, total, nil
}

func (s *Service) AdminGet(ctx context.Context, adminID, id string) (*View, error) {
	var d Document
	if err := s.conn(ctx).First(&d, "id = ?", id).Error; err != nil {
		if database.IsNotFound(err) {
			return nil, ErrDocumentNotFound
		}
		return nil, apperr.Internal(err)
	}
	v := toView(&d)
	url, err := s.uploads.SignedURL(ctx, d.FileKey)
	if err != nil {
		return nil, apperr.Upstream("STORAGE_UNAVAILABLE", err)
	}
	v.FileURL = url
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.view_document", TargetType: "document", TargetID: id})
	return &v, nil
}

func (s *Service) AdminReview(ctx context.Context, adminID, id string, req AdminReviewRequest) (*View, error) {
	var d Document
	if err := s.conn(ctx).First(&d, "id = ?", id).Error; err != nil {
		if database.IsNotFound(err) {
			return nil, ErrDocumentNotFound
		}
		return nil, apperr.Internal(err)
	}
	f := map[string]any{"status": req.Status, "verified_by": "admin", "verified_at": time.Now().UTC(), "rejection_reason": nil}
	if req.Status == "rejected" {
		f["rejection_reason"] = req.Reason
	}
	if err := s.conn(ctx).Model(&Document{}).Where("id = ?", id).Updates(f).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.review_document", TargetType: "document", TargetID: id, Metadata: map[string]any{"status": req.Status}})
	if req.Status == "rejected" {
		s.notify.Send(ctx, d.TravellerID, notification.Message{Type: notification.TypeDocumentReminder, Title: "Dokumen perlu diunggah ulang",
			Body: fmt.Sprintf("Dokumen %s ditolak: %s", d.Type, req.Reason), Data: map[string]string{"document_id": id}})
	}
	return s.AdminGet(ctx, adminID, id)
}

// ---- jobs ----

// SendReminders notifies travellers whose trip starts within 14 days and whose checklist is incomplete.
func (s *Service) SendReminders(ctx context.Context) error {
	today := types.NewDate(time.Now().UTC())
	list, err := s.trips.TripsStartingWithin(ctx, today, today.AddDays(14))
	if err != nil {
		return err
	}
	y, w := time.Now().UTC().ISOWeek()
	for _, t := range list {
		cl, err := s.TripChecklist(ctx, t.TravellerID, t.ID)
		if err != nil || cl.CompletedCount >= cl.TotalCount {
			continue
		}
		s.notify.Send(ctx, t.TravellerID, notification.Message{Type: notification.TypeDocumentReminder, Title: "Dokumen perjalanan belum lengkap",
			Body: fmt.Sprintf("%s: %d/%d dokumen lengkap. Lengkapi sebelum berangkat.", t.Title, cl.CompletedCount, cl.TotalCount),
			Data: map[string]string{"trip_id": t.ID}, DedupeKey: fmt.Sprintf("doc_reminder:%s:%d-%02d", t.ID, y, w)})
	}
	return nil
}

// ---- user.AccountParticipant ----

func (s *Service) ExportUserData(ctx context.Context, userID string) (map[string]any, error) {
	list, err := s.List(ctx, userID, "", "")
	if err != nil {
		return nil, err
	}
	return map[string]any{"documents": list}, nil
}

func (s *Service) CanDeleteUser(context.Context, string) error { return nil }

func (s *Service) AnonymizeUser(ctx context.Context, userID string) error {
	var list []Document
	if err := s.conn(ctx).Unscoped().Where("traveller_id = ?", userID).Find(&list).Error; err != nil {
		return err
	}
	for _, d := range list {
		_ = s.uploads.Delete(ctx, d.FileKey)
	}
	return s.conn(ctx).Unscoped().Where("traveller_id = ?", userID).Delete(&Document{}).Error
}

// ---- HTTP ----

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) Routes(authed, admin *gin.RouterGroup) {
	t := middleware.RequireRole(authn.RoleTraveller)
	authed.POST("/documents/check-requirements", t, h.checkRequirements)
	authed.POST("/documents", t, h.create)
	authed.GET("/documents", t, h.list)
	authed.GET("/documents/:id", t, h.get)
	authed.PATCH("/documents/:id", t, h.update)
	authed.DELETE("/documents/:id", t, h.delete)
	authed.POST("/documents/:id/analyze", t, middleware.RateLimit(h.svc.rdb, "ocr", 20, time.Hour), h.analyze)
	authed.GET("/trips/:id/documents/checklist", t, h.checklist)

	read := middleware.AdminPerm(authn.PermDocumentsRead)
	admin.GET("/documents", read, h.adminList)
	admin.GET("/documents/:id", read, h.adminGet)
	admin.PATCH("/documents/:id/review", middleware.AdminPerm(authn.PermDocumentsReview), h.adminReview)
}

func uid(c *gin.Context) string { return middleware.Principal(c).UserID }

func (h *Handler) checkRequirements(c *gin.Context) {
	var req RequirementsRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.CheckRequirements(c.Request.Context(), uid(c), req)
	response.Result(c, out, err)
}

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
	out, err := h.svc.List(c.Request.Context(), uid(c), c.Query("trip_id"), c.Query("type"))
	response.Result(c, out, err)
}

func (h *Handler) idCall(c *gin.Context, fn func(id string) (any, error)) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := fn(id)
	response.Result(c, out, err)
}

func (h *Handler) get(c *gin.Context) {
	h.idCall(c, func(id string) (any, error) { return h.svc.Get(c.Request.Context(), uid(c), id) })
}

func (h *Handler) update(c *gin.Context) {
	var req UpdateRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	h.idCall(c, func(id string) (any, error) { return h.svc.Update(c.Request.Context(), uid(c), id, req) })
}

func (h *Handler) delete(c *gin.Context) {
	h.idCall(c, func(id string) (any, error) {
		return gin.H{"deleted": true}, h.svc.Delete(c.Request.Context(), uid(c), id)
	})
}

func (h *Handler) analyze(c *gin.Context) {
	h.idCall(c, func(id string) (any, error) { return h.svc.Analyze(c.Request.Context(), uid(c), id) })
}

func (h *Handler) checklist(c *gin.Context) {
	h.idCall(c, func(id string) (any, error) { return h.svc.TripChecklist(c.Request.Context(), uid(c), id) })
}

func (h *Handler) adminList(c *gin.Context) {
	p := httpx.Pagination(c)
	out, total, err := h.svc.AdminList(c.Request.Context(), c.Query("status"), c.Query("traveller_id"), p.PerPage, p.Offset())
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) adminGet(c *gin.Context) {
	h.idCall(c, func(id string) (any, error) { return h.svc.AdminGet(c.Request.Context(), uid(c), id) })
}

func (h *Handler) adminReview(c *gin.Context) {
	var req AdminReviewRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	h.idCall(c, func(id string) (any, error) { return h.svc.AdminReview(c.Request.Context(), uid(c), id, req) })
}
