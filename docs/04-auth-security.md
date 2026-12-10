# 04 — Authentication & Security

Melayani product.md §49–§51 (Access Control, Security, Privacy). Ini dokumen yang paling kritis untuk "siap production" — setiap endpoint di [03-api/](03-api/00-index.md) wajib comply ke sini.

> Diperbarui sesuai **keputusan wawancara 2026-10-19**: TOTP wajib untuk admin, email OTP, email verified sebelum booking, rate limit berbasis Redis, hapus akun + ekspor data (UU PDP).

## 1. JWT Flow

- **Access token:** JWT HS256 (*Default/Rekomendasi: HS256 cukup untuk single-service monolith, RS256 kalau nanti ada service lain yang perlu verify token tanpa share secret*), TTL default **15 menit** (`ACCESS_TOKEN_TTL`), payload: `{ sub: user_id, role, typ: "access", iat, exp }`. Status email verified tidak ada di token — dicek dari DB saat booking. Secret `JWT_ACCESS_SECRET` minimal 32 byte. Tidak menyimpan data sensitif di payload (payload JWT bisa dibaca siapa saja yang pegang token, hanya signature yang mencegah pemalsuan).
- **Refresh token:** random opaque string (bukan JWT), TTL **30 hari**, disimpan **hash** (SHA-256) di tabel `refresh_tokens` — kalau DB bocor, refresh token tidak bisa dipakai langsung.
- **Rotation:** setiap kali `POST /v1/auth/refresh` dipanggil, refresh token lama di-`revoked_at` dan refresh token baru diterbitkan dalam `family_id` yang sama (one-time-use). Kalau refresh token yang sudah revoked dipakai lagi → indikasi token dicuri → revoke **semua** refresh token user tersebut dan catat `audit_logs` (`action: auth.refresh_token_reuse_detected`).
- **Logout:** revoke family refresh token device tersebut (`logout`) atau semua (`logout-all`). Access token tetap valid sampai expired (trade-off stateless JWT) — makanya TTL access token dibuat pendek (15 menit).
- Semua endpoint protected memverifikasi JWT lewat middleware `Authenticate` (`internal/platform/middleware/middleware.go`), inject `user_id` + `role` ke request context. Saat akun dinonaktifkan/di-suspend, dihapus, atau berganti role, server menulis Redis key `user:revoked_before:{user_id}` (TTL = TTL access token + 1 menit) dan me-revoke refresh token; access token yang diterbitkan sebelum waktu itu ditolak `401 TOKEN_REVOKED`.
- **Admin TOTP (wajib):** login admin → `mfa_token` (JWT 5 menit, `typ=mfa`, hanya diterima `/auth/mfa/*`) → (`mfa/setup` bila belum enrol) → `mfa/verify` TOTP (RFC 6238, `pquerna/otp`, kode yang sudah dipakai di-blacklist di Redis 90 detik untuk cegah replay, maks 5 percobaan/5 menit) → baru access + refresh token diterbitkan. Karena admin tidak pernah mendapat access token tanpa TOTP, tidak ada claim `mfa` terpisah; route `/admin/*` cukup `RequireRole(admin)`. Secret TOTP terenkripsi AES-GCM.
- **Email OTP:** 6 digit dari `crypto/rand`, disimpan HMAC-SHA256 dengan key yang **diturunkan dari `ENCRYPTION_KEY`** (`HMAC(ENCRYPTION_KEY, "trevora-otp-v1")`, tidak ada env terpisah), TTL 10 menit, maks 5 percobaan, throttle kirim via Redis (1/menit, 5/jam per purpose).
- **Pembatasan login:** maks 10 percobaan per identifier per 15 menit (Redis) → `429 TOO_MANY_LOGIN_ATTEMPTS`; tidak ada kolom `locked_until`. Plus rate limit per IP untuk semua `/auth/*`.

## 2. Password & Data Sensitif

- Password: **bcrypt**, cost factor 12 (*Default/Rekomendasi*).
- Field terenkripsi AES-256-GCM (`passport_number_encrypted`, `bank_account_encrypted`, `totp_secret_encrypted`, `refunds.destination_account_encrypted`) memakai key dari env var `ENCRYPTION_KEY` (base64 dari tepat 32 byte, Railway secret). Format ciphertext `nonce || ciphertext` tanpa prefix versi — **belum ada mekanisme rotasi key** (*Default/Rekomendasi: tambahkan prefix versi + key lama sebelum rotasi pertama*). Enkripsi/dekripsi hanya di service layer lewat `internal/platform/crypto`.
- Field sensitif (passport, dokumen) **tidak pernah** di-log, termasuk di structured log `slog` — logger me-redact attribute yang key-nya mengandung `password`, `passport`, `token`, `authorization`, `secret`, `otp`, `code`, `bank_account`, `cookie`.

## 3. RBAC Matrix

Diturunkan langsung dari product.md §49. ✓ = boleh akses, Limited = akses dibatasi scope (lihat catatan), – = ditolak `403`.

| Fitur | Traveller | Tour Guide | Admin |
|---|---|---|---|
| Sign In/Sign Up\*\* | ✓ | ✓ | ✓ |
| Profile (sendiri) | ✓ | ✓ | ✓ |
| Explore Country/Destination | ✓ | ✓ | ✓ |
| Tourist Places | ✓ | ✓ | ✓ |
| Google Maps proxy | ✓ | ✓ | ✓ |
| AI Recommendation / AI Chat | ✓ | – | – |
| Document Checker (upload/analyze) | ✓ (sendiri) | – | – |
| Visa Information (read) | ✓ | – | ✓ (+ manage) |
| Passport Checker | ✓ (sendiri) | – | – |
| Search Tour Guide | ✓ | – | ✓ |
| Create/Edit Own Tour Schedule | – | ✓ (sendiri) | ✓ (semua) |
| Booking (create) | ✓ (email terverifikasi) | – | – (admin hanya monitoring & cancel) |
| Payment (instruksi, bukti transfer, rekening refund) | ✓ (sendiri) | – | ✓ (verifikasi approve/reject, refund, rekening platform) |
| View Registered Traveller\* | Limited | ✓\* | ✓ |
| Revenue | – | Own Earnings | ✓ |
| Traveller↔Guide / Traveller↔Admin Chat | ✓ | ✓ | ✓ |
| Guide↔Admin Chat | – | ✓ | ✓ |
| User Management | – | – | ✓ |
| Transaction Management (refund, payout) | – | – | ✓ |
| Trip & Itinerary | ✓ (sendiri) | Read-only trip yang punya booking confirmed/completed miliknya | ✓ (read) |
| Location sharing | ✓ (booking confirmed sendiri, sekitar waktu tour) | ✓ (booking schedule sendiri) | – |
| KYC & rekening bank | – | ✓ (sendiri) | ✓ (review) |
| System Settings | – | – | ✓ |

\*\* "Sign In" berlaku untuk ketiga role (admin login lewat endpoint sama, `role` ditentukan dari data `users` saat lookup, bukan dari input). "Sign Up" (self-registration publik) di [03-api/01-auth-user.md](03-api/01-auth-user.md) hanya dibuka untuk `traveller`/`tour_guide` — akun admin dibuat via seed/invite oleh admin lain, bukan form publik (keputusan implementasi, tidak mengubah hak "✓" admin untuk fitur Sign In secara keseluruhan sesuai tabel §49).

\* **Catatan penyelarasan dengan narasi spec:** tabel §49 menandai kolom Tour Guide "✓" untuk "View Traveller", tapi §37 secara eksplisit melarang data pribadi sensitif ditampilkan ke tour guide ("Informasi pribadi yang sensitif tidak boleh ditampilkan..."). Kedua bagian spec ini diselaraskan di desain endpoint `GET /v1/tour-schedules/{id}/registered-travellers` ([03-api/04-tourguide-booking.md](03-api/04-tourguide-booking.md)): tour guide tetap dapat **✓** mengakses endpoint ini (sesuai tabel), tapi field yang dikembalikan dibatasi ke nama/display name, jumlah peserta, status booking — bukan kontak/dokumen. "Limited" di kolom Traveller mengacu pada traveller bisa melihat sesama peserta tour yang sama secara terbatas (nama & status saja).

### 3.1 Sub-role admin (keputusan wawancara 2026-10-22)

Role `admin` dipecah menjadi preset sub-role (`users.admin_roles`, satu admin bisa punya beberapa). Sub-role disimpan di claim access token `adm` dan ikut ke ticket WebSocket; setiap perubahan sub-role me-revoke token user (`admin.change_admin_roles`). Matrix ada di `internal/platform/authn/permissions.go` dan diekspos ke dashboard lewat `GET /v1/me` (`admin_roles`, `permissions`).

| Sub-role | Permission |
|---|---|
| `super_admin` | semua, termasuk `admins.manage`, `settings.write`, `audit.read` |
| `finance` | `payments.read/write`, `refunds.write`, `payouts.write`, `revenue.read`, `bank_accounts.write`, `guides.read`, `guides.commission`, `bookings.read`, `users.read`, `schedules.read` |
| `support` | `support.chat`, `users.read`, `bookings.read`, `payments.read`, `documents.read/review`, `guides.read`, `schedules.read`, `trips.read` |
| `content` | `catalog.write`, `visa.read/write`, `schedules.read` |
| `ops` | `users.read/write`, `guides.read`, `guides.verify`, `schedules.read/write`, `bookings.read`, `bookings.cancel`, `documents.read/review`, `broadcasts.write`, `trips.read` |

Semua admin (tanpa permission khusus) boleh: overview, system activity, membaca settings, notifikasi & akun sendiri. Middleware `AdminPerm(perms...)` mewajibkan admin memiliki salah satu permission dan meloloskan role non-admin (dipakai juga di route bersama guide/traveller). Pengecekan tambahan di service: membuat/mengubah akun admin wajib `admins.manage`; minimal satu `super_admin` aktif harus tersisa; event chat support (`message:new` ke antrian admin) dan notifikasi bukti transfer hanya dikirim ke admin dengan `support.chat` / `payments.write`. Admin pertama (`migrate create-admin`) selalu `super_admin`.

**Implementasi:** middleware `RequireRole(roles ...string)` dipasang per route di method `Routes` tiap `handler.go` (route `/admin/*` lewat group di `internal/app/app.go`). Untuk kasus "Limited"/"Own Earnings" di atas, RBAC middleware saja tidak cukup — service layer **wajib** tambahan ownership/field-scoping check (contoh: `tour_schedules.tourguide_id == current_user.tourguide_profile.id`, atau filter kolom response) sebelum return data atau izinkan write.

## 4. Input Validation

- Semua request body divalidasi pakai `go-playground/validator` struct tags di layer DTO (`dto.go`), **sebelum** masuk ke service layer. Validasi gagal → `400` dengan detail field yang salah.
- Validasi khusus: email format, phone format (E.164), enum fields (`role`, `status`, dsb) divalidasi against daftar yang diizinkan, upload file divalidasi tipe MIME & ukuran max (misal 10MB untuk dokumen, 5MB untuk foto) sebelum generate presigned URL.

## 5. Rate Limiting

**Keputusan wawancara 2026-10-19:** rate limiter **berbasis Redis** sejak awal (fixed window, konsisten antar-instance). Nilai yang terpasang di kode:
- Semua route publik `/api/v1` (auth, `GET /ws`) → 120 request/menit/IP; semua route terautentikasi → 300 request/menit/user.
- `/auth/*` publik → tambahan 30 request/menit/IP (`/auth/refresh` 30/menit lagi); `email/*` & `change-password` 30/menit/user; per akun: login 10/15 menit per identifier, MFA 5/5 menit, reset password 10/jam, kirim OTP 1/menit + 5/jam.
- AI (`/ai/recommendations`, `/ai/chat`, `/trips/:id/itinerary/generate|regenerate`) → 10 request/menit + 200/hari per user; OCR `/documents/:id/analyze` → 20/jam per user.
- `POST /bookings` & `POST /bookings/:id/payment-proofs` → 20/jam per user; `/maps/*` → 60/menit per user; update lokasi → 30/menit per user.
- IP klien = `c.ClientIP()` Gin: dari header `CLIENT_IP_HEADER` bila diset, atau `X-Forwarded-For` hanya dari `TRUSTED_PROXIES` (lihat [08 §2](08-deployment-railway.md#2-environment-variables) — header Railway wajib diverifikasi di deployment).
- Bila Redis error: limiter **fail-open** (log warn) untuk semua endpoint.

## 6. API Authorization & Ownership Check

Pola wajib di tiap service layer yang mengakses resource milik user tertentu — ownership menjadi bagian query:
```go
func (s *Service) owned(ctx context.Context, travellerID, id string) (*Document, error) {
    var d Document
    // Ownership is part of the query: another user's id is indistinguishable from a missing one.
    err := s.conn(ctx).First(&d, "id = ? AND traveller_id = ?", id, travellerID).Error
    if database.IsNotFound(err) { return nil, ErrDocumentNotFound } // 404
    ...
}
```
Kode memakai `404` (bukan `403`) saat ownership gagal untuk dokumen, trip, booking, chat room, percakapan AI, dan schedule draft, supaya tidak mengonfirmasi ke attacker bahwa ID tersebut valid tapi "bukan milikmu" (hindari resource ID enumeration). `403` dipakai untuk kegagalan RBAC (role).

## 7. Verifikasi Pembayaran oleh Admin (menggantikan webhook)

Keputusan 2026-10-22: payment gateway Xendit dan webhook-nya dihapus. Prinsip #6 kini dipenuhi oleh verifikasi admin. Detail di [03-api/05-payment.md](03-api/05-payment.md).
- Tidak ada endpoint publik untuk pembayaran. Booking hanya menjadi `confirmed` lewat `POST /api/v1/admin/payments/{id}/approve`, yang berada di group `RequireRole(admin)`. Token admin hanya terbit setelah TOTP. Traveller yang memanggil endpoint admin → `403 FORBIDDEN`.
- Bukti transfer hanya bisa dilampirkan pemilik booking (`404` untuk booking orang lain) dengan `file_key` yang diterbitkan untuk dirinya sendiri (`422 INVALID_FILE_KEY`). File disimpan di `private/payment-proofs/` dan hanya dibuka lewat presigned GET 10 menit.
- Approve/reject mengunci baris payment (`SELECT ... FOR UPDATE`), sehingga approve paralel/ganda hanya mengonfirmasi booking sekali. Approve, reject, refund, dan penyelesaian refund dicatat di `audit_logs`.
- Sistem **tidak** mencocokkan otomatis `transferred_amount` dengan tagihan. Admin wajib mencocokkan bukti dengan mutasi rekening (nominal, nama pengirim, tanggal), karena bukti gambar mudah dipalsukan. *Default/Rekomendasi:* jangan approve hanya dari gambar bukti; selalu cek mutasi rekening.
- Rekening tujuan refund traveller (`refunds.destination_account_encrypted`) dienkripsi AES-256-GCM. Traveller hanya melihat nomor rekening ter-mask (4 digit terakhir). Admin melihat versi terdekripsi di `GET /admin/refunds`, dan setiap listing diaudit `admin.view_refund_accounts`.

## 8. Secure Document Storage (Cloudflare R2)

- Satu bucket (`R2_BUCKET_NAME`): object di prefix `private/` (dokumen traveller, KYC guide, lampiran chat) **tidak** boleh public-read; hanya `public/` (foto profil, foto katalog) yang diekspos lewat `R2_PUBLIC_BASE_URL`.
- Akses baca file privat: backend generate **presigned GET URL** (TTL 10 menit) hanya setelah ownership check lolos — client tidak pernah menyimpan URL R2 permanen.
- Akses tulis (upload): backend generate **presigned PUT URL** per request dengan object key yang dibentuk server (prefix milik user), `Content-Type` dan ukuran dikunci; backend baru insert row setelah client konfirmasi upload dan server memverifikasi object (HEAD) ada dengan ukuran/MIME sesuai.
- Dokumen KYC guide, lampiran chat, bukti transfer traveller (`private/payment-proofs/`) dan bukti transfer refund (`private/refund-proofs/`) juga di prefix `private/`. Ekspor data tidak disimpan ke storage (dikirim langsung di response).
- Ownership gagal untuk dokumen/KYC/passport → `404` (bukan 403) untuk mencegah enumerasi.

## 9. Audit Log

Dicatat (tabel `audit_logs`, dengan IP & `request_id`) untuk aksi admin yang mengubah state penting atau membuka data sensitif (antara lain `admin.change_user_status`, `admin.change_role`, `admin.create_user`, `admin.verify_tourguide`, `admin.set_guide_commission`, `admin.view_guide_kyc`, `admin.view_document`, `admin.review_document`, `admin.create/update/delete_visa_requirement`, `admin.update_setting`, `admin.create_payout`, `admin.payout_paid`, `admin.payout_cancelled`, `admin.create_bank_account`, `admin.update_bank_account`, `admin.delete_bank_account`, `admin.approve_payment`, `admin.approve_payment_late`, `admin.reject_payment`, `admin.view_refund_accounts`, `admin.complete_refund`, `admin.update_tour_schedule`, `admin.set_crowd_patterns`, CMS destinasi/tempat) dan event security/uang (`auth.login`, `auth.login_failed`, `auth.refresh_token_reuse_detected`, `auth.password_reset`, `auth.password_changed`, `auth.mfa_enabled`, `auth.mfa_failed`, `payment.refund_requested`, `payment.earning_clawback_required`, `refund.account_set`, `account.deleted`, `account.data_exported`, `guide.bank_account_updated`, `location.sharing_started`). Tidak untuk setiap GET request (terlalu noisy, cukup access log biasa via `slog`).

## 9.1 IP klien dari BFF admin dashboard

Dashboard admin memanggil API lewat BFF (Next.js di Vercel), sehingga koneksi ke backend berasal dari IP Vercel. BFF mengirim `X-Trevora-BFF-Secret` (= `BFF_SHARED_SECRET`) beserta `X-Trevora-Client-IP` dan `X-Trevora-Client-UA`; middleware `BFFClient` hanya mempercayai kedua header itu bila secret cocok (`subtle.ConstantTimeCompare`) dan IP valid. IP tersebut dipakai `reqctx` (audit log, `refresh_tokens.ip`), access log, dan rate limiter per IP (`middleware.ClientIP`). Tanpa secret yang benar header diabaikan, sehingga client biasa tidak bisa memalsukan IP.

## 10. HTTPS & Transport

Railway menyediakan TLS termination otomatis di edge — backend cukup pastikan tidak ada redirect ke `http://` manual, dan set header `Strict-Transport-Security`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer` di response.

## 11. CORS

Klien = mobile app (tidak butuh CORS) + **web admin dashboard**. `CORS_ALLOWED_ORIGINS` hanya berisi origin admin dashboard per environment; tidak ada wildcard.

## 12. Privasi data (UU PDP)

- **Ekspor data:** `GET /api/v1/me/export` mengembalikan JSON data pribadi secara sinkron — [03-api/01-auth-user.md](03-api/01-auth-user.md#privasi-data-uu-pdp--keputusan-wawancara-2026-10-19). Dicatat `account.data_exported`.
- **Hapus akun:** `POST /api/v1/me/delete` (dengan password) langsung anonymize PII + hapus file R2; catatan transaksi dipertahankan tanpa PII. Dicatat `account.deleted`.
- Log tidak boleh berisi PII sensitif; logger me-redact attribute sensitif (lihat §2).
