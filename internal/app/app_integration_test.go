package app_test

// Integration tests run the whole HTTP app against real MySQL and Redis. They are skipped unless
// TEST_DATABASE_URL and TEST_REDIS_URL are set (CI sets both; locally: make deps-up).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/zhafran/trevora-backend/internal/ai"
	"github.com/zhafran/trevora-backend/internal/app"
	"github.com/zhafran/trevora-backend/internal/notification"
	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/platform/cache"
	"github.com/zhafran/trevora-backend/internal/platform/config"
	"github.com/zhafran/trevora-backend/internal/platform/database"
	"github.com/zhafran/trevora-backend/internal/platform/mailer"
	"github.com/zhafran/trevora-backend/internal/platform/storage"
	"github.com/zhafran/trevora-backend/seeds"
)

const testBFFSecret = "test-bff-secret-test-bff-secret-0123"

type env struct {
	t      *testing.T
	srv    *httptest.Server
	db     *gorm.DB
	rdb    *redis.Client
	issuer *authn.Issuer
	store  *memStorage
	app    *app.App
	admin  string
	mail   *capture
	bank   string
	jp, id string
}

func setup(t *testing.T) *env {
	t.Helper()
	dbURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" {
		t.Skip("TEST_DATABASE_URL / TEST_REDIS_URL not set")
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := database.Migrate(dbURL, log); err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(dbURL, log)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := seeds.Countries(ctx, db); err != nil {
		t.Fatal(err)
	}
	rdb, err := cache.Open(ctx, redisURL)
	if err != nil {
		t.Fatal(err)
	}
	rdb.FlushDB(ctx)
	cfg := &config.Config{
		Env: "test", PublicBaseURL: "http://test", JWTAccessSecret: []byte("test-secret-test-secret-test-secret!!"),
		AccessTokenTTL: 15 * time.Minute, RefreshTokenTTL: time.Hour, EncryptionKey: []byte("0123456789abcdef0123456789abcdef"),
		BFFSharedSecret: testBFFSecret,
	}
	store := &memStorage{objs: map[string]string{}}
	mail := &capture{}
	a, err := app.New(ctx, cfg, log, db, rdb, app.Dependencies{
		Mailer: mail, Pusher: notification.LogPusher{L: log}, AI: ai.Unconfigured{}, Storage: store,
	})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, srv: httptest.NewServer(a.Handler), db: db, rdb: rdb, issuer: authn.NewIssuer(cfg.JWTAccessSecret, cfg.AccessTokenTTL), store: store, app: a, mail: mail}
	t.Cleanup(e.srv.Close)
	db.Raw("SELECT id FROM countries WHERE iso_code = 'JPN'").Scan(&e.jp)
	db.Raw("SELECT id FROM countries WHERE iso_code = 'IDN'").Scan(&e.id)
	_, e.admin = e.user(authn.RoleAdmin)
	return e
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	if err := e.db.Exec(q, args...).Error; err != nil {
		e.t.Fatal(err)
	}
}

// user creates an active user; admins are super_admin unless adminRoles is given.
func (e *env) user(role string, adminRoles ...string) (id, token string) {
	id = uuid.NewString()
	if role == authn.RoleAdmin && len(adminRoles) == 0 {
		adminRoles = []string{authn.AdminSuper}
	}
	var set any
	if len(adminRoles) > 0 {
		set = strings.Join(adminRoles, ",")
	}
	e.exec(`INSERT INTO users (id, email, password_hash, role, admin_roles, status, name, email_verified_at, country_of_origin_id)
		VALUES (?, ?, 'x', ?, ?, 'active', ?, UTC_TIMESTAMP(3), ?)`, id, id+"@example.com", role, set, "User "+id[:6], e.id)
	if role == authn.RoleTraveller {
		e.exec("INSERT INTO traveller_profiles (id, user_id) VALUES (?, ?)", uuid.NewString(), id)
	}
	tok, _, err := e.issuer.IssueAccess(id, role, adminRoles)
	if err != nil {
		e.t.Fatal(err)
	}
	return id, tok
}

// schedule creates a verified guide with a published tour starting `in` from now.
func (e *env) schedule(in time.Duration, capacity int, price string) (scheduleID, guideProfileID, guideToken string) {
	gid, gtok := e.user(authn.RoleTourGuide)
	guideProfileID = uuid.NewString()
	e.exec(`INSERT INTO tourguide_profiles (id, user_id, currency, verification_status, commission_rate) VALUES (?, ?, 'IDR', 'verified', 10)`, guideProfileID, gid)
	dest := uuid.NewString()
	e.exec("INSERT INTO destinations (id, country_id, name) VALUES (?, ?, 'Tokyo')", dest, e.jp)
	start := time.Now().UTC().Add(in).Truncate(time.Minute)
	scheduleID = uuid.NewString()
	e.exec(`INSERT INTO tour_schedules (id, tourguide_id, destination_id, title, date, start_time, end_time, timezone, starts_at, ends_at,
		capacity, price, currency, status) VALUES (?, ?, ?, 'Tour', ?, ?, ?, 'UTC', ?, ?, ?, ?, 'IDR', 'published')`,
		scheduleID, guideProfileID, dest, start.Format(time.DateOnly), start.Format("15:04:05"), start.Add(time.Hour).Format("15:04:05"),
		start, start.Add(time.Hour), capacity, price)
	return scheduleID, guideProfileID, gtok
}

func (e *env) do(method, path, token string, body any, headers ...string) (int, map[string]any) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, r)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func data(m map[string]any) map[string]any { d, _ := m["data"].(map[string]any); return d }

func errCode(m map[string]any) string {
	if e, ok := m["error"].(map[string]any); ok {
		return fmt.Sprint(e["code"])
	}
	return ""
}

// capture keeps the mail the app would have sent.
type capture struct {
	mu   sync.Mutex
	sent []mailer.Message
}

func (c *capture) Send(_ context.Context, m mailer.Message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, m)
	return nil
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// memStorage stands in for R2: "uploaded" objects are registered with put.
type memStorage struct {
	mu   sync.Mutex
	objs map[string]string // key -> content type
}

func (m *memStorage) put(key, ct string) { m.mu.Lock(); m.objs[key] = ct; m.mu.Unlock() }
func (m *memStorage) PresignPut(_ context.Context, key, _ string, _ int64, _ time.Duration) (string, error) {
	return "http://storage/" + key, nil
}
func (m *memStorage) PresignGet(_ context.Context, key string, _ time.Duration) (string, error) {
	return "http://storage/" + key, nil
}
func (m *memStorage) Head(_ context.Context, key string) (*storage.ObjectInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ct, ok := m.objs[key]
	if !ok {
		return nil, storage.ErrObjectNotFound
	}
	return &storage.ObjectInfo{Size: 1024, ContentType: ct}, nil
}
func (m *memStorage) Delete(context.Context, string) error { return nil }
func (m *memStorage) PublicURL(key string) string          { return "" }

// proof registers an uploaded transfer proof owned by userID and returns its key.
func (e *env) proof(userID string) string {
	key := "private/payment-proofs/" + userID + "/" + uuid.NewString() + ".png"
	e.store.put(key, "image/png")
	return key
}

func (e *env) bankAccount() string {
	if e.bank == "" {
		e.bank = uuid.NewString()
		e.exec("INSERT INTO platform_bank_accounts (id, bank_name, account_number, account_holder, currency) VALUES (?, 'BCA', '123', 'PT Trevora', 'IDR')", e.bank)
	}
	return e.bank
}

// createBooking books n seats and returns the booking id.
func (e *env) createBooking(scheduleID, token string, n int) string {
	e.t.Helper()
	st, out := e.do("POST", "/api/v1/bookings", token, map[string]any{"tour_schedule_id": scheduleID, "participant_count": n})
	if st != 201 {
		e.t.Fatalf("create booking: %d %v", st, out)
	}
	return data(out)["booking"].(map[string]any)["id"].(string)
}

// submitProof uploads a transfer proof for the booking and returns the payment id.
func (e *env) submitProof(bookingID, travellerID, token string) string {
	e.t.Helper()
	st, out := e.do("POST", "/api/v1/bookings/"+bookingID+"/payment-proofs", token, map[string]any{
		"bank_account_id": e.bankAccount(), "file_key": e.proof(travellerID), "sender_name": "Siti", "sender_bank": "Mandiri",
		"transferred_amount": 1, "transfer_date": time.Now().UTC().Format(time.DateOnly)})
	if st != 201 {
		e.t.Fatalf("submit proof: %d %v", st, out)
	}
	return data(out)["id"].(string)
}

func (e *env) approve(paymentID string) (int, map[string]any) {
	return e.do("POST", "/api/v1/admin/payments/"+paymentID+"/approve", e.admin, nil)
}

// bookAndPay creates a booking, submits a proof and has an admin approve it.
func (e *env) bookAndPay(scheduleID, travellerID, token string, n int) (string, string) {
	e.t.Helper()
	bid := e.createBooking(scheduleID, token, n)
	pid := e.submitProof(bid, travellerID, token)
	if st, out := e.approve(pid); st != 200 {
		e.t.Fatalf("approve: %d %v", st, out)
	}
	return bid, pid
}

func (e *env) val(q string, args ...any) string {
	var v string
	e.db.Raw(q, args...).Scan(&v)
	return v
}

func TestConcurrentBookingsNeverOverbook(t *testing.T) {
	e := setup(t)
	sched, _, _ := e.schedule(72*time.Hour, 3, "100000")
	var wg sync.WaitGroup
	var mu sync.Mutex
	created, full := 0, 0
	for i := 0; i < 12; i++ {
		_, tok := e.user(authn.RoleTraveller)
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, out := e.do("POST", "/api/v1/bookings", tok, map[string]any{"tour_schedule_id": sched, "participant_count": 1})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case st == 201:
				created++
			case errCode(out) == "BOOKING_SLOT_FULL":
				full++
			default:
				t.Errorf("unexpected %d %v", st, out)
			}
		}()
	}
	wg.Wait()
	var booked int
	var status string
	e.db.Raw("SELECT booked_count FROM tour_schedules WHERE id = ?", sched).Scan(&booked)
	e.db.Raw("SELECT status FROM tour_schedules WHERE id = ?", sched).Scan(&status)
	if created != 3 || full != 9 || booked != 3 || status != "full" {
		t.Fatalf("created=%d full=%d booked_count=%d status=%s", created, full, booked, status)
	}
}

func TestApproveIsIdempotentUnderConcurrency(t *testing.T) {
	e := setup(t)
	sched, _, _ := e.schedule(72*time.Hour, 5, "200000")
	tid, tok := e.user(authn.RoleTraveller)
	bid := e.createBooking(sched, tok, 2)
	pid := e.submitProof(bid, tid, tok)
	if st := e.val("SELECT status FROM bookings WHERE id = ?", bid); st != "awaiting_verification" {
		t.Fatal(st)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); e.approve(pid) }()
	}
	wg.Wait()
	earnings := e.val("SELECT COUNT(*) FROM guide_earnings WHERE booking_id = ?", bid)
	notes := e.val("SELECT COUNT(*) FROM notifications WHERE user_id = ? AND type = 'payment_success'", tid)
	net := e.val("SELECT net_amount FROM guide_earnings WHERE booking_id = ?", bid)
	status := e.val("SELECT status FROM bookings WHERE id = ?", bid)
	if earnings != "1" || notes != "1" || status != "confirmed" || net != "360000.00" {
		t.Fatalf("earnings=%s notifications=%s status=%s net=%s", earnings, notes, status, net)
	}
}

func TestRejectReopensBookingWithExtendedHold(t *testing.T) {
	e := setup(t)
	sched, _, _ := e.schedule(72*time.Hour, 5, "100000")
	tid, tok := e.user(authn.RoleTraveller)
	bid := e.createBooking(sched, tok, 1)
	e.exec("UPDATE bookings SET hold_expires_at = ? WHERE id = ?", time.Now().UTC().Add(10*time.Minute), bid)
	pid := e.submitProof(bid, tid, tok)
	st, out := e.do("POST", "/api/v1/admin/payments/"+pid+"/reject", e.admin, map[string]any{"reason": "nominal tidak sesuai"})
	if st != 200 {
		t.Fatal(st, out)
	}
	var hold time.Time
	e.db.Raw("SELECT hold_expires_at FROM bookings WHERE id = ?", bid).Scan(&hold)
	if s := e.val("SELECT status FROM bookings WHERE id = ?", bid); s != "pending" || time.Until(hold) < 5*time.Hour {
		t.Fatalf("status=%s hold in %v", s, time.Until(hold))
	}
	if st, out := e.approve(pid); errCode(out) != "PAYMENT_NOT_UNDER_REVIEW" {
		t.Fatal("rejected payment approved", st, out)
	}
	pid2 := e.submitProof(bid, tid, tok) // re-upload works
	if st, _ := e.approve(pid2); st != 200 {
		t.Fatal(st)
	}
}

func TestProofUnderReviewKeepsSeatsPastHold(t *testing.T) {
	e := setup(t)
	sched, _, _ := e.schedule(72*time.Hour, 2, "100000")
	tid, tok := e.user(authn.RoleTraveller)
	_, tok2 := e.user(authn.RoleTraveller)
	reviewed := e.createBooking(sched, tok, 1)
	e.submitProof(reviewed, tid, tok)
	unpaid := e.createBooking(sched, tok2, 1)
	e.exec("UPDATE bookings SET hold_expires_at = ? WHERE id IN (?, ?)", time.Now().UTC().Add(-time.Minute), reviewed, unpaid)
	if err := e.app.Jobs.RunNow(context.Background(), "booking-expire-holds"); err != nil {
		t.Fatal(err)
	}
	a, b := e.val("SELECT status FROM bookings WHERE id = ?", reviewed), e.val("SELECT status FROM bookings WHERE id = ?", unpaid)
	if a != "awaiting_verification" || b != "cancelled" || e.val("SELECT booked_count FROM tour_schedules WHERE id = ?", sched) != "1" {
		t.Fatalf("under review=%s unpaid=%s", a, b)
	}
}

func TestLateCancellationRefundsHalfManually(t *testing.T) {
	e := setup(t)
	// 3 days ahead: the default policy refunds 50%.
	sched, _, _ := e.schedule(72*time.Hour, 5, "100000")
	tid, tok := e.user(authn.RoleTraveller)
	bid, pid := e.bookAndPay(sched, tid, tok, 2)
	if st, out := e.do("POST", "/api/v1/bookings/"+bid+"/cancel", tok, map[string]any{"reason": "sakit"}); errCode(out) != "REFUND_ACCOUNT_REQUIRED" {
		t.Fatal("cancel without refund account accepted", st, out)
	}
	acct := map[string]any{"bank_name": "BRI", "account_number": "9876543210", "account_holder": "Siti"}
	if st, out := e.do("POST", "/api/v1/bookings/"+bid+"/cancel", tok, map[string]any{"reason": "sakit", "refund_account": acct}); st != 200 {
		t.Fatal(st, out)
	}
	if raw := e.val("SELECT HEX(destination_account_encrypted) FROM refunds WHERE booking_id = ?", bid); raw == "" || strings.Contains(raw, "39383736") {
		t.Fatal("refund account not encrypted")
	}
	st, out := e.do("GET", "/api/v1/admin/refunds?status=pending", e.admin, nil)
	list, _ := out["data"].([]any)
	if st != 200 || len(list) == 0 {
		t.Fatal(st, out)
	}
	rf := list[0].(map[string]any)
	if rf["amount"] != "100000" || rf["destination_account"].(map[string]any)["account_number"] != "9876543210" {
		t.Fatal(rf)
	}
	if st, out := e.do("POST", "/api/v1/admin/refunds/"+rf["id"].(string)+"/complete", e.admin, map[string]any{"reference": "TRF-001"}); st != 200 {
		t.Fatal(st, out)
	}
	pstatus := e.val("SELECT status FROM payments WHERE id = ?", pid)
	refunded := e.val("SELECT refunded_amount FROM payments WHERE id = ?", pid)
	net := e.val("SELECT net_amount FROM guide_earnings WHERE booking_id = ?", bid)
	bstatus := e.val("SELECT status FROM bookings WHERE id = ?", bid)
	booked := e.val("SELECT booked_count FROM tour_schedules WHERE id = ?", sched)
	// Paid 200000, refunded 100000, platform keeps 10% of the retained 100000.
	if pstatus != "partially_refunded" || refunded != "100000.00" || net != "90000.00" || bstatus != "refunded" || booked != "0" {
		t.Fatalf("payment=%s refunded=%s net=%s booking=%s booked=%s", pstatus, refunded, net, bstatus, booked)
	}
}

func TestPaymentReviewIsAdminOnlyAndProofOwnerChecked(t *testing.T) {
	e := setup(t)
	sched, _, _ := e.schedule(72*time.Hour, 5, "100000")
	tid, tok := e.user(authn.RoleTraveller)
	otherID, _ := e.user(authn.RoleTraveller)
	bid := e.createBooking(sched, tok, 1)
	st, out := e.do("POST", "/api/v1/bookings/"+bid+"/payment-proofs", tok, map[string]any{
		"bank_account_id": e.bankAccount(), "file_key": e.proof(otherID), "sender_name": "Siti", "sender_bank": "BCA",
		"transferred_amount": 100000, "transfer_date": time.Now().UTC().Format(time.DateOnly)})
	if errCode(out) != "INVALID_FILE_KEY" {
		t.Fatal("proof owned by another user accepted", st, out)
	}
	pid := e.submitProof(bid, tid, tok)
	if st, _ := e.do("POST", "/api/v1/admin/payments/"+pid+"/approve", tok, nil); st != 403 {
		t.Fatal("traveller approved own payment", st)
	}
}

func TestDocumentsAreOwnerOnly(t *testing.T) {
	e := setup(t)
	owner, ownerTok := e.user(authn.RoleTraveller)
	_, otherTok := e.user(authn.RoleTraveller)
	_, guideTok := e.user(authn.RoleTourGuide)
	doc := uuid.NewString()
	e.exec("INSERT INTO documents (id, traveller_id, type, file_key, status) VALUES (?, ?, 'passport', 'private/documents/x/y.png', 'uploaded')", doc, owner)
	for _, tc := range []struct {
		tok  string
		want int
	}{{otherTok, 404}, {guideTok, 403}} {
		if st, out := e.do("GET", "/api/v1/documents/"+doc, tc.tok, nil); st != tc.want {
			t.Fatalf("got %d %v want %d", st, out, tc.want)
		}
	}
	if st, out := e.do("PATCH", "/api/v1/documents/"+doc, otherTok, map[string]any{"confirmed": true}); st != 404 {
		t.Fatal(st, out)
	}
	if st, _ := e.do("GET", "/api/v1/documents", ownerTok, nil); st != 200 {
		t.Fatal(st)
	}
}

func TestRevokedTokensAndRoleChange(t *testing.T) {
	e := setup(t)
	adminID, adminTok := e.user(authn.RoleAdmin)
	uid, utok := e.user(authn.RoleTraveller)
	if st, _ := e.do("GET", "/api/v1/me", utok, nil); st != 200 {
		t.Fatal(st)
	}
	time.Sleep(1100 * time.Millisecond) // revocation compares whole-second iat
	if st, out := e.do("PATCH", "/api/v1/admin/users/"+uid, adminTok, map[string]any{"status": "suspended"}); st != 200 {
		t.Fatal(st, out)
	}
	if st, out := e.do("GET", "/api/v1/me", utok, nil); st != 401 || errCode(out) != "TOKEN_REVOKED" {
		t.Fatal(st, out)
	}
	if st, out := e.do("PATCH", "/api/v1/admin/users/"+adminID+"/role", adminTok, map[string]any{"role": "traveller"}); st != 422 {
		t.Fatal("admin changed own role", st, out)
	}
}

func TestLateCancellationEarningReleasedAfterTour(t *testing.T) {
	e := setup(t)
	// 24h ahead: the default policy refunds 0%, so the guide keeps their share.
	sched, _, _ := e.schedule(24*time.Hour, 5, "100000")
	tid, tok := e.user(authn.RoleTraveller)
	bid, _ := e.bookAndPay(sched, tid, tok, 1)
	if st, out := e.do("POST", "/api/v1/bookings/"+bid+"/cancel", tok, map[string]any{"reason": "batal"}); st != 200 {
		t.Fatal(st, out)
	}
	if n := e.val("SELECT COUNT(*) FROM refunds WHERE booking_id = ?", bid); n != "0" {
		t.Fatal("0% tier created a refund")
	}
	// Tour ends: move the schedule into the past and run the completion job.
	e.exec("UPDATE tour_schedules SET starts_at = ?, ends_at = ? WHERE id = ?", time.Now().UTC().Add(-2*time.Hour), time.Now().UTC().Add(-time.Hour), sched)
	if err := e.app.Jobs.RunNow(context.Background(), "booking-complete-tours"); err != nil {
		t.Fatal(err)
	}
	if st, net := e.val("SELECT status FROM guide_earnings WHERE booking_id = ?", bid), e.val("SELECT net_amount FROM guide_earnings WHERE booking_id = ?", bid); st != "available" || net != "90000.00" {
		t.Fatalf("earning status=%s net=%s", st, net)
	}
}

func TestPartialGoodwillRefundKeepsBookingConfirmed(t *testing.T) {
	e := setup(t)
	sched, _, _ := e.schedule(72*time.Hour, 5, "100000")
	tid, tok := e.user(authn.RoleTraveller)
	bid, pid := e.bookAndPay(sched, tid, tok, 1)
	acct := map[string]any{"bank_name": "BRI", "account_number": "111222", "account_holder": "Siti"}
	if st, out := e.do("POST", "/api/v1/admin/payments/"+pid+"/refund", e.admin, map[string]any{"percent": 20, "reason": "kompensasi", "refund_account": acct}); st != 200 {
		t.Fatal(st, out)
	}
	rid := e.val("SELECT id FROM refunds WHERE booking_id = ?", bid)
	if st, out := e.do("POST", "/api/v1/admin/refunds/"+rid+"/complete", e.admin, map[string]any{"reference": "GW-1"}); st != 200 {
		t.Fatal(st, out)
	}
	if b, p, seats := e.val("SELECT status FROM bookings WHERE id = ?", bid), e.val("SELECT status FROM payments WHERE id = ?", pid),
		e.val("SELECT booked_count FROM tour_schedules WHERE id = ?", sched); b != "confirmed" || p != "partially_refunded" || seats != "1" {
		t.Fatalf("booking=%s payment=%s seats=%s", b, p, seats)
	}
}
