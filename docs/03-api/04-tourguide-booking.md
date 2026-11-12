# API — Tour Guide Profile & KYC, Search, Schedule, Booking, Review

Melayani product.md §21–§25, §36–§37. Kode: `internal/tourguide/handler.go`, `internal/booking/handler.go`, `internal/home/home.go` (dashboard guide).

## Daftar endpoint

Path relatif terhadap `/api/v1`. Semua butuh Bearer.

| Method | Path | Role | Keterangan |
|---|---|---|---|
| PATCH | `/me/tourguide-profile` | tour_guide | profil publik guide |
| POST | `/me/tourguide-profile/verification` | tour_guide | submit KYC (dokumen + rekening) |
| PUT | `/me/tourguide-profile/bank-account` | tour_guide | ganti rekening payout |
| GET | `/me/tour-schedules` | tour_guide | `?status=&upcoming=true`, paginated |
| GET | `/me/dashboard` | tour_guide | dashboard guide |
| GET | `/tour-guides` | traveller, admin | search, paginated |
| GET | `/tour-guides/:id` | semua | profil publik (hanya guide `verified`) |
| POST | `/tour-schedules` | tour_guide | buat schedule (`draft`) |
| GET | `/tour-schedules/:id` | semua | `draft` hanya untuk pemilik/admin |
| PATCH | `/tour-schedules/:id` | tour_guide (owner), admin | |
| POST | `/tour-schedules/:id/publish` | tour_guide (owner), admin | `draft → published` |
| POST | `/tour-schedules/:id/cancel` | tour_guide (owner), admin | batalkan tour + semua booking aktif |
| DELETE | `/tour-schedules/:id` | tour_guide (owner), admin | soft delete |
| GET | `/tour-schedules/:id/registered-travellers` | tour_guide (owner), admin | |
| POST | `/bookings` | traveller | rate limit 20/jam per user |
| GET | `/bookings` | traveller, tour_guide | `?status=`, paginated |
| GET | `/bookings/:id` | semua (owner traveller, guide pemilik schedule, admin) | |
| GET | `/bookings/:id/order-summary` | traveller (owner) | |
| POST | `/bookings/:id/cancel` | traveller (owner), admin | |
| POST | `/bookings/:id/review` | traveller (owner) | |

Endpoint pembayaran manual booking (`/bookings/:id/payment-instructions`, `/bookings/:id/payment-proofs`, `/bookings/:id/payments`, `/bookings/:id/refunds`, `/bookings/:id/refund-account`) di [05-payment.md](05-payment.md); location sharing (`/bookings/:id/location*`) di [07-chat-notification.md](07-chat-notification.md); admin (`/admin/tourguides*`, `/admin/tour-schedules`, `/admin/bookings`) di [08-admin.md](08-admin.md).

## Profil & KYC Tour Guide (keputusan wawancara 2026-10-19)

### `PATCH /v1/me/tourguide-profile`
**Auth:** Bearer · **Role:** tour_guide — field opsional `{ "bio", "experience_years", "languages": ["en","ja"], "certifications": ["..."], "base_price_per_day", "currency" }`. `verification_status` dan `commission_rate` **hanya** bisa diubah admin (tidak ada di request ini). Destinasi yang dilayani tidak disimpan di profil — diturunkan dari schedule. Response: profil milik sendiri (termasuk `verification_status`, `verification_note`, `bank_account_masked`, `commission_rate`). Profil lengkap juga tersedia di `GET /v1/me` (field `profile`).

### `POST /v1/me/tourguide-profile/verification`
**Auth:** Bearer · **Role:** tour_guide

Request:
```json
{
  "documents": [ { "type": "id_card", "file_key": "private/guide-kyc/<user_id>/<uuid>.jpg" }, { "type": "certificate", "file_key": "..." } ],
  "bank_account": { "bank_name": "BCA", "account_number": "1234567890", "account_holder": "Alex", "swift_code": "", "country": "ID" }
}
```
File di-upload dulu via `POST /v1/uploads/presign` purpose `guide_kyc`. Syarat: 1–10 dokumen, minimal 1 `id_card` (`422 ID_DOCUMENT_REQUIRED`), key milik pemanggil & sudah terupload. Rekening disimpan terenkripsi AES-GCM. Status → `pending` (set dokumen lama diganti). Sedang `pending`/sudah `verified` → `409 VERIFICATION_ALREADY_SUBMITTED`; setelah `rejected` boleh submit ulang.

### `PUT /v1/me/tourguide-profile/bank-account`
**Auth:** Bearer · **Role:** tour_guide — `{ "bank_name", "account_number", "account_holder", "swift_code?", "country?" }`. Response hanya menampilkan rekening ter-mask. Audit `guide.bank_account_updated`.

### `GET /v1/me/dashboard`
**Auth:** Bearer · **Role:** tour_guide — `{ profile, upcoming_schedules (10), recent_bookings (10), earnings (ringkasan per mata uang), unread_notifications, generated_at }`.

## Tour Guide Search

### `GET /v1/tour-guides`
**Auth:** Bearer · **Role:** traveller, admin

Query (product.md §21): `?destination_id=uuid&date=2026-12-15&language=en&category=&currency=IDR&min_price=&max_price=&min_rating=&page=&per_page=`. `currency` wajib bila `min_price`/`max_price` diisi (harga lintas mata uang tidak dibandingkan). Hanya guide `verification_status=verified`, user `active`, dengan minimal 1 `tour_schedules` `published` mendatang yang masih ada slot dan match filter. Urut `rating_avg` lalu `rating_count` lalu jumlah schedule yang cocok.

Response list: profil publik ringkas (`id`, `name`, `photo_url`, `bio`, `languages`, `experience_years`, `rating_avg`, `rating_count`, `base_price_per_day`, `currency`) + `matching_schedules`, `next_schedule`, `min_price`, `min_price_currency`.

### `GET /v1/tour-guides/{id}`
**Auth:** Bearer — profil publik (product.md §22): foto, bio, pengalaman, bahasa, sertifikasi, rating, `reviews` terbaru (nama traveller sebagai display name), `upcoming_schedules` (published, kapasitas masih ada). Guide belum `verified` → `404`.

## Tour Schedule (dikelola Tour Guide)

### `POST /v1/tour-schedules`
**Auth:** Bearer · **Role:** tour_guide

Request (product.md §23): `{ "destination_id", "title", "description", "category", "date", "start_time", "end_time", "capacity", "price", "currency", "meeting_point", "meeting_point_lat", "meeting_point_lng" }`. Wajib: `destination_id`, `title`, `date`, `start_time`, `end_time` (`HH:MM`, harus setelah start), `capacity` (1–500), `price` (> 0; bilangan bulat untuk IDR/VND/JPY/KRW). `currency` default mata uang profil guide; **keputusan wawancara 2026-10-19:** harus ada di `system_settings.supported_currencies` (`422 CURRENCY_NOT_SUPPORTED`). `timezone` diambil dari timezone negara destinasi, `starts_at`/`ends_at` (UTC) dihitung server; harus di masa depan (`422 SCHEDULE_IN_PAST`). `tourguide_id` diambil dari sesi, **tidak** dari body. Status awal `draft`. Response `201` ScheduleView (`timezone`, `starts_at`, `ends_at`, `duration_minutes`, `booked_count`, `remaining`, `meeting_point_maps_url`, `status`, …).

### `PATCH /v1/tour-schedules/{id}`
**Auth:** Bearer · **Role:** tour_guide (ownership: `tour_schedules.tourguide_id == profil guide pemanggil`) atau admin (override semua schedule, audit `admin.update_tour_schedule`)

Field sama dengan create (semua opsional). Schedule `cancelled`/`completed` → `422 SCHEDULE_CLOSED`. Bila sudah ada peserta: `capacity` tidak boleh < `booked_count` (`422 CAPACITY_BELOW_BOOKED`), `destination_id`/`currency` tidak boleh diubah (`422 SCHEDULE_HAS_ACTIVE_BOOKINGS`); `price` boleh diubah (booking menyimpan snapshot harga). Perubahan waktu (`starts_at`/`ends_at`) pada schedule berpeserta, atau perubahan `meeting_point`, memicu notifikasi `schedule_change` ke traveller booking `paid/confirmed`. Status `full` kembali `published` bila kapasitas dinaikkan.

### `POST /v1/tour-schedules/{id}/publish`
**Auth:** Bearer · **Role:** tour_guide (owner), admin — `draft → published`. Syarat: guide `verified` (`403 GUIDE_NOT_VERIFIED`), status `draft` (`422 SCHEDULE_NOT_DRAFT`), belum lewat (`422 SCHEDULE_IN_PAST`).

### `POST /v1/tour-schedules/{id}/cancel`
**Auth:** Bearer · **Role:** tour_guide (owner), admin — `{ "reason": "..." }` (3–255 karakter). Schedule → `cancelled`, semua booking aktif dibatalkan dengan `cancelled_by=tour_guide|admin` → refund **100%** untuk yang sudah bayar (lihat [07 §4](../07-business-rules-state-machines.md)). Refund dibuat tanpa rekening tujuan; traveller melengkapinya via `PUT /v1/bookings/{id}/refund-account` dan admin mentransfer manual (keputusan 2026-10-22). Audit `tour_schedule.cancelled`.

### `GET /v1/me/tour-schedules`
**Auth:** Bearer · **Role:** tour_guide — list schedule milik sendiri (`?status=&upcoming=true`), paginated.

### `DELETE /v1/tour-schedules/{id}`
**Auth:** Bearer · **Role:** tour_guide (owner), admin — soft delete, hanya kalau tidak ada booking aktif (`422 SCHEDULE_HAS_ACTIVE_BOOKINGS`).

### `GET /v1/tour-schedules/{id}/registered-travellers`
**Auth:** Bearer · **Role:** tour_guide (owner), admin

Response (product.md §37) — **agregat per booking, bukan data sensitif individual** (booking `awaiting_verification`/`paid`/`confirmed`/`completed`; booking `awaiting_verification` ditampilkan tetapi **tidak** dihitung di `total_people`):
```json
{
  "total_people": 3,
  "bookings": [
    { "booking_id": "uuid", "traveller_display_name": "Siti A.", "participant_count": 2, "status": "confirmed" },
    { "booking_id": "uuid", "traveller_display_name": "Budi S.", "participant_count": 1, "status": "awaiting_verification" }
  ]
}
```
Field seperti `email`, `phone_number`, `passport` **tidak** pernah dikembalikan di endpoint ini (prinsip #8, privacy §51).

## Booking

### `POST /v1/bookings`
**Auth:** Bearer · **Role:** traveller · **Syarat:** email terverifikasi (`403 EMAIL_NOT_VERIFIED`, keputusan wawancara 2026-10-19)

Request: `{ "tour_schedule_id": "uuid", "participant_count": 2, "trip_id": "uuid (opsional)" }`. `trip_id` bila diisi harus milik traveller dan trip masih `planning/upcoming/ongoing` (`422 TRIP_CLOSED`); tanggal tour **tidak** dicek terhadap rentang trip. Service layer, dalam satu transaksi:
1. Tolak bila traveller sudah punya booking aktif di schedule yang sama (`409 DUPLICATE_BOOKING`).
2. Lock row `tour_schedules` (`SELECT ... FOR UPDATE`), cek status `published`/bookable (`422 SCHEDULE_NOT_BOOKABLE`), sisa kapasitas (`409 BOOKING_SLOT_FULL`), tour mulai ≥ 2 jam lagi (`422 TOO_LATE_TO_BOOK`); increment `booked_count` (status `full` bila penuh).
3. Insert `bookings` status `pending`, snapshot `unit_price`/`currency`, `total_price = participant_count × price`, `hold_expires_at = now + booking_hold_hours` (maks `starts_at − 1 jam`).

Response `201`: `{ "booking": BookingView, "order_summary": { title, date, start_time, end_time, timezone, meeting_point, participant_count, unit_price, total_price, currency, pay_before, refund_policy } }` (lanjut ke [05-payment.md](05-payment.md)).

**BookingView:** `id`, `status`, `payment_status` (`pending|under_review|paid|refunded|failed|n/a`, diturunkan dari status booking; `under_review` = bukti transfer menunggu verifikasi admin), `tour_schedule_id`, `trip_id`, `participant_count`, `unit_price`, `total_price`, `currency`, `hold_expires_at` (hanya saat `pending`/`awaiting_verification`), field cancel/confirm/complete, `schedule` (ScheduleView), `traveller` (hanya untuk guide — display name — dan admin), `can_review` (traveller, booking `completed` tanpa review), `refund_preview` `{ percent, amount, tier }` (traveller, booking `paid/confirmed` — pratinjau refund bila dibatalkan sekarang).

### `GET /v1/bookings/{id}`
**Auth:** Bearer · ownership: traveller pemilik, tour_guide pemilik schedule terkait, atau admin. Selain itu `404 BOOKING_NOT_FOUND`.

### `GET /v1/bookings`
**Auth:** Bearer · **Role:** traveller (booking milik sendiri) atau tour_guide (booking pada schedule milik sendiri, traveller ditampilkan sebagai display name) — filter `?status=`, paginated.

### `GET /v1/bookings/{id}/order-summary`
**Auth:** Bearer · **Role:** traveller (ownership) — `order_summary` seperti di atas (termasuk kebijakan refund aktif dari `system_settings.refund_policy`).

### `POST /v1/bookings/{id}/cancel`
**Auth:** Bearer · **Role:** traveller (owner), admin — `{ "reason": "...", "refund_percent": 50, "refund_account": { "bank_name", "account_number", "account_holder", "swift_code"? } }` (`reason` wajib 3–255 karakter; `refund_percent` 0–100 hanya dipakai bila pemanggil admin, override tier; `refund_account` lihat di bawah).
- Belum bayar (`pending`/`awaiting_verification`) → `cancelled`, slot dilepas, bukti transfer yang masih `submitted` ditandai `rejected`.
- Sudah `paid`/`confirmed` → hitung tier refund ([07 §4](../07-business-rules-state-machines.md)); traveller tidak bisa membatalkan tour yang sudah dimulai (`422 TOUR_ALREADY_STARTED`); admin cancel = 100% kecuali `refund_percent` diisi. **Keputusan 2026-10-22 (refund manual):** bila pemanggil traveller dan refund > 0, `refund_account` wajib (`422 REFUND_ACCOUNT_REQUIRED`, booking tidak dibatalkan). Rekening disimpan terenkripsi. Admin cancel tidak memerlukan rekening; traveller melengkapinya via `PUT /v1/bookings/{id}/refund-account`. Booking → `cancelled`, slot dilepas, dan refund `pending` dibuat dalam transaksi yang sama (lihat [05-payment.md](05-payment.md#refund-manual)). Booking → `refunded` setelah admin menandai refund `completed`.
- Status lain → `422 INVALID_BOOKING_STATUS`.

Tour guide **tidak** membatalkan per booking (`403`); guide membatalkan seluruh tour lewat `POST /v1/tour-schedules/{id}/cancel` (refund 100%). Response: BookingView terbaru. Notifikasi `booking_cancelled` ke traveller.

## Review

### `POST /v1/bookings/{id}/review`
**Auth:** Bearer · **Role:** traveller (ownership booking), hanya kalau `bookings.status == completed` (`422 BOOKING_NOT_COMPLETED`) dan belum ada review untuk booking ini (`409 REVIEW_EXISTS`).

Request: `{ "rating": 5, "comment": "Guide sangat membantu" }` (komentar maks 2000) → `201` review, insert `reviews` dan update `tourguide_profiles.rating_avg`/`rating_count` dalam transaksi yang sama.


> **Validasi trip (2026-10-20):** jika `trip_id` dikirim saat `POST /v1/bookings`, tanggal lokal tour harus berada dalam rentang `start_date..end_date` trip, kalau tidak → `422 TOUR_OUTSIDE_TRIP_DATES`.
