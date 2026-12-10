package tourguide

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/country"
	"github.com/zhafran/trevora-backend/internal/notification"
	"github.com/zhafran/trevora-backend/internal/platform/apperr"
	"github.com/zhafran/trevora-backend/internal/platform/audit"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/crypto"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/settings"
	"github.com/zhafran/trevora-backend/internal/platform/types"
	"github.com/zhafran/trevora-backend/internal/upload"
	"github.com/zhafran/trevora-backend/internal/user"
)

var (
	ErrGuideNotFound       = apperr.NotFound("TOUR_GUIDE_NOT_FOUND", "Tour guide tidak ditemukan.")
	ErrScheduleNotFound    = apperr.NotFound("TOUR_SCHEDULE_NOT_FOUND", "Jadwal tour tidak ditemukan.")
	ErrGuideNotVerified    = apperr.Forbidden("GUIDE_NOT_VERIFIED", "Akun tour guide belum diverifikasi admin.")
	ErrScheduleNotBookable = apperr.Unprocessable("SCHEDULE_NOT_BOOKABLE", "Jadwal tour tidak tersedia untuk dibooking.")
	ErrSlotFull            = apperr.Conflict("BOOKING_SLOT_FULL", "Kapasitas tour ini sudah penuh.")
	ErrHasActiveBookings   = apperr.Unprocessable("SCHEDULE_HAS_ACTIVE_BOOKINGS", "Jadwal memiliki booking aktif.")
)

// Bookings is implemented by the booking module.
type Bookings interface {
	RegisteredTravellers(ctx context.Context, scheduleID string) (any, error)
	HasActiveBookings(ctx context.Context, scheduleID string) (bool, error)
	// CancelForSchedule cancels every active booking with a full refund (guide/admin cancelled the tour).
	CancelForSchedule(ctx context.Context, scheduleID, cancelledBy, reason string) error
	ActiveTravellerIDs(ctx context.Context, scheduleID string) ([]string, error)
}

// Reviews is implemented by the booking module.
type Reviews interface {
	GuideReviews(ctx context.Context, guideID string, limit int) (any, error)
}

type Service struct {
	repo     *Repository
	db       *gorm.DB
	users    *user.Service
	places   *country.Service
	uploads  *upload.Service
	settings *settings.Service
	cipher   *crypto.Cipher
	notify   *notification.Service
	audit    *audit.Logger
	bookings Bookings
	reviews  Reviews
}

func NewService(repo *Repository, db *gorm.DB, users *user.Service, places *country.Service, uploads *upload.Service,
	st *settings.Service, cipher *crypto.Cipher, notify *notification.Service, audit *audit.Logger) *Service {
	return &Service{repo: repo, db: db, users: users, places: places, uploads: uploads, settings: st, cipher: cipher, notify: notify, audit: audit}
}

func (s *Service) SetBookings(b Bookings) { s.bookings = b }
func (s *Service) SetReviews(r Reviews)   { s.reviews = r }

// ---- profiles ----

func (s *Service) EnsureProfile(ctx context.Context, userID string) error {
	if _, err := s.repo.ProfileByUser(ctx, userID); err == nil {
		return nil
	}
	return s.repo.Create(ctx, &Profile{ID: uuid.NewString(), UserID: userID, Currency: "IDR", VerificationStatus: VerificationUnsubmitted})
}

func (s *Service) profileByUser(ctx context.Context, userID string) (*Profile, error) {
	p, err := s.repo.ProfileByUser(ctx, userID)
	if database.IsNotFound(err) {
		return nil, ErrGuideNotFound
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return p, nil
}

func (s *Service) profile(ctx context.Context, id string) (*Profile, error) {
	p, err := s.repo.Profile(ctx, id)
	if database.IsNotFound(err) {
		return nil, ErrGuideNotFound
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return p, nil
}

func (s *Service) views(ctx context.Context, profiles []Profile) ([]ProfileView, error) {
	ids := make([]string, len(profiles))
	for i, p := range profiles {
		ids[i] = p.UserID
	}
	basics, err := s.users.Basics(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]ProfileView, len(profiles))
	for i := range profiles {
		p := &profiles[i]
		b := basics[p.UserID]
		langs, certs := p.Languages.V, p.Certifications.V
		if langs == nil {
			langs = []string{}
		}
		if certs == nil {
			certs = []string{}
		}
		out[i] = ProfileView{
			ID: p.ID, UserID: p.UserID, Name: b.Name, PhotoURL: b.ProfilePhotoURL, Bio: p.Bio, ExperienceYears: p.ExperienceYears,
			Languages: langs, Certifications: certs, BasePricePerDay: p.BasePricePerDay, Currency: p.Currency,
			RatingAvg: p.RatingAvg, RatingCount: p.RatingCount, VerificationStatus: p.VerificationStatus,
		}
	}
	return out, nil
}

func (s *Service) view(ctx context.Context, p *Profile) (*ProfileView, error) {
	v, err := s.views(ctx, []Profile{*p})
	if err != nil {
		return nil, err
	}
	return &v[0], nil
}

func (s *Service) bank(p *Profile) (*BankAccount, error) {
	if len(p.BankAccountEncrypted) == 0 {
		return nil, nil
	}
	raw, err := s.cipher.Decrypt(p.BankAccountEncrypted)
	if err != nil {
		return nil, err
	}
	var b BankAccount
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *Service) ownView(ctx context.Context, p *Profile) (*OwnProfileView, error) {
	v, err := s.view(ctx, p)
	if err != nil {
		return nil, err
	}
	out := &OwnProfileView{ProfileView: *v, VerificationNote: p.VerificationNote}
	if b, err := s.bank(p); err == nil && b != nil {
		n := b.AccountNumber
		if len(n) > 4 {
			n = strings.Repeat("*", len(n)-4) + n[len(n)-4:]
		}
		m := fmt.Sprintf("%s %s a.n. %s", b.BankName, n, b.AccountHolder)
		out.BankAccountMasked = &m
	}
	if p.CommissionRate != nil {
		r := p.CommissionRate.String()
		out.CommissionRate = &r
	}
	return out, nil
}

// ProfileForUser implements user.GuideProfiles.
func (s *Service) ProfileForUser(ctx context.Context, userID string) (any, error) {
	p, err := s.profileByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.ownView(ctx, p)
}

func (s *Service) UpdateProfile(ctx context.Context, userID string, req UpdateProfileRequest) (*OwnProfileView, error) {
	p, err := s.profileByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	f := map[string]any{}
	if req.Bio != nil {
		f["bio"] = strings.TrimSpace(*req.Bio)
	}
	if req.ExperienceYears != nil {
		f["experience_years"] = *req.ExperienceYears
	}
	if req.Languages != nil {
		f["languages"] = types.NewJSON(*req.Languages)
	}
	if req.Certifications != nil {
		f["certifications"] = types.NewJSON(*req.Certifications)
	}
	if req.BasePricePerDay != nil {
		f["base_price_per_day"] = decimal.NewFromFloat(*req.BasePricePerDay).Round(2)
	}
	if req.Currency != nil {
		if err := s.settings.EnsureCurrencySupported(ctx, *req.Currency); err != nil {
			return nil, err
		}
		f["currency"] = *req.Currency
	}
	if len(f) > 0 {
		if err := s.repo.UpdateProfile(ctx, p.ID, f); err != nil {
			return nil, apperr.Internal(err)
		}
	}
	p, err = s.profileByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.ownView(ctx, p)
}

// SubmitVerification stores KYC documents and the encrypted payout account, moving the guide to
// pending review. Allowed again after a rejection.
func (s *Service) SubmitVerification(ctx context.Context, userID string, req SubmitVerificationRequest) (*OwnProfileView, error) {
	p, err := s.profileByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if p.VerificationStatus == VerificationPending || p.VerificationStatus == VerificationVerified {
		return nil, apperr.Conflict("VERIFICATION_ALREADY_SUBMITTED", "Verifikasi sudah diajukan atau disetujui.")
	}
	hasID := false
	docs := make([]VerificationDocument, 0, len(req.Documents))
	for _, d := range req.Documents {
		obj, err := s.uploads.Verify(ctx, userID, upload.PurposeGuideKYC, d.FileKey)
		if err != nil {
			return nil, err
		}
		hasID = hasID || d.Type == "id_card"
		ct := obj.ContentType
		docs = append(docs, VerificationDocument{ID: uuid.NewString(), TourguideID: p.ID, Type: d.Type, FileKey: obj.Key, ContentType: &ct})
	}
	if !hasID {
		return nil, apperr.Unprocessable("ID_DOCUMENT_REQUIRED", "Dokumen identitas (id_card) wajib dilampirkan.")
	}
	b, _ := json.Marshal(req.BankAccount)
	enc, err := s.cipher.Encrypt(string(b))
	if err != nil {
		return nil, apperr.Internal(err)
	}
	err = database.InTx(ctx, s.db, func(ctx context.Context) error {
		if err := s.repo.ReplaceKYCDocs(ctx, p.ID, docs); err != nil {
			return err
		}
		return s.repo.UpdateProfile(ctx, p.ID, map[string]any{
			"bank_account_encrypted": enc, "verification_status": VerificationPending, "verification_note": nil,
		})
	})
	if err != nil {
		return nil, apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: userID, Action: "guide.verification_submitted", TargetType: "tourguide", TargetID: p.ID})
	p, err = s.profileByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.ownView(ctx, p)
}

// UpdateBankAccount lets a verified guide change payout details; the change is audited.
func (s *Service) UpdateBankAccount(ctx context.Context, userID string, b BankAccount) (*OwnProfileView, error) {
	p, err := s.profileByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(b)
	enc, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if err := s.repo.UpdateProfile(ctx, p.ID, map[string]any{"bank_account_encrypted": enc}); err != nil {
		return nil, apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: userID, Action: "guide.bank_account_updated", TargetType: "tourguide", TargetID: p.ID})
	p.BankAccountEncrypted = enc
	return s.ownView(ctx, p)
}

func (s *Service) PublicProfile(ctx context.Context, guideID string) (*GuidePublicProfile, error) {
	p, err := s.profile(ctx, guideID)
	if err != nil {
		return nil, err
	}
	if p.VerificationStatus != VerificationVerified {
		return nil, ErrGuideNotFound
	}
	v, err := s.view(ctx, p)
	if err != nil {
		return nil, err
	}
	scheds, _, err := s.repo.ListSchedules(ctx, ScheduleFilter{TourguideID: guideID, Statuses: []string{SchedulePublished}, UpcomingOnly: true, BookableOnly: true, Limit: 20})
	if err != nil {
		return nil, apperr.Internal(err)
	}
	sv, err := s.scheduleViews(ctx, scheds, false)
	if err != nil {
		return nil, err
	}
	out := &GuidePublicProfile{ProfileView: *v, UpcomingSchedules: sv, Reviews: []any{}}
	if s.reviews != nil {
		if out.Reviews, err = s.reviews.GuideReviews(ctx, guideID, 10); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) Search(ctx context.Context, f GuideFilter) ([]GuideSearchResult, int64, error) {
	f.Statuses = []string{SchedulePublished}
	f.UpcomingOnly, f.BookableOnly = true, true
	rows, total, err := s.repo.SearchGuides(ctx, f)
	if err != nil {
		return nil, 0, apperr.Internal(err)
	}
	if len(rows) == 0 {
		return []GuideSearchResult{}, total, nil
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	profiles, err := s.repo.ProfilesByIDs(ctx, ids)
	if err != nil {
		return nil, 0, apperr.Internal(err)
	}
	views, err := s.views(ctx, profiles)
	if err != nil {
		return nil, 0, err
	}
	byID := map[string]ProfileView{}
	for _, v := range views {
		byID[v.ID] = v
	}
	sf := f.ScheduleFilter
	sf.TourguideIDs, sf.Limit, sf.Offset = ids, 500, 0
	scheds, _, err := s.repo.ListSchedules(ctx, sf)
	if err != nil {
		return nil, 0, apperr.Internal(err)
	}
	first := map[string]Schedule{}
	minPrice := map[string]Schedule{}
	for _, sc := range scheds {
		if _, ok := first[sc.TourguideID]; !ok {
			first[sc.TourguideID] = sc
		}
		if m, ok := minPrice[sc.TourguideID]; !ok || sc.Price.LessThan(m.Price) {
			minPrice[sc.TourguideID] = sc
		}
	}
	out := make([]GuideSearchResult, 0, len(rows))
	for _, r := range rows {
		res := GuideSearchResult{ProfileView: byID[r.ID], MatchingSchedules: r.Matching}
		if sc, ok := first[r.ID]; ok {
			sv, err := s.scheduleViews(ctx, []Schedule{sc}, false)
			if err == nil {
				res.NextSchedule = &sv[0]
			}
		}
		if sc, ok := minPrice[r.ID]; ok {
			res.MinPrice, res.MinPriceCurrency = &sc.Price, &sc.Currency
		}
		out = append(out, res)
	}
	return out, total, nil
}

// ---- schedules ----

func (s *Service) scheduleViews(ctx context.Context, list []Schedule, withGuide bool) ([]ScheduleView, error) {
	destIDs := make([]string, 0, len(list))
	for _, sc := range list {
		destIDs = append(destIDs, sc.DestinationID)
	}
	names, err := s.places.DestinationNames(ctx, destIDs)
	if err != nil {
		return nil, err
	}
	var guides map[string]ProfileView
	if withGuide {
		gids := make([]string, len(list))
		for i, sc := range list {
			gids[i] = sc.TourguideID
		}
		profiles, err := s.repo.ProfilesByIDs(ctx, gids)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		pv, err := s.views(ctx, profiles)
		if err != nil {
			return nil, err
		}
		guides = map[string]ProfileView{}
		for _, v := range pv {
			guides[v.ID] = v
		}
	}
	out := make([]ScheduleView, len(list))
	for i := range list {
		sc := &list[i]
		v := ScheduleView{
			ID: sc.ID, TourguideID: sc.TourguideID, DestinationID: sc.DestinationID, DestinationName: names[sc.DestinationID],
			Title: sc.Title, Description: sc.Description, Category: sc.Category, Date: sc.Date, StartTime: sc.StartTime,
			EndTime: sc.EndTime, Timezone: sc.Timezone, StartsAt: sc.StartsAt, EndsAt: sc.EndsAt,
			DurationMinutes: int(sc.EndsAt.Sub(sc.StartsAt).Minutes()), Capacity: sc.Capacity, BookedCount: sc.BookedCount,
			Remaining: sc.Remaining(), Price: sc.Price, Currency: sc.Currency, MeetingPoint: sc.MeetingPoint,
			MeetingPointLat: sc.MeetingPointLat, MeetingPointLng: sc.MeetingPointLng, Status: sc.Status, CancelledReason: sc.CancelledReason,
		}
		if sc.MeetingPointLat != nil && sc.MeetingPointLng != nil {
			v.MeetingPointMap = fmt.Sprintf("https://www.google.com/maps/dir/?api=1&destination=%s,%s", sc.MeetingPointLat, sc.MeetingPointLng)
		}
		if g, ok := guides[sc.TourguideID]; ok {
			v.Guide = &g
		}
		out[i] = v
	}
	return out, nil
}

func (s *Service) scheduleView(ctx context.Context, sc *Schedule) (*ScheduleView, error) {
	v, err := s.scheduleViews(ctx, []Schedule{*sc}, true)
	if err != nil {
		return nil, err
	}
	return &v[0], nil
}

func (s *Service) schedule(ctx context.Context, id string) (*Schedule, error) {
	sc, err := s.repo.Schedule(ctx, id)
	if database.IsNotFound(err) {
		return nil, ErrScheduleNotFound
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return sc, nil
}

// ownedSchedule loads a schedule the principal may manage: its guide owner, or any admin.
func (s *Service) ownedSchedule(ctx context.Context, p authn.Principal, id string) (*Schedule, error) {
	sc, err := s.schedule(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.Role == authn.RoleAdmin {
		return sc, nil
	}
	g, err := s.profileByUser(ctx, p.UserID)
	if err != nil || g.ID != sc.TourguideID {
		return nil, ErrScheduleNotFound
	}
	return sc, nil
}

// applySchedule copies request fields onto sc and recomputes UTC instants in the destination's zone.
func (s *Service) applySchedule(ctx context.Context, sc *Schedule, req ScheduleRequest) error {
	if req.DestinationID != nil {
		sc.DestinationID = *req.DestinationID
	}
	if req.Title != nil {
		sc.Title = strings.TrimSpace(*req.Title)
	}
	if req.Description != nil {
		sc.Description = req.Description
	}
	if req.Category != nil {
		c := strings.ToLower(strings.TrimSpace(*req.Category))
		sc.Category = &c
	}
	if req.Date != nil {
		sc.Date, _ = types.ParseDate(*req.Date)
	}
	if req.StartTime != nil {
		sc.StartTime, _ = types.ParseTimeOfDay(*req.StartTime)
	}
	if req.EndTime != nil {
		sc.EndTime, _ = types.ParseTimeOfDay(*req.EndTime)
	}
	if req.Capacity != nil {
		if *req.Capacity < sc.BookedCount {
			return apperr.Unprocessable("CAPACITY_BELOW_BOOKED", fmt.Sprintf("Kapasitas tidak boleh di bawah jumlah peserta terdaftar (%d).", sc.BookedCount))
		}
		sc.Capacity = *req.Capacity
	}
	if req.Price != nil {
		sc.Price = decimal.NewFromFloat(*req.Price).Round(2)
	}
	if req.Currency != nil {
		if err := s.settings.EnsureCurrencySupported(ctx, *req.Currency); err != nil {
			return err
		}
		sc.Currency = *req.Currency
	}
	if req.MeetingPoint != nil {
		sc.MeetingPoint = req.MeetingPoint
	}
	if req.MeetingPointLat != nil {
		d := decimal.NewFromFloat(*req.MeetingPointLat)
		sc.MeetingPointLat = &d
	}
	if req.MeetingPointLng != nil {
		d := decimal.NewFromFloat(*req.MeetingPointLng)
		sc.MeetingPointLng = &d
	}
	switch sc.Currency {
	case "IDR", "VND", "JPY", "KRW":
		if !sc.Price.Equal(sc.Price.Round(0)) {
			return apperr.ErrValidation.WithDetails("harga untuk mata uang " + sc.Currency + " harus bilangan bulat")
		}
	}
	dest, err := s.places.DestinationInfo(ctx, sc.DestinationID)
	if err != nil {
		return err
	}
	if sc.EndTime.Minutes <= sc.StartTime.Minutes {
		return apperr.ErrValidation.WithDetails("end_time harus setelah start_time")
	}
	loc := dest.Timezone
	day := sc.Date.Time
	sc.Timezone = loc.String()
	sc.StartsAt = time.Date(day.Year(), day.Month(), day.Day(), sc.StartTime.Hour(), sc.StartTime.Minutes%60, 0, 0, loc).UTC()
	sc.EndsAt = time.Date(day.Year(), day.Month(), day.Day(), sc.EndTime.Hour(), sc.EndTime.Minutes%60, 0, 0, loc).UTC()
	if !sc.StartsAt.After(time.Now().UTC()) {
		return apperr.Unprocessable("SCHEDULE_IN_PAST", "Jadwal harus di masa depan.")
	}
	return nil
}

func (s *Service) CreateSchedule(ctx context.Context, userID string, req ScheduleRequest) (*ScheduleView, error) {
	g, err := s.profileByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if req.DestinationID == nil || req.Title == nil || req.Date == nil || req.StartTime == nil || req.EndTime == nil || req.Capacity == nil || req.Price == nil {
		return nil, apperr.ErrValidation.WithDetails("destination_id, title, date, start_time, end_time, capacity, price wajib diisi")
	}
	// The guide is taken from the session, never the body.
	sc := &Schedule{ID: uuid.NewString(), TourguideID: g.ID, Currency: g.Currency, Status: ScheduleDraft}
	if err := s.applySchedule(ctx, sc, req); err != nil {
		return nil, err
	}
	if err := s.repo.Create(ctx, sc); err != nil {
		return nil, apperr.Internal(err)
	}
	return s.scheduleView(ctx, sc)
}

func (s *Service) UpdateSchedule(ctx context.Context, p authn.Principal, id string, req ScheduleRequest) (*ScheduleView, error) {
	var sc *Schedule
	var timeChanged bool
	err := database.InTx(ctx, s.db, func(ctx context.Context) error {
		cur, err := s.ownedSchedule(ctx, p, id)
		if err != nil {
			return err
		}
		if sc, err = s.repo.LockSchedule(ctx, cur.ID); err != nil {
			return err
		}
		if sc.Status == ScheduleCancelled || sc.Status == ScheduleCompleted {
			return apperr.Unprocessable("SCHEDULE_CLOSED", "Jadwal yang dibatalkan/selesai tidak dapat diubah.")
		}
		oldStart, oldEnd, oldDest, oldCur := sc.StartsAt, sc.EndsAt, sc.DestinationID, sc.Currency
		if err := s.applySchedule(ctx, sc, req); err != nil {
			return err
		}
		if sc.BookedCount > 0 && (sc.Currency != oldCur || sc.DestinationID != oldDest) {
			return apperr.Unprocessable("SCHEDULE_HAS_ACTIVE_BOOKINGS", "Destinasi dan mata uang tidak dapat diubah setelah ada booking.")
		}
		timeChanged = sc.BookedCount > 0 && (!sc.StartsAt.Equal(oldStart) || !sc.EndsAt.Equal(oldEnd))
		if sc.Status == ScheduleFull && sc.Remaining() > 0 {
			sc.Status = SchedulePublished
		}
		return s.repo.SaveSchedule(ctx, sc)
	})
	if err != nil {
		if e, ok := apperr.As(err); ok {
			return nil, e
		}
		return nil, apperr.Internal(err)
	}
	if p.Role == authn.RoleAdmin {
		s.audit.Record(ctx, audit.Entry{ActorID: p.UserID, Action: "admin.update_tour_schedule", TargetType: "tour_schedule", TargetID: id})
	}
	if timeChanged || req.MeetingPoint != nil {
		s.notifyParticipants(ctx, sc, notification.TypeScheduleChange, "Perubahan jadwal tour",
			fmt.Sprintf("%s kini dimulai %s %s (%s). Meeting point: %s.", sc.Title, sc.Date, sc.StartTime, sc.Timezone, types.Deref(sc.MeetingPoint)))
	}
	return s.scheduleView(ctx, sc)
}

func (s *Service) notifyParticipants(ctx context.Context, sc *Schedule, typ, title, body string) {
	if s.bookings == nil {
		return
	}
	ids, err := s.bookings.ActiveTravellerIDs(ctx, sc.ID)
	if err != nil {
		return
	}
	for _, uid := range ids {
		s.notify.Send(ctx, uid, notification.Message{Type: typ, Title: title, Body: body, Data: map[string]string{"tour_schedule_id": sc.ID}})
	}
}

func (s *Service) Publish(ctx context.Context, p authn.Principal, id string) (*ScheduleView, error) {
	sc, err := s.ownedSchedule(ctx, p, id)
	if err != nil {
		return nil, err
	}
	g, err := s.profile(ctx, sc.TourguideID)
	if err != nil {
		return nil, err
	}
	if g.VerificationStatus != VerificationVerified {
		return nil, ErrGuideNotVerified
	}
	if sc.Status != ScheduleDraft {
		return nil, apperr.Unprocessable("SCHEDULE_NOT_DRAFT", "Hanya jadwal draft yang dapat dipublikasikan.")
	}
	if !sc.StartsAt.After(time.Now().UTC()) {
		return nil, apperr.Unprocessable("SCHEDULE_IN_PAST", "Jadwal sudah lewat.")
	}
	if err := s.repo.UpdateSchedule(ctx, sc.ID, map[string]any{"status": SchedulePublished}); err != nil {
		return nil, apperr.Internal(err)
	}
	sc.Status = SchedulePublished
	return s.scheduleView(ctx, sc)
}

// Cancel cancels the tour; every active booking is cancelled with a 100% refund.
func (s *Service) Cancel(ctx context.Context, p authn.Principal, id, reason string) (*ScheduleView, error) {
	sc, err := s.ownedSchedule(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if sc.Status == ScheduleCancelled || sc.Status == ScheduleCompleted {
		return nil, apperr.Unprocessable("SCHEDULE_CLOSED", "Jadwal sudah dibatalkan/selesai.")
	}
	by := "tour_guide"
	if p.Role == authn.RoleAdmin {
		by = "admin"
	}
	if s.bookings != nil {
		if err := s.bookings.CancelForSchedule(ctx, sc.ID, by, reason); err != nil {
			return nil, err
		}
	}
	if err := s.repo.UpdateSchedule(ctx, sc.ID, map[string]any{"status": ScheduleCancelled, "cancelled_reason": reason}); err != nil {
		return nil, apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: p.UserID, Action: "tour_schedule.cancelled", TargetType: "tour_schedule", TargetID: sc.ID,
		Metadata: map[string]any{"by": by, "reason": reason}})
	sc.Status, sc.CancelledReason = ScheduleCancelled, &reason
	return s.scheduleView(ctx, sc)
}

func (s *Service) Delete(ctx context.Context, p authn.Principal, id string) error {
	sc, err := s.ownedSchedule(ctx, p, id)
	if err != nil {
		return err
	}
	if s.bookings != nil {
		active, err := s.bookings.HasActiveBookings(ctx, sc.ID)
		if err != nil {
			return err
		}
		if active {
			return ErrHasActiveBookings
		}
	}
	if err := s.repo.SoftDeleteSchedule(ctx, sc.ID); err != nil {
		return apperr.Internal(err)
	}
	return nil
}

// GetSchedule shows published schedules to everyone; drafts only to their owner and admins.
func (s *Service) GetSchedule(ctx context.Context, p authn.Principal, id string) (*ScheduleView, error) {
	sc, err := s.schedule(ctx, id)
	if err != nil {
		return nil, err
	}
	if sc.Status == ScheduleDraft {
		if _, err := s.ownedSchedule(ctx, p, id); err != nil {
			return nil, err
		}
	}
	return s.scheduleView(ctx, sc)
}

func (s *Service) MySchedules(ctx context.Context, userID string, status string, upcoming bool, limit, offset int) ([]ScheduleView, int64, error) {
	g, err := s.profileByUser(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	f := ScheduleFilter{TourguideID: g.ID, UpcomingOnly: upcoming, Limit: limit, Offset: offset}
	if status != "" {
		f.Statuses = []string{status}
	}
	return s.listViews(ctx, f, false)
}

func (s *Service) listViews(ctx context.Context, f ScheduleFilter, withGuide bool) ([]ScheduleView, int64, error) {
	list, total, err := s.repo.ListSchedules(ctx, f)
	if err != nil {
		return nil, 0, apperr.Internal(err)
	}
	out, err := s.scheduleViews(ctx, list, withGuide)
	return out, total, err
}

func (s *Service) AdminListSchedules(ctx context.Context, f ScheduleFilter) ([]ScheduleView, int64, error) {
	return s.listViews(ctx, f, true)
}

func (s *Service) RegisteredTravellers(ctx context.Context, p authn.Principal, id string) (any, error) {
	sc, err := s.ownedSchedule(ctx, p, id)
	if err != nil {
		return nil, err
	}
	return s.bookings.RegisteredTravellers(ctx, sc.ID)
}

// ---- seat management, called by the booking module inside its transaction ----

type SeatInfo struct {
	ScheduleID    string
	TourguideID   string
	GuideUserID   string
	Title         string
	DestinationID string
	StartsAt      time.Time
	EndsAt        time.Time
	// LocalDate is the tour date in the destination's time zone.
	LocalDate time.Time
	Price     decimal.Decimal
	Currency  string
	Status    string
}

func (s *Service) seatInfo(ctx context.Context, sc *Schedule) (*SeatInfo, error) {
	g, err := s.profile(ctx, sc.TourguideID)
	if err != nil {
		return nil, err
	}
	return &SeatInfo{ScheduleID: sc.ID, TourguideID: sc.TourguideID, GuideUserID: g.UserID, Title: sc.Title, DestinationID: sc.DestinationID,
		StartsAt: sc.StartsAt, EndsAt: sc.EndsAt, LocalDate: sc.Date.Time, Price: sc.Price, Currency: sc.Currency, Status: sc.Status}, nil
}

// ReserveSeats locks the schedule row and takes n seats. Must run inside a transaction.
func (s *Service) ReserveSeats(ctx context.Context, scheduleID string, n int) (*SeatInfo, error) {
	sc, err := s.repo.LockSchedule(ctx, scheduleID)
	if database.IsNotFound(err) {
		return nil, ErrScheduleNotFound
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if sc.Status == ScheduleFull {
		return nil, ErrSlotFull
	}
	if sc.Status != SchedulePublished || !sc.StartsAt.After(time.Now().UTC()) {
		return nil, ErrScheduleNotBookable
	}
	if sc.Remaining() < n {
		return nil, ErrSlotFull.WithDetails(map[string]int{"remaining": sc.Remaining()})
	}
	sc.BookedCount += n
	fields := map[string]any{"booked_count": sc.BookedCount}
	if sc.Remaining() == 0 {
		fields["status"] = ScheduleFull
	}
	if err := s.repo.UpdateSchedule(ctx, sc.ID, fields); err != nil {
		return nil, apperr.Internal(err)
	}
	return s.seatInfo(ctx, sc)
}

// ReleaseSeats returns n seats. Must run inside the same transaction that ends the booking.
func (s *Service) ReleaseSeats(ctx context.Context, scheduleID string, n int) error {
	sc, err := s.repo.LockSchedule(ctx, scheduleID)
	if err != nil {
		return apperr.Internal(err)
	}
	sc.BookedCount = max(0, sc.BookedCount-n)
	fields := map[string]any{"booked_count": sc.BookedCount}
	if sc.Status == ScheduleFull && sc.StartsAt.After(time.Now().UTC()) {
		fields["status"] = SchedulePublished
	}
	return s.repo.UpdateSchedule(ctx, sc.ID, fields)
}

func (s *Service) SeatInfo(ctx context.Context, scheduleID string) (*SeatInfo, error) {
	// Bookings keep referring to soft-deleted schedules, hence Unscoped.
	var sc Schedule
	if err := database.Conn(ctx, s.db).Unscoped().First(&sc, "id = ?", scheduleID).Error; err != nil {
		if database.IsNotFound(err) {
			return nil, ErrScheduleNotFound
		}
		return nil, apperr.Internal(err)
	}
	return s.seatInfo(ctx, &sc)
}

func (s *Service) ScheduleViews(ctx context.Context, ids []string) (map[string]ScheduleView, error) {
	var list []Schedule
	if err := database.Conn(ctx, s.db).Unscoped().Where("id IN ?", ids).Find(&list).Error; err != nil {
		return nil, apperr.Internal(err)
	}
	views, err := s.scheduleViews(ctx, list, true)
	if err != nil {
		return nil, err
	}
	out := make(map[string]ScheduleView, len(views))
	for _, v := range views {
		out[v.ID] = v
	}
	return out, nil
}

func (s *Service) GuideIDForUser(ctx context.Context, userID string) (string, error) {
	g, err := s.profileByUser(ctx, userID)
	if err != nil {
		return "", err
	}
	return g.ID, nil
}

func (s *Service) GuideUserID(ctx context.Context, guideID string) (string, error) {
	g, err := s.profile(ctx, guideID)
	if err != nil {
		return "", err
	}
	return g.UserID, nil
}

// CommissionRate returns the guide's override or the platform default.
func (s *Service) CommissionRate(ctx context.Context, guideID string) (decimal.Decimal, error) {
	g, err := s.profile(ctx, guideID)
	if err != nil {
		return decimal.Zero, err
	}
	if g.CommissionRate != nil {
		return *g.CommissionRate, nil
	}
	return s.settings.DefaultCommissionRate(ctx)
}

// ApplyReview updates the denormalized rating inside the review transaction.
func (s *Service) ApplyReview(ctx context.Context, guideID string, rating int) error {
	return database.Conn(ctx, s.db).Exec(
		"UPDATE tourguide_profiles SET rating_avg = ROUND((rating_avg * rating_count + ?) / (rating_count + 1), 2), rating_count = rating_count + 1 WHERE id = ?",
		rating, guideID).Error
}

func (s *Service) CountActiveForDestination(ctx context.Context, destinationID string) (int64, error) {
	return s.repo.CountActiveForDestination(ctx, destinationID)
}

// CompleteEndedSchedules marks finished schedules completed (scheduled job). Returns their ids so
// the booking module can complete bookings.
func (s *Service) CompleteEndedSchedules(ctx context.Context) ([]string, error) {
	list, err := s.repo.EndedSchedules(ctx, time.Now().UTC(), 200)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(list))
	for _, sc := range list {
		if err := s.repo.UpdateSchedule(ctx, sc.ID, map[string]any{"status": ScheduleCompleted}); err != nil {
			return ids, err
		}
		ids = append(ids, sc.ID)
	}
	return ids, nil
}

func (s *Service) SchedulesStartingBetween(ctx context.Context, from, to time.Time) ([]SeatInfo, error) {
	list, err := s.repo.StartingBetween(ctx, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]SeatInfo, 0, len(list))
	for i := range list {
		si, err := s.seatInfo(ctx, &list[i])
		if err != nil {
			return nil, err
		}
		out = append(out, *si)
	}
	return out, nil
}

// ---- admin ----

func (s *Service) AdminList(ctx context.Context, status string, limit, offset int) ([]OwnProfileView, int64, error) {
	list, total, err := s.repo.ListProfiles(ctx, status, limit, offset)
	if err != nil {
		return nil, 0, apperr.Internal(err)
	}
	out := make([]OwnProfileView, 0, len(list))
	for i := range list {
		v, err := s.ownView(ctx, &list[i])
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *v)
	}
	return out, total, nil
}

func (s *Service) AdminGet(ctx context.Context, adminID, guideID string) (*AdminProfileView, error) {
	p, err := s.profile(ctx, guideID)
	if err != nil {
		return nil, err
	}
	own, err := s.ownView(ctx, p)
	if err != nil {
		return nil, err
	}
	u, err := s.users.Get(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	bank, err := s.bank(p)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	docs, err := s.repo.KYCDocs(ctx, p.ID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := &AdminProfileView{OwnProfileView: *own, Email: u.Email, BankAccount: bank, VerifiedAt: p.VerifiedAt, VerifiedBy: p.VerifiedBy,
		VerificationDocuments: make([]KYCDocView, 0, len(docs))}
	for _, d := range docs {
		url, err := s.uploads.SignedURL(ctx, d.FileKey)
		if err != nil {
			return nil, apperr.Upstream("STORAGE_UNAVAILABLE", err)
		}
		out.VerificationDocuments = append(out.VerificationDocuments, KYCDocView{ID: d.ID, Type: d.Type, ContentType: d.ContentType, URL: url, CreatedAt: d.CreatedAt})
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.view_guide_kyc", TargetType: "tourguide", TargetID: guideID})
	return out, nil
}

func (s *Service) AdminVerify(ctx context.Context, adminID, guideID string, req VerifyRequest) (*AdminProfileView, error) {
	p, err := s.profile(ctx, guideID)
	if err != nil {
		return nil, err
	}
	if req.Status == VerificationVerified && p.VerificationStatus == VerificationUnsubmitted {
		return nil, apperr.Unprocessable("VERIFICATION_NOT_SUBMITTED", "Tour guide belum mengajukan dokumen verifikasi.")
	}
	if req.Status == VerificationRejected && strings.TrimSpace(req.Note) == "" {
		return nil, apperr.ErrValidation.WithDetails("note wajib diisi saat menolak verifikasi")
	}
	now := time.Now().UTC()
	f := map[string]any{"verification_status": req.Status, "verification_note": req.Note, "verified_by": adminID, "verified_at": nil}
	if req.Status == VerificationVerified {
		f["verified_at"] = now
	}
	if err := s.repo.UpdateProfile(ctx, p.ID, f); err != nil {
		return nil, apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.verify_tourguide", TargetType: "tourguide", TargetID: guideID,
		Metadata: map[string]any{"status": req.Status, "note": req.Note}})
	title, body := "Verifikasi tour guide disetujui", "Akun Anda sudah terverifikasi. Anda kini dapat mempublikasikan jadwal tour."
	if req.Status == VerificationRejected {
		title, body = "Verifikasi tour guide ditolak", "Alasan: "+req.Note+". Silakan perbaiki dan ajukan ulang."
	}
	s.notify.Send(ctx, p.UserID, notification.Message{Type: notification.TypeAccount, Title: title, Body: body})
	return s.AdminGet(ctx, adminID, guideID)
}

func (s *Service) AdminSetCommission(ctx context.Context, adminID, guideID string, req CommissionRequest) (*AdminProfileView, error) {
	p, err := s.profile(ctx, guideID)
	if err != nil {
		return nil, err
	}
	var v any
	if req.CommissionRate != nil {
		v = decimal.NewFromFloat(*req.CommissionRate).Round(2)
	}
	if err := s.repo.UpdateProfile(ctx, p.ID, map[string]any{"commission_rate": v}); err != nil {
		return nil, apperr.Internal(err)
	}
	s.audit.Record(ctx, audit.Entry{ActorID: adminID, Action: "admin.set_guide_commission", TargetType: "tourguide", TargetID: guideID,
		Metadata: map[string]any{"commission_rate": req.CommissionRate}})
	return s.AdminGet(ctx, adminID, guideID)
}

// ---- user.AccountParticipant ----

func (s *Service) ExportUserData(ctx context.Context, userID string) (map[string]any, error) {
	p, err := s.repo.ProfileByUser(ctx, userID)
	if database.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v, err := s.ownView(ctx, p)
	if err != nil {
		return nil, err
	}
	bank, _ := s.bank(p)
	scheds, _, err := s.repo.ListSchedules(ctx, ScheduleFilter{TourguideID: p.ID, Limit: 1000})
	if err != nil {
		return nil, err
	}
	return map[string]any{"tour_guide_profile": v, "bank_account": bank, "tour_schedules": scheds}, nil
}

func (s *Service) CanDeleteUser(ctx context.Context, userID string) error {
	p, err := s.repo.ProfileByUser(ctx, userID)
	if database.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return apperr.Internal(err)
	}
	list, _, err := s.repo.ListSchedules(ctx, ScheduleFilter{TourguideID: p.ID, Statuses: []string{SchedulePublished, ScheduleFull}, UpcomingOnly: true, Limit: 1})
	if err != nil {
		return apperr.Internal(err)
	}
	if len(list) > 0 {
		return apperr.Unprocessable("HAS_UPCOMING_TOURS", "Batalkan semua jadwal tour mendatang sebelum menghapus akun.")
	}
	return nil
}

func (s *Service) AnonymizeUser(ctx context.Context, userID string) error {
	p, err := s.repo.ProfileByUser(ctx, userID)
	if database.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	docs, _ := s.repo.KYCDocs(ctx, p.ID)
	for _, d := range docs {
		_ = s.uploads.Delete(ctx, d.FileKey)
	}
	if err := database.Conn(ctx, s.db).Where("tourguide_id = ?", p.ID).Delete(&VerificationDocument{}).Error; err != nil {
		return err
	}
	return s.repo.UpdateProfile(ctx, p.ID, map[string]any{"bio": nil, "bank_account_encrypted": nil, "certifications": nil})
}
