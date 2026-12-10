package app_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/zhafran/trevora-backend/internal/platform/authn"
	"github.com/zhafran/trevora-backend/internal/user"
)

var mailedCode = regexp.MustCompile(`\n(\d{6})\n`)

// lastCode returns the newest mailed code and its recipient.
func (e *env) lastCode() (to, code string) {
	e.t.Helper()
	e.mail.mu.Lock()
	defer e.mail.mu.Unlock()
	if len(e.mail.sent) == 0 {
		e.t.Fatal("no mail sent")
	}
	m := e.mail.sent[len(e.mail.sent)-1]
	found := mailedCode.FindStringSubmatch(m.Text)
	if found == nil {
		e.t.Fatalf("no code in %q", m.Text)
	}
	return m.To, found[1]
}

func (e *env) expect(status int, code, method, path, token string, body any) map[string]any {
	e.t.Helper()
	st, out := e.do(method, path, token, body)
	if st != status || errCode(out) != code {
		e.t.Fatalf("%s %s: got %d %q, want %d %q (%v)", method, path, st, errCode(out), status, code, out)
	}
	return data(out)
}

func TestAdminBackupEmailSecondFactor(t *testing.T) {
	e := setup(t)
	id, _ := e.user(authn.RoleAdmin)
	hash, err := user.HashPassword("kata-sandi-admin")
	if err != nil {
		t.Fatal(err)
	}
	e.exec("UPDATE users SET password_hash = ? WHERE id = ?", hash, id)
	own, backup := id+"@example.com", "cadangan-"+id[:6]+"@backup.example"

	login := func() map[string]any {
		t.Helper()
		return e.expect(200, "", "POST", "/api/v1/auth/login", "", map[string]any{"identifier": own, "password": "kata-sandi-admin"})
	}
	send := func(status int, code string, step map[string]any) map[string]any {
		t.Helper()
		return e.expect(status, code, "POST", "/api/v1/auth/mfa/email/send", "", map[string]any{"mfa_token": step["mfa_token"]})
	}

	// Before TOTP is enrolled there is no email route around enrolling it.
	first := login()
	if first["mfa_email_available"] == true {
		t.Fatal("email offered before enrollment")
	}
	send(422, "MFA_EMAIL_UNAVAILABLE", first)
	secret := e.expect(200, "", "POST", "/api/v1/auth/mfa/setup", "", map[string]any{"mfa_token": first["mfa_token"]})["secret"].(string)
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	session := e.expect(200, "", "POST", "/api/v1/auth/mfa/verify", "", map[string]any{"mfa_token": first["mfa_token"], "code": code})
	token := session["tokens"].(map[string]any)["access_token"].(string)
	send(422, "MFA_EMAIL_UNAVAILABLE", login())

	// Only the admin, with their password, can add an address, and it must differ from the account email.
	save := func(status int, errCodeWant, email, password string) {
		t.Helper()
		e.expect(status, errCodeWant, "POST", "/api/v1/me/mfa-email", token, map[string]any{"email": email, "current_password": password})
	}
	if got := e.expect(200, "", "GET", "/api/v1/me/mfa-email", token, nil); got["email"] != "" || got["verified"] != false {
		t.Fatalf("fresh status = %v", got)
	}
	_, traveller := e.user(authn.RoleTraveller)
	e.expect(403, "FORBIDDEN", "POST", "/api/v1/me/mfa-email", traveller, map[string]any{"email": backup, "current_password": "x"})
	save(401, "INVALID_PASSWORD", backup, "salah-sekali")
	save(422, "MFA_EMAIL_SAME", strings.ToUpper(own), "kata-sandi-admin")
	save(200, "", backup, "kata-sandi-admin")
	to, setupCode := e.lastCode()
	if to != backup {
		t.Fatalf("setup code sent to %q", to)
	}
	// A second change inside the cooldown leaves the pending address alone, so the code cannot verify another one.
	save(429, "OTP_COOLDOWN", "lain@backup.example", "kata-sandi-admin")
	if got := e.expect(200, "", "GET", "/api/v1/me/mfa-email", token, nil); got["email"] != backup || got["verified"] != false {
		t.Fatalf("pending status = %v", got)
	}
	send(422, "MFA_EMAIL_UNAVAILABLE", login())

	wrong := "000000"
	if setupCode == wrong {
		wrong = "111111"
	}
	e.expect(400, "INVALID_OTP", "POST", "/api/v1/me/mfa-email/verify", token, map[string]any{"code": wrong})
	e.expect(200, "", "POST", "/api/v1/me/mfa-email/verify", token, map[string]any{"code": setupCode})
	if got := e.expect(200, "", "GET", "/api/v1/me/mfa-email", token, nil); got["verified"] != true {
		t.Fatalf("verified status = %v", got)
	}
	// Other admins do not see the backup address.
	_, view := e.do("GET", "/api/v1/admin/users/"+id, e.admin, nil)
	if strings.Contains(toJSON(view), "backup.example") {
		t.Fatal("backup address leaked in the admin user view")
	}

	// Now it works as the second factor, once per code.
	step := login()
	if step["mfa_email_available"] != true {
		t.Fatal("email not offered")
	}
	sent := send(200, "", step)
	if sent["sent_to"] != "c***@backup.example" {
		t.Fatalf("masked = %v", sent["sent_to"])
	}
	to, loginCode := e.lastCode()
	if to != backup {
		t.Fatalf("login code sent to %q", to)
	}
	verify := func(status int, errCodeWant, code string) map[string]any {
		t.Helper()
		return e.expect(status, errCodeWant, "POST", "/api/v1/auth/mfa/verify", "",
			map[string]any{"mfa_token": step["mfa_token"], "code": code, "method": "email"})
	}
	wrong = "000000"
	if loginCode == wrong {
		wrong = "111111"
	}
	verify(400, "INVALID_OTP", wrong)
	if got := verify(200, "", loginCode); got["tokens"] == nil {
		t.Fatalf("no tokens: %v", got)
	}
	verify(400, "INVALID_OTP", loginCode)
}
