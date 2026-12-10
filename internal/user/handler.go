package user

import (
	"github.com/gin-gonic/gin"

	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
)

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// Routes registers /me endpoints (authenticated) and /admin/users endpoints (admin group).
func (h *Handler) Routes(authed, admin *gin.RouterGroup) {
	me := authed.Group("/me")
	me.GET("", h.me)
	me.PATCH("", h.updateMe)
	me.PATCH("/traveller-profile", middleware.RequireRole(authn.RoleTraveller), h.updateTravellerProfile)
	me.GET("/export", h.export)
	me.POST("/delete", h.deleteAccount)

	read := middleware.AdminPerm(authn.PermUsersRead)
	write := middleware.AdminPerm(authn.PermUsersWrite, authn.PermAdminsManage)
	admin.GET("/users", read, h.adminList)
	admin.POST("/users", write, h.adminCreate)
	admin.GET("/users/:id", read, h.adminGet)
	admin.PATCH("/users/:id", write, h.adminUpdate)
	admin.PATCH("/users/:id/role", write, h.adminChangeRole)
	admin.PATCH("/users/:id/admin-roles", middleware.AdminPerm(authn.PermAdminsManage), h.adminSetAdminRoles)
}

func (h *Handler) me(c *gin.Context) {
	out, err := h.svc.Me(c.Request.Context(), middleware.Principal(c).UserID)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.OK(c, out)
}

func (h *Handler) updateMe(c *gin.Context) {
	var req UpdateMeRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.UpdateMe(c.Request.Context(), middleware.Principal(c).UserID, req)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.OK(c, out)
}

func (h *Handler) updateTravellerProfile(c *gin.Context) {
	var req UpdateTravellerProfileRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.UpdateTravellerProfile(c.Request.Context(), middleware.Principal(c).UserID, req)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.OK(c, out)
}

func (h *Handler) export(c *gin.Context) {
	out, err := h.svc.ExportData(c.Request.Context(), middleware.Principal(c).UserID)
	if err != nil {
		response.Error(c, err)
		return
	}
	c.Header("Content-Disposition", `attachment; filename="trevora-data-export.json"`)
	response.OK(c, out)
}

func (h *Handler) deleteAccount(c *gin.Context) {
	var req DeleteAccountRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	if err := h.svc.DeleteAccount(c.Request.Context(), middleware.Principal(c).UserID, req.Password); err != nil {
		response.Error(c, err)
		return
	}
	response.OK(c, gin.H{"deleted": true})
}

func (h *Handler) adminList(c *gin.Context) {
	p := httpx.Pagination(c)
	out, total, err := h.svc.AdminList(c.Request.Context(), ListFilter{
		Role: c.Query("role"), Status: c.Query("status"), Search: c.Query("search"), Limit: p.PerPage, Offset: p.Offset(),
	})
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) adminCreate(c *gin.Context) {
	var req AdminCreateUserRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminCreate(c.Request.Context(), middleware.Principal(c), req)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.Created(c, out)
}

func (h *Handler) adminGet(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Me(c.Request.Context(), id)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.OK(c, out)
}

func (h *Handler) adminUpdate(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req AdminUpdateUserRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminUpdate(c.Request.Context(), middleware.Principal(c), id, req)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.OK(c, out)
}

func (h *Handler) adminChangeRole(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req AdminChangeRoleRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminChangeRole(c.Request.Context(), middleware.Principal(c), id, req)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.OK(c, out)
}

func (h *Handler) adminSetAdminRoles(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req AdminSetAdminRolesRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminSetAdminRoles(c.Request.Context(), middleware.Principal(c), id, req.AdminRoles)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.OK(c, out)
}
