# 03 — API Specification — Index & Konvensi

Folder ini memecah API spec per domain module. Baca file ini dulu sebelum file lain di folder ini — semua konvensi di sini berlaku ke semua endpoint.

## Daftar file

| File | Modul |
|---|---|
| [01-auth-user.md](01-auth-user.md) | Auth, profil, privasi data (ekspor/hapus akun), FCM token, upload presign |
| [02-country-destination.md](02-country-destination.md) | Country, destination, tourist place, crowd info, Maps proxy |
| [03-trip-itinerary-ai.md](03-trip-itinerary-ai.md) | Trip (dibuat traveller), Home, AI travel assistant (OpenAI-compatible), itinerary |
| [04-tourguide-booking.md](04-tourguide-booking.md) | Tour guide profil/KYC/search, schedule, booking, review, dashboard guide |
| [05-payment.md](05-payment.md) | Payment transfer bank manual (instruksi, bukti transfer), refund manual, earnings |
| [06-document-visa-passport.md](06-document-visa-passport.md) | Document checker, visa checker, passport checker |
| [07-chat-notification.md](07-chat-notification.md) | Chat REST, WebSocket ticket, location sharing, notification |
| [08-admin.md](08-admin.md) | Admin dashboard endpoints (`/api/v1/admin/*`) |

Setiap file memuat tabel **daftar endpoint** (method, path, role) yang sama persis dengan route yang didaftarkan di kode (`internal/*/handler.go`, `internal/upload/upload.go`, `internal/home/home.go`, `internal/admin/admin.go`, `internal/app/app.go`). Path di tabel ditulis relatif terhadap `/api/v1`.

### Route di luar `/api/v1`

| Method | Path | Keterangan |
|---|---|---|
| GET | `/healthz` | liveness, selalu `{"status":"ok"}` |
| GET | `/readyz` | readiness: ping MySQL + Redis; `503` + `{"status":"degraded","checks":{...}}` bila salah satu gagal |
Tidak ada route `/dev/*` maupun webhook. Fake gateway development dihapus bersama Xendit (keputusan 2026-10-22).

## Base URL & versioning

```
https://<railway-domain>/api/v1
```

Semua endpoint REST & WebSocket ada di bawah prefix `/api/v1`. Di dokumen ini path sering ditulis singkat `/v1/...` atau tanpa prefix (di tabel endpoint) — keduanya berarti `/api/v1/...`.

Versi dimasukkan di path (`/v1/...`), bukan header — lebih mudah di-cache/dibaca di log Railway. Breaking change → naikkan ke `/v2`, jangan ubah kontrak `/v1` yang sudah dipakai mobile app lama.

## Format response

**Sukses:**
```json
{
  "success": true,
  "data": { ... },
  "meta": { "page": 1, "per_page": 20, "total": 134 }
}
```
`meta` hanya ada untuk endpoint list/paginated.

**Error:**
```json
{
  "success": false,
  "error": {
    "code": "BOOKING_SLOT_FULL",
    "message": "Kapasitas tour ini sudah penuh.",
    "details": null
  }
}
```

- `details` berisi detail validasi (misal map field → aturan yang gagal untuk `400 VALIDATION_ERROR`) atau `null`.
- `code` adalah string stabil (SCREAMING_SNAKE_CASE) yang boleh dipakai client untuk logic (misal tampilkan tombol retry khusus), **bukan** HTTP status code.
- HTTP status tetap dipakai standar: `400` validasi, `401` unauthenticated, `403` forbidden (RBAC), `404` not found, `405` method tidak didukung, `409` conflict (misal slot penuh/double booking), `413` body terlalu besar, `422` business rule violation, `429` rate limited (+ header `Retry-After`), `500` unexpected, `502/503` provider eksternal bermasalah / belum dikonfigurasi.
- Route yang tidak ada → `404 ROUTE_NOT_FOUND`; method salah → `405 METHOD_NOT_ALLOWED`.

## Pagination

Query param: `?page=1&per_page=20` (default `per_page=20`, max `100`). Endpoint list yang memakai `response.List` menyertakan `meta.total` agar client bisa hitung total halaman. Beberapa list ringan (misal `GET /countries`, `GET /trips/{id}/itinerary`, `GET /chat-rooms`, `GET /ai/conversations`) mengembalikan array tanpa `meta`; history chat memakai cursor (`?before=&limit=`).

## Auth header

```
Authorization: Bearer <access_token>
```

Endpoint publik (tidak butuh login) ditandai eksplisit `Auth: none` / role `publik` di tiap file. Hanya ada dua kelompok publik: `/auth/*` (kecuali logout, logout-all, email/*, change-password) dan handshake `GET /ws` (pakai ticket). Semua endpoint lain wajib `Auth: Bearer` + lolos RBAC check (lihat [04-auth-security.md](../04-auth-security.md#3-rbac-matrix)). Semua `/admin/*` memakai `RequireRole(admin)`; admin hanya bisa memperoleh access token setelah lolos TOTP.

## Rate limit global

Semua route publik `/api/v1`: 120 request/menit per IP. Semua route terautentikasi: 300 request/menit per user. Limit tambahan per endpoint disebut di masing-masing file (auth, AI, OCR, booking, payment, maps, location). Implementasi: fixed window di Redis; bila Redis error, limiter fail-open.

## Idempotency

`POST /v1/bookings/{id}/payment-proofs` menerima header opsional `Idempotency-Key` (maks 128 karakter) yang disimpan di `idempotency_keys` (`scope=payment.proof`, dibersihkan job `idempotency-cleanup` setelah 7 hari). Retry dengan key sama mengembalikan payment yang sama. Tanpa header, request paralel tetap dicegah lock Redis 30 detik per booking (`409 PAYMENT_IN_PROGRESS`), dan bukti kedua ditolak karena booking sudah `awaiting_verification` (`422 BOOKING_NOT_AWAITING_PAYMENT`). Di sisi admin, `POST /v1/admin/payments/{id}/approve` idempotent (approve ulang atas payment `paid` tidak berefek ganda). Detail di [05-payment.md](05-payment.md).

## Batas request

Body maks 1 MB untuk semua request (`413 BODY_TOO_LARGE`); file selalu lewat presigned R2, tidak melalui API. Body JSON kosong/tidak valid → `400 INVALID_BODY`.

## Request ID

Setiap response menyertakan header `X-Request-ID` (diteruskan dari client bila valid, selain itu dibuat server) — sertakan saat melapor bug.

## Konvensi penamaan

- Path: kebab-case plural, misal `/tour-schedules/{id}`.
- Field JSON: snake_case, konsisten dengan kolom database.
- Semua timestamp dalam response: ISO 8601 UTC (`2026-12-15T09:00:00Z`); konversi ke timezone lokal destinasi dilakukan di client menggunakan `countries.timezone` (destinasi tidak punya timezone sendiri). Pengecualian: `date`/`start_time`/`end_time` tour schedule & itinerary adalah waktu **lokal destinasi** (dengan field `timezone`).
- Nominal uang: dikirim sebagai **string desimal** (misal `"3000000"`, hasil `shopspring/decimal`) + field `currency` (ISO 4217) di setiap object yang berisi nominal. Request menerima number.

## Dokumentasi interaktif

Belum ada OpenAPI/Swagger yang disajikan server; dokumen di folder ini adalah kontraknya. *Default/Rekomendasi:* tambahkan OpenAPI (misal swaggo) bila client tim lain mulai banyak.
