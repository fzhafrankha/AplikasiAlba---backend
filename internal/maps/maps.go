// Package maps proxies Google Maps Platform (Routes, Places) with short Redis caching. Only ids and
// derived travel times are cached briefly; Places content is not stored (Google ToS).
package maps

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/zhafran/trevora-backend/internal/country"
	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/cache"
	"github.com/zhafran/trevora-backend/internal/platform/httpx"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
)

var ErrMapsUnavailable = apperr.New(http.StatusServiceUnavailable, "MAPS_UNAVAILABLE", "Layanan peta belum dikonfigurasi.")

type Service struct {
	key  string
	rdb  *redis.Client
	http *http.Client
}

func NewService(apiKey string, rdb *redis.Client) *Service {
	return &Service{key: apiKey, rdb: rdb, http: &http.Client{Timeout: 10 * time.Second}}
}

func (s *Service) post(ctx context.Context, u, fieldMask string, body, out any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return s.do(req, fieldMask, out)
}

func (s *Service) do(req *http.Request, fieldMask string, out any) error {
	req.Header.Set("X-Goog-Api-Key", s.key)
	req.Header.Set("X-Goog-FieldMask", fieldMask)
	resp, err := s.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode == http.StatusNotFound {
		return apperr.ErrNotFound
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("google maps status %d: %s", resp.StatusCode, truncate(string(data), 300))
	}
	return json.Unmarshal(data, out)
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

var modes = map[string]string{"drive": "DRIVE", "walk": "WALK", "transit": "TRANSIT", "bicycle": "BICYCLE", "two_wheeler": "TWO_WHEELER"}

func latLng(lat, lng float64) map[string]any {
	return map[string]any{"location": map[string]any{"latLng": map[string]any{"latitude": lat, "longitude": lng}}}
}

// Route returns distance and duration between two points. Coordinates are rounded to ~100 m for
// the cache key so nearby requests share results.
func (s *Service) Route(ctx context.Context, fromLat, fromLng, toLat, toLng float64, mode string) (*country.TravelInfo, error) {
	if s.key == "" {
		return nil, ErrMapsUnavailable
	}
	gm, ok := modes[mode]
	if !ok {
		gm, mode = "DRIVE", "drive"
	}
	r := func(f float64) string { return strconv.FormatFloat(math.Round(f*1000)/1000, 'f', 3, 64) }
	key := fmt.Sprintf("maps:route:%s:%s,%s:%s,%s", mode, r(fromLat), r(fromLng), r(toLat), r(toLng))
	var out country.TravelInfo
	if ok, _ := cache.GetJSON(ctx, s.rdb, key, &out); ok {
		return &out, nil
	}
	var resp struct {
		Routes []struct {
			DistanceMeters int    `json:"distanceMeters"`
			Duration       string `json:"duration"`
		} `json:"routes"`
	}
	body := map[string]any{"origin": latLng(fromLat, fromLng), "destination": latLng(toLat, toLng), "travelMode": gm}
	if err := s.post(ctx, "https://routes.googleapis.com/directions/v2:computeRoutes", "routes.distanceMeters,routes.duration", body, &resp); err != nil {
		return nil, apperr.Upstream("MAPS_UNAVAILABLE", err)
	}
	if len(resp.Routes) == 0 {
		return nil, apperr.NotFound("ROUTE_NOT_FOUND", "Rute tidak ditemukan.")
	}
	secs, _ := strconv.Atoi(strings.TrimSuffix(resp.Routes[0].Duration, "s"))
	out = country.TravelInfo{DistanceKm: math.Round(float64(resp.Routes[0].DistanceMeters)/100) / 10, TravelTimeMinutes: (secs + 59) / 60, Mode: mode}
	_ = cache.SetJSON(ctx, s.rdb, key, out, 6*time.Hour)
	return &out, nil
}

// Travel implements country.TravelEstimator.
func (s *Service) Travel(ctx context.Context, fromLat, fromLng, toLat, toLng float64) (*country.TravelInfo, error) {
	return s.Route(ctx, fromLat, fromLng, toLat, toLng, "drive")
}

type Place struct {
	PlaceID       string   `json:"place_id"`
	Name          string   `json:"name"`
	Address       string   `json:"address"`
	Latitude      float64  `json:"latitude"`
	Longitude     float64  `json:"longitude"`
	Rating        float64  `json:"rating,omitempty"`
	Types         []string `json:"types,omitempty"`
	Website       string   `json:"website,omitempty"`
	Phone         string   `json:"phone,omitempty"`
	OpeningHours  []string `json:"opening_hours,omitempty"`
	OpenNow       *bool    `json:"open_now,omitempty"`
	GoogleMapsURL string   `json:"google_maps_url,omitempty"`
	DirectionsURL string   `json:"directions_url"`
}

type gPlace struct {
	ID          string `json:"id"`
	DisplayName struct {
		Text string `json:"text"`
	} `json:"displayName"`
	FormattedAddress string `json:"formattedAddress"`
	Location         struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
	} `json:"location"`
	Rating                   float64  `json:"rating"`
	Types                    []string `json:"types"`
	WebsiteURI               string   `json:"websiteUri"`
	InternationalPhoneNumber string   `json:"internationalPhoneNumber"`
	GoogleMapsURI            string   `json:"googleMapsUri"`
	RegularOpeningHours      *struct {
		OpenNow             *bool    `json:"openNow"`
		WeekdayDescriptions []string `json:"weekdayDescriptions"`
	} `json:"regularOpeningHours"`
}

func (g gPlace) toPlace() Place {
	p := Place{PlaceID: g.ID, Name: g.DisplayName.Text, Address: g.FormattedAddress, Latitude: g.Location.Latitude, Longitude: g.Location.Longitude,
		Rating: g.Rating, Types: g.Types, Website: g.WebsiteURI, Phone: g.InternationalPhoneNumber, GoogleMapsURL: g.GoogleMapsURI,
		DirectionsURL: "https://www.google.com/maps/dir/?api=1&destination=" + url.QueryEscape(fmt.Sprintf("%f,%f", g.Location.Latitude, g.Location.Longitude)) +
			"&destination_place_id=" + url.QueryEscape(g.ID)}
	if g.RegularOpeningHours != nil {
		p.OpeningHours, p.OpenNow = g.RegularOpeningHours.WeekdayDescriptions, g.RegularOpeningHours.OpenNow
	}
	return p
}

func (s *Service) Search(ctx context.Context, q string, lat, lng *float64, lang string) ([]Place, error) {
	if s.key == "" {
		return nil, ErrMapsUnavailable
	}
	body := map[string]any{"textQuery": q, "maxResultCount": 20}
	if lang != "" {
		body["languageCode"] = lang
	}
	if lat != nil && lng != nil {
		body["locationBias"] = map[string]any{"circle": map[string]any{"center": map[string]any{"latitude": *lat, "longitude": *lng}, "radius": 20000.0}}
	}
	var resp struct {
		Places []gPlace `json:"places"`
	}
	mask := "places.id,places.displayName,places.formattedAddress,places.location,places.rating,places.types,places.googleMapsUri"
	if err := s.post(ctx, "https://places.googleapis.com/v1/places:searchText", mask, body, &resp); err != nil {
		return nil, apperr.Upstream("MAPS_UNAVAILABLE", err)
	}
	out := make([]Place, len(resp.Places))
	for i, g := range resp.Places {
		out[i] = g.toPlace()
	}
	return out, nil
}

func (s *Service) Details(ctx context.Context, placeID, lang string) (*Place, error) {
	if s.key == "" {
		return nil, ErrMapsUnavailable
	}
	u := "https://places.googleapis.com/v1/places/" + url.PathEscape(placeID)
	if lang != "" {
		u += "?languageCode=" + url.QueryEscape(lang)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	var g gPlace
	mask := "id,displayName,formattedAddress,location,rating,types,websiteUri,internationalPhoneNumber,regularOpeningHours,googleMapsUri"
	if err := s.do(req, mask, &g); err != nil {
		if e, ok := apperr.As(err); ok {
			return nil, e
		}
		return nil, apperr.Upstream("MAPS_UNAVAILABLE", err)
	}
	p := g.toPlace()
	return &p, nil
}

// ---- HTTP ----

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) Routes(authed *gin.RouterGroup) {
	g := authed.Group("/maps", middleware.RateLimit(h.svc.rdb, "maps", 60, time.Minute))
	g.GET("/route", h.route)
	g.GET("/places/search", h.search)
	g.GET("/places/:place_id", h.details)
}

type routeQuery struct {
	FromLat float64 `form:"from_lat" binding:"latitude"`
	FromLng float64 `form:"from_lng" binding:"longitude"`
	ToLat   float64 `form:"to_lat" binding:"latitude"`
	ToLng   float64 `form:"to_lng" binding:"longitude"`
	Mode    string  `form:"mode" binding:"omitempty,oneof=drive walk transit bicycle two_wheeler"`
}

func (h *Handler) route(c *gin.Context) {
	var q routeQuery
	if err := httpx.BindQuery(c, &q); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Route(c.Request.Context(), q.FromLat, q.FromLng, q.ToLat, q.ToLng, q.Mode)
	if err == nil {
		dir := fmt.Sprintf("https://www.google.com/maps/dir/?api=1&origin=%f,%f&destination=%f,%f", q.FromLat, q.FromLng, q.ToLat, q.ToLng)
		response.OK(c, gin.H{"route": out, "directions_url": dir})
		return
	}
	response.Error(c, err)
}

type searchQuery struct {
	Q    string   `form:"q" binding:"required,min=2,max=200"`
	Lat  *float64 `form:"lat" binding:"omitempty,latitude"`
	Lng  *float64 `form:"lng" binding:"omitempty,longitude"`
	Lang string   `form:"lang" binding:"omitempty,max=10"`
}

func (h *Handler) search(c *gin.Context) {
	var q searchQuery
	if err := httpx.BindQuery(c, &q); err != nil {
		response.Error(c, err)
		return
	}
	out, err := h.svc.Search(c.Request.Context(), q.Q, q.Lat, q.Lng, q.Lang)
	response.Result(c, out, err)
}

func (h *Handler) details(c *gin.Context) {
	id := c.Param("place_id")
	if len(id) < 5 || len(id) > 300 {
		response.Error(c, apperr.ErrNotFound)
		return
	}
	out, err := h.svc.Details(c.Request.Context(), id, c.Query("lang"))
	response.Result(c, out, err)
}
