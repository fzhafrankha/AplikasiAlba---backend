package auth

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
)

type Handler struct {
	svc *Service
	rdb *redis.Client
}

func NewHandler(svc *Service, rdb *redis.Client) *Handler { return &Handler{svc: svc, rdb: rdb} }

func (h *Handler) Routes(public, authed *gin.RouterGroup) {
	// Per IP; generous because mobile carriers put many users behind one IP (CGNAT). Per-account
	// limits in the service do the real brute-force protection.
	strict := middleware.RateLimit(h.rdb, "auth", 30, time.Minute)
	a := public.Group("/auth", strict)
	a.POST("/register", h.register)
	a.POST("/login", h.login)
	a.POST("/mfa/setup", h.mfaSetup)
	a.POST("/mfa/verify", h.mfaVerify)
	a.POST("/mfa/email/send", h.mfaEmailSend)
	a.POST("/refresh", middleware.RateLimit(h.rdb, "auth-refresh", 30, time.Minute), h.refresh)
	a.POST("/forgot-password", h.forgotPassword)
	a.POST("/reset-password", h.resetPassword)

	me := authed.Group("/auth")
	me.POST("/logout", h.logout)
	me.POST("/logout-all", h.logoutAll)
	me.POST("/email/send-verification", strict, h.sendVerification)
	me.POST("/email/verify", strict, h.verifyEmail)
	me.POST("/change-password", strict, h.changePassword)

	backup := authed.Group("/me/mfa-email", middleware.RequireRole(authn.RoleAdmin))
	backup.GET("", h.backupEmail)
	backup.POST("", strict, h.setBackupEmail)
	backup.POST("/verify", strict, h.verifyBackupEmail)
}

func (h *Handler) register(c *gin.Context) {
	var req RegisterRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Register(c.Request.Context(), req)
	response.CreatedResult(c, out, err)
}

func (h *Handler) login(c *gin.Context) {
	var req LoginRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Login(c.Request.Context(), req)
	response.Result(c, out, err)
}

func (h *Handler) mfaSetup(c *gin.Context) {
	var req MFASetupRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.SetupMFA(c.Request.Context(), req)
	response.Result(c, out, err)
}

func (h *Handler) mfaVerify(c *gin.Context) {
	var req MFAVerifyRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.VerifyMFA(c.Request.Context(), req)
	response.Result(c, out, err)
}

func (h *Handler) mfaEmailSend(c *gin.Context) {
	var req MFASetupRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.SendMFAEmail(c.Request.Context(), req)
	response.Result(c, out, err)
}

func (h *Handler) backupEmail(c *gin.Context) {
	out, err := h.svc.BackupEmail(c.Request.Context(), middleware.Principal(c).UserID)
	response.Result(c, out, err)
}

func (h *Handler) setBackupEmail(c *gin.Context) {
	var req SetBackupEmailRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	err := h.svc.SetBackupEmail(c.Request.Context(), middleware.Principal(c).UserID, req)
	response.Result(c, gin.H{"sent": true}, err)
}

func (h *Handler) verifyBackupEmail(c *gin.Context) {
	var req VerifyEmailRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	err := h.svc.VerifyBackupEmail(c.Request.Context(), middleware.Principal(c).UserID, req.Code)
	response.Result(c, gin.H{"verified": true}, err)
}

func (h *Handler) refresh(c *gin.Context) {
	var req RefreshRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Refresh(c.Request.Context(), req.RefreshToken)
	response.Result(c, out, err)
}

func (h *Handler) forgotPassword(c *gin.Context) {
	var req ForgotPasswordRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	err := h.svc.ForgotPassword(c.Request.Context(), req.Email)
	response.Result(c, gin.H{"message": "Jika email terdaftar, kode reset password telah dikirim."}, err)
}

func (h *Handler) resetPassword(c *gin.Context) {
	var req ResetPasswordRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	err := h.svc.ResetPassword(c.Request.Context(), req)
	response.Result(c, gin.H{"reset": true}, err)
}

func (h *Handler) logout(c *gin.Context) {
	var req RefreshRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	err := h.svc.Logout(c.Request.Context(), middleware.Principal(c).UserID, req.RefreshToken)
	response.Result(c, gin.H{"logged_out": true}, err)
}

func (h *Handler) logoutAll(c *gin.Context) {
	err := h.svc.LogoutAll(c.Request.Context(), middleware.Principal(c).UserID)
	response.Result(c, gin.H{"logged_out": true}, err)
}

func (h *Handler) sendVerification(c *gin.Context) {
	err := h.svc.SendEmailVerification(c.Request.Context(), middleware.Principal(c).UserID)
	response.Result(c, gin.H{"sent": true}, err)
}

func (h *Handler) verifyEmail(c *gin.Context) {
	var req VerifyEmailRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	err := h.svc.VerifyEmail(c.Request.Context(), middleware.Principal(c).UserID, req.Code)
	response.Result(c, gin.H{"email_verified": true}, err)
}

func (h *Handler) changePassword(c *gin.Context) {
	var req ChangePasswordRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	err := h.svc.ChangePassword(c.Request.Context(), middleware.Principal(c).UserID, req)
	response.Result(c, gin.H{"changed": true}, err)
}
