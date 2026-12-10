package app_test

import (
	"context"

	"github.com/google/uuid"
	"testing"
	"time"

	"github.com/zhafran/trevora-backend/internal/platform/authn"
)

func TestAdminSubRolePermissions(t *testing.T) {
	e := setup(t)
	_, finance := e.user(authn.RoleAdmin, authn.AdminFinance)
	_, content := e.user(authn.RoleAdmin, authn.AdminContent)

	if st, out := e.do("POST", "/api/v1/admin/countries", finance, map[string]any{"name": "X", "iso_code": "XXX", "iso2": "XX"}); st != 403 {
		t.Fatal("finance created a country", st, out)
	}
	if st, out := e.do("GET", "/api/v1/admin/payments", finance, nil); st != 200 {
		t.Fatal(st, out)
	}
	if st, out := e.do("GET", "/api/v1/admin/payments", content, nil); st != 403 {
		t.Fatal("content listed payments", st, out)
	}
	if st, out := e.do("PUT", "/api/v1/admin/settings/booking-hold-hours", finance, map[string]any{"hours": 12}); st != 403 {
		t.Fatal("finance changed settings", st, out)
	}
	// Every admin sees the overview.
	if st, out := e.do("GET", "/api/v1/admin/overview", content, nil); st != 200 {
		t.Fatal(st, out)
	}
	// Non-super admins cannot create admins, even with user write access.
	_, ops := e.user(authn.RoleAdmin, authn.AdminOps)
	body := map[string]any{"role": "admin", "admin_roles": []string{"finance"}, "name": "A", "email": uuid.NewString() + "@example.com", "password": "password-123"}
	if st, out := e.do("POST", "/api/v1/admin/users", ops, body); st != 403 {
		t.Fatal("ops created an admin", st, out)
	}
	if st, out := e.do("POST", "/api/v1/admin/users", e.admin, body); st != 201 || len(data(out)["admin_roles"].([]any)) != 1 {
		t.Fatal(st, out)
	}
	// Catalog photos need the content permission.
	if st, out := e.do("POST", "/api/v1/uploads/presign", finance, map[string]any{"purpose": "catalog_photo", "content_type": "image/png", "size_bytes": 100}); st != 403 {
		t.Fatal("finance presigned a catalog photo", st, out)
	}
}

func TestMeExposesAdminPermissions(t *testing.T) {
	e := setup(t)
	_, tok := e.user(authn.RoleAdmin, authn.AdminContent)
	st, out := e.do("GET", "/api/v1/me", tok, nil)
	if st != 200 {
		t.Fatal(st, out)
	}
	perms, _ := data(out)["permissions"].([]any)
	if len(perms) != len(authn.RolePermissions[authn.AdminContent]) {
		t.Fatalf("permissions = %v", perms)
	}
}

func TestChangeAdminRolesRevokesAndProtectsSuperAdmin(t *testing.T) {
	e := setup(t)
	superID, superTok := e.user(authn.RoleAdmin)
	otherID, otherTok := e.user(authn.RoleAdmin, authn.AdminFinance)
	time.Sleep(1100 * time.Millisecond) // revocation compares whole-second iat

	if st, out := e.do("PATCH", "/api/v1/admin/users/"+otherID+"/admin-roles", otherTok, map[string]any{"admin_roles": []string{"super_admin"}}); st != 403 {
		t.Fatal("finance escalated itself", st, out)
	}
	if st, out := e.do("PATCH", "/api/v1/admin/users/"+otherID+"/admin-roles", superTok, map[string]any{"admin_roles": []string{"support", "support"}}); st != 200 {
		t.Fatal(st, out)
	}
	if roles := e.val("SELECT admin_roles FROM users WHERE id = ?", otherID); roles != "support" {
		t.Fatal("roles", roles)
	}
	if st, out := e.do("GET", "/api/v1/me", otherTok, nil); st != 401 || errCode(out) != "TOKEN_REVOKED" {
		t.Fatal("old token still valid", st, out)
	}
	if st, out := e.do("PATCH", "/api/v1/admin/users/"+superID+"/admin-roles", superTok, map[string]any{"admin_roles": []string{"ops"}}); st != 422 {
		t.Fatal("removed own super admin", st, out)
	}
	if st, out := e.do("PATCH", "/api/v1/admin/users/"+otherID+"/admin-roles", superTok, map[string]any{"admin_roles": []string{}}); st != 400 {
		t.Fatal("empty roles accepted", st, out)
	}
}

func TestBroadcastToSegment(t *testing.T) {
	e := setup(t)
	_, ops := e.user(authn.RoleAdmin, authn.AdminOps)
	tid, _ := e.user(authn.RoleTraveller)
	other, _ := e.user(authn.RoleTraveller)
	e.exec(`INSERT INTO trips (id, traveller_id, country_id, title, start_date, end_date, status)
		VALUES (UUID(), ?, ?, 'Japan', CURDATE(), CURDATE(), 'upcoming')`, tid, e.jp)

	aud := map[string]any{"segment": "trip_country", "country_id": e.jp}
	st, out := e.do("POST", "/api/v1/admin/broadcasts/preview", ops, aud)
	if st != 200 || data(out)["recipient_count"].(float64) < 1 {
		t.Fatal(st, out)
	}
	if st, out := e.do("POST", "/api/v1/admin/broadcasts/preview", ops, map[string]any{"segment": "trip_country"}); st != 422 {
		t.Fatal("segment without country accepted", st, out)
	}
	st, out = e.do("POST", "/api/v1/admin/broadcasts", ops, map[string]any{"title": "Info Jepang", "body": "Cek visa Anda", "audience": aud})
	if st != 202 || data(out)["status"] != "queued" {
		t.Fatal(st, out)
	}
	id := data(out)["id"].(string)
	if err := e.app.Jobs.RunNow(context.Background(), "broadcast-dispatch"); err != nil {
		t.Fatal(err)
	}
	if s := e.val("SELECT status FROM broadcasts WHERE id = ?", id); s != "sent" {
		t.Fatal("status", s)
	}
	if n := e.val("SELECT COUNT(*) FROM notifications WHERE user_id = ? AND type = 'announcement'", tid); n != "1" {
		t.Fatal("target not notified", n)
	}
	if n := e.val("SELECT COUNT(*) FROM notifications WHERE user_id = ? AND type = 'announcement'", other); n != "0" {
		t.Fatal("non-target notified", n)
	}
	// Re-running is idempotent.
	e.exec("UPDATE broadcasts SET status = 'queued' WHERE id = ?", id)
	_ = e.app.Jobs.RunNow(context.Background(), "broadcast-dispatch")
	if n := e.val("SELECT COUNT(*) FROM notifications WHERE user_id = ? AND type = 'announcement'", tid); n != "1" {
		t.Fatal("duplicate notification", n)
	}
}

func TestBFFForwardedClientIP(t *testing.T) {
	e := setup(t)
	uid, _ := e.user(authn.RoleTraveller)
	if st, out := e.do("PATCH", "/api/v1/admin/users/"+uid, e.admin, map[string]any{"name": "Renamed"},
		"X-Trevora-BFF-Secret", "wrong", "X-Trevora-Client-IP", "203.0.113.9"); st != 200 {
		t.Fatal(st, out)
	}
	if st, out := e.do("PATCH", "/api/v1/admin/users/"+uid, e.admin, map[string]any{"status": "suspended"},
		"X-Trevora-BFF-Secret", testBFFSecret, "X-Trevora-Client-IP", "198.51.100.7"); st != 200 {
		t.Fatal(st, out)
	}
	if ip := e.val("SELECT ip FROM audit_logs WHERE action = 'admin.change_user_status' AND target_id = ?", uid); ip != "198.51.100.7" {
		t.Fatal("audit ip", ip)
	}
	if n := e.val("SELECT COUNT(*) FROM audit_logs WHERE ip = '203.0.113.9'"); n != "0" {
		t.Fatal("untrusted forwarded IP was used")
	}
}

func TestProofAlertOnlyReachesPaymentAdmins(t *testing.T) {
	e := setup(t)
	fin, _ := e.user(authn.RoleAdmin, authn.AdminFinance)
	content, _ := e.user(authn.RoleAdmin, authn.AdminContent)
	sched, _, _ := e.schedule(72*time.Hour, 5, "100000")
	tid, tok := e.user(authn.RoleTraveller)
	bid := e.createBooking(sched, tok, 1)
	e.submitProof(bid, tid, tok)
	if n := e.val("SELECT COUNT(*) FROM notifications WHERE user_id = ? AND type = 'account'", fin); n != "1" {
		t.Fatal("finance not alerted", n)
	}
	if n := e.val("SELECT COUNT(*) FROM notifications WHERE user_id = ?", content); n != "0" {
		t.Fatal("content admin alerted", n)
	}
}
