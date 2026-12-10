// Package home composes the traveller Home screen and the tour guide dashboard (product.md §9, §35).
package home

import (
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zhafran/trevora-backend/internal/booking"
	"github.com/zhafran/trevora-backend/internal/country"
	"github.com/zhafran/trevora-backend/internal/document"
	"github.com/zhafran/trevora-backend/internal/notification"
	"github.com/zhafran/trevora-backend/internal/payment"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/middleware"
	"github.com/zhafran/trevora-backend/internal/platform/response"
	"github.com/zhafran/trevora-backend/internal/tourguide"
	"github.com/zhafran/trevora-backend/internal/trip"
	"github.com/zhafran/trevora-backend/internal/user"
	"github.com/zhafran/trevora-backend/internal/visa"
)

type Handler struct {
	Users     *user.Service
	Trips     *trip.Service
	Documents *document.Service
	Visa      *visa.Service
	Places    *country.Service
	Guides    *tourguide.Service
	Bookings  *booking.Service
	Payments  *payment.Service
	Notify    *notification.Service
}

func (h *Handler) Routes(authed *gin.RouterGroup) {
	authed.GET("/home", middleware.RequireRole(authn.RoleTraveller), h.traveller)
	authed.GET("/me/dashboard", middleware.RequireRole(authn.RoleTourGuide), h.guide)
}

// traveller builds Home. Each card degrades to null instead of failing the whole screen.
func (h *Handler) traveller(c *gin.Context) {
	ctx := c.Request.Context()
	uid := middleware.Principal(c).UserID
	out := gin.H{"upcoming_trip": nil, "document_status": nil, "visa_status": nil}

	t, err := h.Trips.NextTrip(ctx, uid)
	if err != nil {
		response.Error(c, err)
		return
	}
	destID := ""
	if t != nil {
		if v, err := h.Trips.ViewOf(ctx, t); err == nil {
			out["upcoming_trip"] = v
		}
		if cl, err := h.Documents.TripChecklist(ctx, uid, t.ID); err == nil {
			out["document_status"] = gin.H{"completed_count": cl.CompletedCount, "total_count": cl.TotalCount, "items": cl.Items}
		}
		if nat, err := h.Users.NationalityID(ctx, uid); err == nil && nat != "" && nat != t.CountryID {
			if v, err := h.Visa.Get(ctx, t.CountryID, nat, t.TravelPurpose); err == nil {
				out["visa_status"] = v
			} else {
				out["visa_status"] = gin.H{"status": "unknown", "message": visa.ErrVisaNotAvailable.Message}
			}
		}
		if t.DestinationID != nil {
			destID = *t.DestinationID
		}
	}
	prefs := h.Users.TravelPreferences(ctx, uid)
	dests, _, _ := h.Places.ListDestinations(ctx, country.DestinationFilter{Interests: prefs, Limit: 10})
	out["recommended_destinations"] = dests
	guides, _, _ := h.Guides.Search(ctx, tourguide.GuideFilter{ScheduleFilter: tourguide.ScheduleFilter{DestinationID: destID, Limit: 10}})
	out["recommended_tour_guides"] = guides
	unread, _ := h.Notify.UnreadCount(ctx, uid)
	out["unread_notifications"] = unread
	response.OK(c, out)
}

func (h *Handler) guide(c *gin.Context) {
	ctx := c.Request.Context()
	p := middleware.Principal(c)
	profile, err := h.Users.Me(ctx, p.UserID)
	if err != nil {
		response.Error(c, err)
		return
	}
	upcoming, _, err := h.Guides.MySchedules(ctx, p.UserID, "", true, 10, 0)
	if err != nil {
		response.Error(c, err)
		return
	}
	recent, _, err := h.Bookings.ListMine(ctx, p, "", 10, 0)
	if err != nil {
		response.Error(c, err)
		return
	}
	earnings, _, err := h.Payments.GuideEarnings(ctx, p.UserID, 1, 0)
	if err != nil {
		response.Error(c, err)
		return
	}
	unread, _ := h.Notify.UnreadCount(ctx, p.UserID)
	response.OK(c, gin.H{
		"profile": profile, "upcoming_schedules": upcoming, "recent_bookings": recent,
		"earnings": earnings.Summary, "unread_notifications": unread, "generated_at": time.Now().UTC(),
	})
}
