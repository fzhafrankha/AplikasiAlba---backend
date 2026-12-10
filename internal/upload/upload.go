// Package upload issues presigned upload URLs and verifies that an uploaded object key belongs to
// the caller before another module stores it.
package upload

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
	"github.com/zhafran/trevora-backend/internal/platform/storage"
)

type Purpose string

const (
	PurposeProfilePhoto   Purpose = "profile_photo"
	PurposeDocument       Purpose = "document"
	PurposeGuideKYC       Purpose = "guide_kyc"
	PurposeChatAttachment Purpose = "chat_attachment"
	PurposeCatalogPhoto   Purpose = "catalog_photo"
	PurposePaymentProof   Purpose = "payment_proof"
	PurposeRefundProof    Purpose = "refund_proof"
)

type rule struct {
	prefix  string
	public  bool
	maxSize int64
	types   map[string]string // content type -> extension
	roles   []string
	// adminPerm is the permission an admin needs for this purpose (empty = any admin in roles).
	adminPerm authn.Permission
}

var (
	imageTypes = map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp"}
	docTypes   = map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp", "application/pdf": "pdf"}
	all        = []string{authn.RoleTraveller, authn.RoleTourGuide, authn.RoleAdmin}
)

var rules = map[Purpose]rule{
	PurposeProfilePhoto:   {prefix: "public/profile-photos", public: true, maxSize: 5 << 20, types: imageTypes, roles: all},
	PurposeDocument:       {prefix: "private/documents", maxSize: 10 << 20, types: docTypes, roles: []string{authn.RoleTraveller}},
	PurposeGuideKYC:       {prefix: "private/guide-kyc", maxSize: 10 << 20, types: docTypes, roles: []string{authn.RoleTourGuide}},
	PurposeChatAttachment: {prefix: "private/chat", maxSize: 10 << 20, types: docTypes, roles: all, adminPerm: authn.PermSupportChat},
	PurposeCatalogPhoto:   {prefix: "public/catalog", public: true, maxSize: 5 << 20, types: imageTypes, roles: []string{authn.RoleAdmin}, adminPerm: authn.PermCatalogWrite},
	PurposePaymentProof:   {prefix: "private/payment-proofs", maxSize: 10 << 20, types: docTypes, roles: []string{authn.RoleTraveller}},
	PurposeRefundProof:    {prefix: "private/refund-proofs", maxSize: 10 << 20, types: docTypes, roles: []string{authn.RoleAdmin}, adminPerm: authn.PermRefundsWrite},
}

type Service struct{ store storage.Storage }

func NewService(store storage.Storage) *Service { return &Service{store: store} }

type PresignRequest struct {
	Purpose     Purpose `json:"purpose" binding:"required,oneof=profile_photo document guide_kyc chat_attachment catalog_photo payment_proof refund_proof"`
	ContentType string  `json:"content_type" binding:"required"`
	SizeBytes   int64   `json:"size_bytes" binding:"required,min=1"`
}

type PresignResponse struct {
	FileKey   string            `json:"file_key"`
	UploadURL string            `json:"upload_url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	ExpiresAt time.Time         `json:"expires_at"`
}

const presignTTL = 10 * time.Minute

func (s *Service) Presign(ctx context.Context, p authn.Principal, req PresignRequest) (*PresignResponse, error) {
	r, ok := rules[req.Purpose]
	if !ok || !p.Is(r.roles...) || (p.Role == authn.RoleAdmin && r.adminPerm != "" && !p.Can(r.adminPerm)) {
		return nil, apperr.ErrForbidden
	}
	ext, ok := r.types[req.ContentType]
	if !ok {
		return nil, apperr.Unprocessable("UNSUPPORTED_FILE_TYPE", "Tipe file tidak didukung.")
	}
	if req.SizeBytes > r.maxSize {
		return nil, apperr.Unprocessable("FILE_TOO_LARGE", fmt.Sprintf("Ukuran file maksimal %d MB.", r.maxSize>>20))
	}
	// Keys embed the owner id; Verify relies on this to stop users attaching someone else's upload.
	key := fmt.Sprintf("%s/%s/%s.%s", r.prefix, p.UserID, uuid.NewString(), ext)
	url, err := s.store.PresignPut(ctx, key, req.ContentType, req.SizeBytes, presignTTL)
	if err != nil {
		return nil, apperr.Upstream("STORAGE_UNAVAILABLE", err)
	}
	return &PresignResponse{
		FileKey: key, UploadURL: url, Method: "PUT",
		Headers:   map[string]string{"Content-Type": req.ContentType, "Content-Length": fmt.Sprint(req.SizeBytes)},
		ExpiresAt: time.Now().UTC().Add(presignTTL),
	}, nil
}

type Object struct {
	Key         string
	ContentType string
	Size        int64
}

// Verify checks that key was issued to ownerID for purpose and that the upload finished.
func (s *Service) Verify(ctx context.Context, ownerID string, purpose Purpose, key string) (*Object, error) {
	r := rules[purpose]
	if !strings.HasPrefix(key, r.prefix+"/"+ownerID+"/") || strings.Contains(key, "..") {
		return nil, apperr.Unprocessable("INVALID_FILE_KEY", "File tidak valid untuk pengguna ini.")
	}
	info, err := s.store.Head(ctx, key)
	if errors.Is(err, storage.ErrObjectNotFound) {
		return nil, apperr.Unprocessable("FILE_NOT_UPLOADED", "File belum selesai diunggah.")
	}
	if err != nil {
		return nil, apperr.Upstream("STORAGE_UNAVAILABLE", err)
	}
	if info.Size > r.maxSize {
		_ = s.store.Delete(ctx, key)
		return nil, apperr.Unprocessable("FILE_TOO_LARGE", "Ukuran file melebihi batas.")
	}
	if _, ok := r.types[info.ContentType]; !ok {
		_ = s.store.Delete(ctx, key)
		return nil, apperr.Unprocessable("UNSUPPORTED_FILE_TYPE", "Tipe file tidak didukung.")
	}
	return &Object{Key: key, ContentType: info.ContentType, Size: info.Size}, nil
}

// SignedURL returns a short-lived read URL. Callers must have done their own ownership check.
func (s *Service) SignedURL(ctx context.Context, key string) (string, error) {
	if key == "" {
		return "", nil
	}
	return s.store.PresignGet(ctx, key, 10*time.Minute)
}

func (s *Service) PublicURL(key string) string { return s.store.PublicURL(key) }

func (s *Service) Delete(ctx context.Context, key string) error { return s.store.Delete(ctx, key) }

func (s *Service) Register(rg *gin.RouterGroup) {
	rg.POST("/uploads/presign", func(c *gin.Context) {
		var req PresignRequest
		if err := httpx.BindJSON(c, &req); err != nil {
			response.Error(c, err)
			return
		}
		out, err := s.Presign(c.Request.Context(), middleware.Principal(c), req)
		if err != nil {
			response.Error(c, err)
			return
		}
		response.Created(c, out)
	})
}
