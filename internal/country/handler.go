package country

import (
	"context"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
)

type Handler struct {
	svc *Service
	// Nationality resolves the traveller's nationality for the visa summary on country detail.
	Nationality func(ctx context.Context, userID string) (string, error)
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) Routes(authed, admin *gin.RouterGroup) {
	authed.GET("/countries", h.listCountries)
	authed.GET("/countries/:id", h.getCountry)
	authed.GET("/countries/:id/destinations", h.countryDestinations)
	authed.GET("/destinations", h.searchDestinations)
	authed.GET("/destinations/search", h.searchDestinations)
	authed.GET("/destinations/:id", h.getDestination)
	authed.GET("/destinations/:id/tourist-places", h.listPlaces)
	authed.GET("/tourist-places/:id", h.getPlace)

	admin = admin.Group("", middleware.AdminPerm(authn.PermCatalogWrite))
	admin.POST("/countries", h.adminCreateCountry)
	admin.PATCH("/countries/:id", h.adminUpdateCountry)
	admin.POST("/destinations", h.adminCreateDestination)
	admin.PATCH("/destinations/:id", h.adminUpdateDestination)
	admin.DELETE("/destinations/:id", h.adminDeleteDestination)
	admin.POST("/tourist-places", h.adminCreatePlace)
	admin.PATCH("/tourist-places/:id", h.adminUpdatePlace)
	admin.DELETE("/tourist-places/:id", h.adminDeletePlace)
	admin.PUT("/tourist-places/:id/crowd-patterns", h.adminSetCrowd)
}

func point(c *gin.Context) *Point {
	lat, err1 := strconv.ParseFloat(c.Query("lat"), 64)
	lng, err2 := strconv.ParseFloat(c.Query("lng"), 64)
	if err1 != nil || err2 != nil || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return nil
	}
	return &Point{Lat: lat, Lng: lng}
}

func (h *Handler) listCountries(c *gin.Context) {
	out, err := h.svc.ListCountries(c.Request.Context(), c.Query("search"))
	response.Result(c, out, err)
}

func (h *Handler) getCountry(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	nat := c.Query("nationality_country_id")
	if p := middleware.Principal(c); nat == "" && p.Role == authn.RoleTraveller && h.Nationality != nil {
		nat, _ = h.Nationality(c.Request.Context(), p.UserID)
	}
	out, err := h.svc.GetCountry(c.Request.Context(), id, nat)
	response.Result(c, out, err)
}

func (h *Handler) countryDestinations(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	h.destinations(c, DestinationFilter{CountryID: id, Search: c.Query("search")})
}

func (h *Handler) searchDestinations(c *gin.Context) {
	q := c.Query("q")
	if q == "" {
		q = c.Query("search")
	}
	var interests []string
	for _, i := range strings.Split(c.Query("interests"), ",") {
		if i = strings.TrimSpace(strings.ToLower(i)); i != "" && len(i) <= 30 {
			interests = append(interests, i)
		}
	}
	h.destinations(c, DestinationFilter{CountryID: c.Query("country_id"), Search: q, Interests: interests})
}

func (h *Handler) destinations(c *gin.Context, f DestinationFilter) {
	p := httpx.Pagination(c)
	f.Limit, f.Offset = p.PerPage, p.Offset()
	out, total, err := h.svc.ListDestinations(c.Request.Context(), f)
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) getDestination(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.GetDestination(c.Request.Context(), id, point(c))
	response.Result(c, out, err)
}

func (h *Handler) listPlaces(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	p := httpx.Pagination(c)
	out, total, err := h.svc.ListPlaces(c.Request.Context(), PlaceFilter{
		DestinationID: id, Category: c.Query("category"), Search: c.Query("search"), Limit: p.PerPage, Offset: p.Offset(),
	})
	if err != nil {
		response.Error(c, err)
		return
	}
	response.List(c, out, response.Meta{Page: p.Page, PerPage: p.PerPage, Total: total})
}

func (h *Handler) getPlace(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.GetPlace(c.Request.Context(), id, point(c))
	response.Result(c, out, err)
}

func adminID(c *gin.Context) string { return middleware.Principal(c).UserID }

func (h *Handler) adminCreateCountry(c *gin.Context) {
	var req CountryRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminCreateCountry(c.Request.Context(), adminID(c), req)
	response.CreatedResult(c, out, err)
}

func (h *Handler) adminUpdateCountry(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req CountryRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminUpdateCountry(c.Request.Context(), adminID(c), id, req)
	response.Result(c, out, err)
}

func (h *Handler) adminCreateDestination(c *gin.Context) {
	var req DestinationRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminCreateDestination(c.Request.Context(), adminID(c), req)
	response.CreatedResult(c, out, err)
}

func (h *Handler) adminUpdateDestination(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req DestinationRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminUpdateDestination(c.Request.Context(), adminID(c), id, req)
	response.Result(c, out, err)
}

func (h *Handler) adminDeleteDestination(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	err = h.svc.AdminDeleteDestination(c.Request.Context(), adminID(c), id)
	response.Result(c, gin.H{"deleted": true}, err)
}

func (h *Handler) adminCreatePlace(c *gin.Context) {
	var req TouristPlaceRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminCreatePlace(c.Request.Context(), adminID(c), req)
	response.CreatedResult(c, out, err)
}

func (h *Handler) adminUpdatePlace(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req TouristPlaceRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminUpdatePlace(c.Request.Context(), adminID(c), id, req)
	response.Result(c, out, err)
}

func (h *Handler) adminDeletePlace(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	err = h.svc.AdminDeletePlace(c.Request.Context(), adminID(c), id)
	response.Result(c, gin.H{"deleted": true}, err)
}

func (h *Handler) adminSetCrowd(c *gin.Context) {
	id, err := httpx.UUIDParam(c, "id")
	if err != nil {
		response.Error(c, err)
		return
	}
	var req CrowdPatternRequest
	if err := httpx.BindJSON(c, &req); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.AdminSetCrowdPatterns(c.Request.Context(), adminID(c), id, req)
	response.Result(c, out, err)
}
