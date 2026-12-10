# API — Auth, User & Profile

Lihat konvensi umum di [00-index.md](00-index.md). Detail JWT & RBAC matrix ada di [04-auth-security.md](../04-auth-security.md). Kode: `internal/auth/handler.go`, `internal/user/handler.go`, `internal/notification/handler.go`, `internal/upload/upload.go`.

## Daftar endpoint

Path relatif terhadap `/api/v1`.

| Method | Path | Role | Keterangan |
|---|---|---|---|
| POST | `/auth/register` | publik | daftar traveller / tour_guide |
| POST | `/auth/login` | publik | |
| POST | `/auth/mfa/setup` | publik (pakai `mfa_token`) | admin: buat secret TOTP |
| POST | `/auth/mfa/verify` | publik (pakai `mfa_token`) | admin: verifikasi TOTP → token pair |
| POST | `/auth/refresh` | publik (pakai refresh token) | rotasi refresh token |
| POST | `/auth/forgot-password` | publik | kirim OTP reset |
| POST | `/auth/reset-password` | publik | |
| POST | `/auth/logout` | semua (Bearer) | revoke family refresh token device ini |
| POST | `/auth/logout-all` | semua | revoke semua sesi |
| POST | `/auth/email/send-verification` | semua | kirim (ulang) OTP verifikasi email |
| POST | `/auth/email/verify` | semua | |
| POST | `/auth/change-password` | semua | |
| GET | `/me` | semua | profil + profil role |
| PATCH | `/me` | semua | |
| PATCH | `/me/traveller-profile` | traveller | |
| GET | `/me/export` | semua | ekspor data pribadi (JSON, sinkron) |
| POST | `/me/delete` | traveller, tour_guide (admin ditolak di service) | hapus akun (anonymize) |
| POST | `/me/fcm-token` | semua | register device token push |
| DELETE | `/me/fcm-token` | semua | |
| POST | `/uploads/presign` | semua (role dicek per `purpose`) | presigned PUT R2 |

Endpoint profil tour guide (`/me/tourguide-profile*`, `/me/tour-schedules`, `/me/dashboard`, `/me/earnings`) ada di [04-tourguide-booking.md](04-tourguide-booking.md) dan [05-payment.md](05-payment.md); `/me/passport-status` di [06-document-visa-passport.md](06-document-visa-passport.md). Endpoint admin user (`/admin/users*`) ada di [08-admin.md](08-admin.md).

**Rate limit:** semua `/auth/*` publik 30 request/menit per IP (longgar karena CGNAT operator seluler; proteksi brute-force utama ada di service), `/auth/refresh` tambahan 30/menit. `email/*` dan `change-password` 30/menit per user. Di service: login 10 percobaan/15 menit per identifier (`429 TOO_MANY_LOGIN_ATTEMPTS`), MFA 5 percobaan/5 menit per admin (`429 TOO_MANY_MFA_ATTEMPTS`), reset password 10/jam per akun, kirim OTP 1/menit (`429 OTP_COOLDOWN`) dan 5/jam per purpose (`429 OTP_LIMIT`).

## Auth

### `POST /v1/auth/register`
**Auth:** none · **Role:** `traveller` atau `tour_guide` (admin dibuat lewat `migrate create-admin` atau `POST /v1/admin/users`, tidak self-register — lihat [08-admin.md](08-admin.md))

Request:
```json
{
  "role": "traveller",
  "name": "Siti Aminah",
  "email": "siti@example.com",
  "phone_number": "+6281234567890",
  "password": "min-8-char",
  "country_of_origin_id": "uuid",
  "date_of_birth": "1995-04-12",
  "preferred_language": "id"
}
```
Wajib: `role`, `name`, `email`, `password` (8–72 karakter). `phone_number` E.164, `preferred_language` tag BCP 47 (default `id`).

Response `201`:
```json
{ "user": { "id": "uuid", "email": "...", "role": "traveller", "email_verified": false, "mfa_enabled": false, "...": "..." },
  "tokens": { "access_token": "...", "access_token_expires_at": "...", "refresh_token": "...", "refresh_token_expires_at": "...", "token_type": "Bearer" },
  "mfa_required": false }
```
Password di-hash bcrypt. `409 EMAIL_ALREADY_REGISTERED` / `409 PHONE_ALREADY_REGISTERED`; negara tidak ada → `422 INVALID_COUNTRY`. Setelah register, OTP verifikasi email otomatis dikirim lewat **SMTP** (kegagalan kirim tidak menggagalkan register). Profil role dibuat otomatis (`traveller_profiles` / `tourguide_profiles` dengan `verification_status=unsubmitted`).

> **Keputusan wawancara 2026-10-19:** verifikasi hanya via **email OTP**; verifikasi nomor HP ditunda. Keputusan 2026-10-22: email dikirim lewat **SMTP** (Gmail + App Password, menggantikan Resend). Bila `SMTP_USERNAME` kosong di development, email (termasuk kode OTP) hanya dicetak ke log. Konfigurasi & batas kirim di [05-integrations.md](../05-integrations.md#email-smtp-gmail). Akun langsung `active`, tetapi traveller **wajib** email terverifikasi sebelum booking (`403 EMAIL_NOT_VERIFIED`).

### `POST /v1/auth/email/send-verification`
**Auth:** Bearer — kirim (ulang) OTP 6 digit ke email. OTP berlaku 10 menit, disimpan hash di `email_otps`; OTP lama untuk purpose sama di-invalidasi. Email sudah terverifikasi → `409 EMAIL_ALREADY_VERIFIED`. Response `{ "sent": true }`.

### `POST /v1/auth/email/verify`
**Auth:** Bearer — `{ "code": "123456" }`. Maks 5 percobaan per OTP; salah/kedaluwarsa/habis percobaan → `400 INVALID_OTP`. Sukses → `email_verified_at = now()`, response `{ "email_verified": true }`.

### `POST /v1/auth/login`
**Auth:** none

Request: `{ "identifier": "siti@example.com | +6281234567890", "password": "..." }`.
Response `200`: sama dengan register (`user` + `tokens`; access token default 15 menit `ACCESS_TOKEN_TTL`, refresh token default 30 hari `REFRESH_TOKEN_TTL`, disimpan hash di `refresh_tokens`). Salah email/password atau akun sudah dihapus → `401 INVALID_CREDENTIALS` (tidak membedakan "email tidak ada" vs "password salah"). Akun `inactive`/`suspended` → `403 ACCOUNT_INACTIVE`.

**Admin (TOTP wajib — keputusan wawancara 2026-10-19):** untuk `role=admin`, login dengan password benar **tidak** mengembalikan token, melainkan:
```json
{ "mfa_required": true, "mfa_setup_required": true, "mfa_token": "<JWT 5 menit, type=mfa>" }
```
`mfa_setup_required=true` bila admin belum pernah mengaktifkan authenticator → panggil `mfa/setup` dulu, lalu `mfa/verify`.

### `POST /v1/auth/mfa/setup`
**Auth:** `mfa_token` di body — `{ "mfa_token": "..." }` → `{ "secret": "...", "otpauth_url": "otpauth://totp/..." }`. Membuat/mengganti secret selama belum dikonfirmasi; sudah aktif → `409 MFA_ALREADY_ENABLED`.

### `POST /v1/auth/mfa/verify`
**Auth:** `mfa_token` di body — `{ "mfa_token": "...", "code": "123456" }` → `user` + `tokens`. Verifikasi pertama sekaligus mengaktifkan TOTP (`totp_enabled_at`). Kode salah/replay → `401 INVALID_TOTP`; `mfa_token` tidak valid → `401 INVALID_MFA_TOKEN`; belum setup → `422 MFA_NOT_SETUP`.

### `POST /v1/auth/refresh`
**Auth:** none — `{ "refresh_token": "..." }` → `user` + `tokens` baru (rotation — refresh token lama langsung di-revoke, tetap dalam `family_id` yang sama). Token tidak dikenal/kedaluwarsa → `401 INVALID_REFRESH_TOKEN`. Memakai ulang token yang sudah dirotasi → semua refresh token user direvoke + audit `auth.refresh_token_reuse_detected`, response `401 INVALID_REFRESH_TOKEN`.

### `POST /v1/auth/logout` · `POST /v1/auth/logout-all`
**Auth:** Bearer. `logout` `{ "refresh_token": "..." }` merevoke seluruh family token device tersebut. `logout-all` merevoke semua refresh token user. Access token tetap valid sampai expired (trade-off JWT stateless) — kecuali saat akun dinonaktifkan/dihapus/ganti role, yang menulis penanda `user:revoked_before:{user_id}` di Redis sehingga access token lama ditolak `401 TOKEN_REVOKED`.

### `POST /v1/auth/forgot-password` → `POST /v1/auth/reset-password`
**Auth:** none. `forgot-password` `{ "email" }` selalu `200` (tidak membocorkan email terdaftar), kirim OTP `reset_password` via email SMTP (TTL 10 menit). `reset-password` `{ "email", "code", "new_password" }` → set password baru, tandai email terverifikasi (kepemilikan email terbukti), revoke semua `refresh_tokens`, audit `auth.password_reset`. Kode salah → `400 INVALID_OTP`.

### `POST /v1/auth/change-password`
**Auth:** Bearer — `{ "current_password", "new_password" }`. Password lama salah → `401 INVALID_PASSWORD`. Sukses → semua refresh token user direvoke (termasuk device ini; client login ulang setelah access token habis), audit `auth.password_changed`.

## Profile

### `GET /v1/me`
**Auth:** Bearer · **Role:** semua

Response: data user (`id`, `email`, `phone_number`, `role`, `status`, `name`, `profile_photo_url`, `country_of_origin_id`, `date_of_birth`, `preferred_language`, `email_verified`, `mfa_enabled`, `created_at`) + `profile`: untuk traveller `{ travel_preferences, has_passport, passport_number_masked, passport_expiration_date, passport_country_id }`, untuk tour guide profil guide milik sendiri (termasuk `verification_status`, `verification_note`, `bank_account_masked`, `commission_rate`).

### `PATCH /v1/me`
**Auth:** Bearer — field opsional: `name`, `phone_number`, `profile_photo_key` (upload dulu via `POST /v1/uploads/presign` purpose `profile_photo`, kirim object key), `preferred_language`, `date_of_birth`, `country_of_origin_id`.

### `PATCH /v1/me/traveller-profile`
**Auth:** Bearer · **Role:** traveller

Request: `{ "travel_preferences": ["culture","food"], "passport_number": "A1234567", "passport_expiration_date": "2028-08-12", "passport_country_id": "uuid" }`. `passport_number` (5–20 alfanumerik) dienkripsi AES-GCM sebelum simpan; response hanya menampilkan `passport_number_masked` (`*****567`).

## Privasi data (UU PDP — keputusan wawancara 2026-10-19)

### `GET /v1/me/export`
**Auth:** Bearer — ekspor **sinkron**: response langsung berisi JSON (dengan header `Content-Disposition: attachment; filename="trevora-data-export.json"`) berisi `exported_at`, `account`, `passport` (nomor didekripsi — hanya untuk pemilik), serta data dari tiap modul: trips, bookings & reviews, payments/refunds, profil guide + rekening + schedules, metadata documents, percakapan AI, pesan chat yang dikirim, notifikasi. Audit `account.data_exported`. Tidak ada antrian/tabel ekspor.

### `POST /v1/me/delete`
**Auth:** Bearer — `{ "password": "..." }`. Password salah → `401 INVALID_PASSWORD`; admin → `422 ADMIN_CANNOT_SELF_DELETE`. Ditolak bila masih ada booking aktif (`422 HAS_ACTIVE_BOOKINGS`) atau (guide) jadwal mendatang `published/full` (`422 HAS_UPCOMING_TOURS`). Proses **langsung** dalam satu transaksi: anonymize PII, hapus dokumen & KYC (beserta file R2) dan foto profil, kosongkan bio/rekening guide, ganti isi chat dengan `[pesan dihapus]`, kosongkan komentar review, revoke semua token, `anonymized_at = now()`. Data transaksi dipertahankan (kewajiban pencatatan keuangan) tanpa PII. Response `{ "deleted": true }`. Detail di [02-database-schema.md §10](../02-database-schema.md#10-catatan-desain-khusus).

## Push token

### `POST /v1/me/fcm-token`
**Auth:** Bearer — `{ "device_token": "...", "platform": "android|ios|web" }` → upsert ke `fcm_tokens` (unik per hash token).

### `DELETE /v1/me/fcm-token`
**Auth:** Bearer — `{ "device_token": "..." }`, dipanggil saat logout di device tersebut agar tidak lagi menerima push.

## Upload

### `POST /v1/uploads/presign`
**Auth:** Bearer — `{ "purpose": "...", "content_type": "image/jpeg", "size_bytes": 123456 }` → `201 { "file_key", "upload_url", "method": "PUT", "headers": { "Content-Type", "Content-Length" }, "expires_at" }` (presigned PUT, berlaku 10 menit). Object key selalu dibentuk server: `{prefix}/{user_id}/{uuid}.{ext}` — client tidak bisa memilih key, dan modul lain menolak key yang bukan milik pemanggil (`422 INVALID_FILE_KEY`) atau belum selesai diunggah (`422 FILE_NOT_UPLOADED`).

| `purpose` | Prefix (bucket tunggal `R2_BUCKET_NAME`) | Role | Maks | Tipe |
|---|---|---|---|---|
| `profile_photo` | `public/profile-photos` | semua | 5 MB | jpeg/png/webp |
| `catalog_photo` | `public/catalog` | admin | 5 MB | jpeg/png/webp |
| `document` | `private/documents` | traveller | 10 MB | jpeg/png/webp/pdf |
| `guide_kyc` | `private/guide-kyc` | tour_guide | 10 MB | jpeg/png/webp/pdf |
| `chat_attachment` | `private/chat` | semua | 10 MB | jpeg/png/webp/pdf |
| `payment_proof` | `private/payment-proofs` | traveller | 10 MB | jpeg/png/webp/pdf |
| `refund_proof` | `private/refund-proofs` | admin | 10 MB | jpeg/png/webp/pdf |

Role tidak sesuai → `403 FORBIDDEN`; tipe lain → `422 UNSUPPORTED_FILE_TYPE`; terlalu besar → `422 FILE_TOO_LARGE`; storage belum dikonfigurasi → `502 STORAGE_UNAVAILABLE`.
