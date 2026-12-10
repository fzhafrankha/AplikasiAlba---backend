package auth

import (
	"strings"
	"testing"

	"github.com/zhafran/trevora-backend/internal/user"
)

func TestOTPEmail(t *testing.T) {
	u := &user.User{Name: `<b>Sari</b>`, Email: "sari@example.test"}
	for _, tc := range []struct{ purpose, subject, heading string }{
		{PurposeResetPassword, "Kode reset password Trevora", "Atur ulang kata sandi"},
		{PurposeVerifyEmail, "Kode verifikasi email Trevora", "Verifikasi email"},
	} {
		m := otpEmail(u, tc.purpose, "482913")
		if m.To != u.Email || m.Subject != tc.subject {
			t.Fatalf("%s: to %q subject %q", tc.purpose, m.To, m.Subject)
		}
		for _, want := range []string{"<!DOCTYPE html>", "TREVORA", tc.heading, ">482913<", "10 menit", "&lt;b&gt;Sari&lt;/b&gt;"} {
			if !strings.Contains(m.HTML, want) {
				t.Errorf("%s: HTML lacks %q", tc.purpose, want)
			}
		}
		if strings.Contains(m.HTML, "<b>Sari") || strings.Contains(m.HTML, "%!") {
			t.Errorf("%s: unescaped name or broken format verb", tc.purpose)
		}
		for _, want := range []string{"482913", "10 menit"} {
			if !strings.Contains(m.Text, want) {
				t.Errorf("%s: text lacks %q", tc.purpose, want)
			}
		}
	}
}
