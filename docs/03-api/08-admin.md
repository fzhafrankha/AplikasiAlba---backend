# API — Admin Dashboard

Melayani product.md §38–§42. Semua endpoint di file ini ada di bawah `/api/v1/admin` dan dipasang di route group `RequireRole(admin)` (`internal/app/app.go`) — tidak ada exception. Selain itu tiap endpoint memerlukan **permission sub-role admin** (kolom "Perm" di bawah, middleware `AdminPerm`; tanpa permission → `403 FORBIDDEN`) — lihat [04-auth-security.md §3](../04-auth-security.md#3-rbac-matrix). Admin hanya bisa memperoleh access token lewat login + **TOTP** (`/auth/mfa/verify`, keputusan wawancara 2026-10-19), sehingga setiap token admin sudah lolos MFA ([04-auth-security.md](../04-auth-security.md#1-jwt-flow)). Klien: web admin dashboard (origin di `CORS_ALLOWED_ORIGINS`).

## Daftar endpoint

Path relatif terhadap `/api/v1/admin`. Role: admin.

Permission per endpoint (semua admin boleh `overview`, `system/activity`, `GET settings`):
`users.read` (GET users, activity) · `users.write`/`admins.manage` (POST/PATCH users; menyentuh akun admin wajib `admins.manage`) · `admins.manage` (`admin-roles`) · `guides.read` · `guides.verify` · `guides.commission` · `schedules.read` (`tour-schedules`) · `catalog.write` (countries/destinations/tourist-places/crowd) · `visa.read`/`visa.write` · `bookings.read` · `bank_accounts.write` · `payments.read` (GET payments) · `payments.write` (approve/reject/refund) · `refunds.write` · `payouts.write` · `revenue.read` · `documents.read`/`documents.review` · `support.chat` (inbox, history, assign) · `broadcasts.write` · `settings.write` (PUT settings) · `audit.read`.

| Method | Path | Kode | Keterangan |
|---|---|---|---|
| GET | `/overview` | `internal/admin/admin.go` | ringkasan dashboard |
| GET | `/system/activity` | `admin.go` | aktivitas 24 jam |
| GET | `/settings` | `admin.go` | semua `system_settings` |
| PUT | `/settings/commission-rate` | `admin.go` | `{ "rate": 10 }` |
| PUT | `/settings/refund-policy` | `admin.go` | `{ "tiers": [...] }` |
| PUT | `/settings/supported-currencies` | `admin.go` | `{ "currencies": ["IDR","USD"] }` |
| PUT | `/settings/booking-hold-hours` | `admin.go` | `{ "hours": 24 }` |
| GET | `/audit-logs` | `admin.go` | `?actor_user_id=&action=&date_from=&date_to=` |
| GET | `/users/:id/activity` | `admin.go` | |
| GET | `/users` | `internal/user/handler.go` | `?role=&status=&search=` |
| POST | `/users` | `user/handler.go` | buat akun (termasuk admin) |
| GET | `/users/:id` | `user/handler.go` | |
| PATCH | `/users/:id` | `user/handler.go` | `name`, `status` |
| PATCH | `/users/:id/role` | `user/handler.go` | |
| PATCH | `/users/:id/admin-roles` | `user/handler.go` | sub-role admin (super_admin) |
| POST | `/broadcasts/preview` | `internal/notification/broadcast.go` | hitung penerima |
| POST | `/broadcasts` | `broadcast.go` | `202`, antre |
| GET | `/broadcasts` | `broadcast.go` | `?status=` |
| GET | `/broadcasts/:id` | `broadcast.go` | progres |
| GET | `/tourguides` | `internal/tourguide/handler.go` | `?verification_status=` |
| GET | `/tourguides/:id` | `tourguide/handler.go` | + KYC & rekening |
| PATCH | `/tourguides/:id/verify` | `tourguide/handler.go` | |
| PATCH | `/tourguides/:id/commission` | `tourguide/handler.go` | |
| GET | `/tour-schedules` | `tourguide/handler.go` | `?status=&destination_id=&tourguide_id=&date=&upcoming=` |
| POST | `/countries` | `internal/country/handler.go` | |
| PATCH | `/countries/:id` | `country/handler.go` | |
| POST | `/destinations` | `country/handler.go` | |
| PATCH | `/destinations/:id` | `country/handler.go` | |
| DELETE | `/destinations/:id` | `country/handler.go` | |
| POST | `/tourist-places` | `country/handler.go` | |
| PATCH | `/tourist-places/:id` | `country/handler.go` | |
| DELETE | `/tourist-places/:id` | `country/handler.go` | |
| PUT | `/tourist-places/:id/crowd-patterns` | `country/handler.go` | |
| GET | `/visa-requirements` | `internal/visa/visa.go` | `?destination_country_id=&nationality_country_id=` |
| POST | `/visa-requirements` | `visa.go` | |
| PATCH | `/visa-requirements/:id` | `visa.go` | |
| DELETE | `/visa-requirements/:id` | `visa.go` | |
| GET | `/bookings` | `internal/booking/handler.go` | `?status=&traveller_id=&tourguide_id=&tour_schedule_id=&date_from=&date_to=` |
| GET | `/bank-accounts` | `internal/payment/handler.go` | semua rekening platform |
| POST | `/bank-accounts` | `payment/handler.go` | |
| PATCH | `/bank-accounts/:id` | `payment/handler.go` | |
| DELETE | `/bank-accounts/:id` | `payment/handler.go` | dinonaktifkan bila sudah dipakai payment |
| GET | `/payments` | `payment/handler.go` | `?status=&date_from=&date_to=` |
| GET | `/payments/:id` | `payment/handler.go` | + `proof_url` presigned |
| POST | `/payments/:id/approve` | `payment/handler.go` | verifikasi bukti transfer |
| POST | `/payments/:id/reject` | `payment/handler.go` | |
| POST | `/payments/:id/refund` | `payment/handler.go` | |
| GET | `/refunds` | `payment/handler.go` | `?status=` |
| POST | `/refunds/:id/complete` | `payment/handler.go` | |
| GET | `/payouts` | `payment/handler.go` | `?status=&tourguide_id=` |
| GET | `/payouts/available` | `payment/handler.go` | saldo `available` per guide per mata uang |
| POST | `/payouts` | `payment/handler.go` | |
| POST | `/payouts/:id/mark-paid` | `payment/handler.go` | |
| POST | `/payouts/:id/cancel` | `payment/handler.go` | |
| GET | `/revenue` | `payment/handler.go` | `?from=&to=&tourguide_id=&destination_id=` |
| GET | `/documents` | `internal/document/document.go` | `?status=&traveller_id=` |
| GET | `/documents/:id` | `document.go` | + `file_url` presigned |
| PATCH | `/documents/:id/review` | `document.go` | |
| GET | `/support-inbox` | `internal/chat/handler.go` | `?unanswered=true` |
| GET | `/chat-rooms/:id/messages` | `chat/handler.go` | history room support |
| POST | `/chat-rooms/:id/assign` | `chat/handler.go` | ambil alih room support |

Admin juga memakai endpoint non-admin dengan role admin (permission tetap dicek: tulis schedule `schedules.write`, peserta `schedules.read`, cancel booking `bookings.cancel`, `GET /bookings/:id` `bookings.read`, `GET /trips/:id` `trips.read`, `GET /tour-guides` `guides.read`, `GET /visa-requirements` `visa.read`, semua `/chat-rooms*` `support.chat`; presign `catalog_photo` `catalog.write`, `refund_proof` `refunds.write`, `chat_attachment` `support.chat`): `PATCH/POST .../tour-schedules/:id[/publish|/cancel]`, `DELETE /tour-schedules/:id`, `GET /tour-schedules/:id/registered-travellers`, `POST /bookings/:id/cancel` (dengan `refund_percent` override), `GET /bookings/:id`, `GET /trips/:id`, `GET /tour-guides`, `GET /visa-requirements`, serta chat (`POST /chat-rooms` kind `support` + `participant_id`, `POST /chat-rooms/:id/messages`).

List admin memakai pagination standar (`page`, `per_page`, `meta`).

## Dashboard

### `GET /v1/admin/overview`
`{ users_by_role, bookings_by_status, bookings_today, pending_guide_verifications, payments_awaiting_verification (payment `submitted`), refunds_to_transfer (refund `pending`), open_support_chats (pesan terakhir bukan dari admin), revenue_this_month (per mata uang) }`.

### `GET /v1/admin/system/activity`
Ringkasan 24 jam terakhir (product.md §38 "Monitor System"): `window_hours` (24), `new_users`, `new_bookings`, `payments_submitted` (bukti masuk), `payments_approved` (`paid_at` dalam 24 jam), `failed_logins`, `refund_token_reuse`, `ai_messages`, `chat_messages`.

## User Management

### `POST /v1/admin/users`
`{ "role": "traveller|tour_guide|admin", "admin_roles": [...], "name", "email", "password" }` (password min 10 karakter, ditentukan admin — tidak ada email undangan). Membuat admin wajib permission `admins.manage` (super_admin) dan `admin_roles` minimal satu dari `super_admin|finance|support|content|ops` (`422 ADMIN_ROLES_REQUIRED`). Email langsung dianggap terverifikasi; admin baru wajib setup TOTP saat login pertama. Audit `admin.create_user`. Admin pertama dibuat lewat CLI `migrate create-admin` sebagai `super_admin` ([08-deployment-railway.md](../08-deployment-railway.md#3-migration-strategy)).

### `PATCH /v1/admin/users/{id}/admin-roles`
`{ "admin_roles": ["finance", "support"] }` (min 1, duplikat dibuang). Hanya `admins.manage`. Target bukan admin → `422 NOT_AN_ADMIN`; mencabut `super_admin` dari diri sendiri → `422 CANNOT_REMOVE_OWN_SUPER_ADMIN`; harus tersisa minimal satu super admin aktif (`422 LAST_SUPER_ADMIN`, juga berlaku saat menonaktifkan atau mengubah role). Token user di-revoke agar sub-role baru langsung berlaku (sub-role ada di claim JWT `adm`). Audit `admin.change_admin_roles`.

### `GET /v1/admin/users` · `GET /v1/admin/users/{id}`
List `?role=&status=&search=`; detail sama dengan bentuk `GET /v1/me` user tersebut.

### `PATCH /v1/admin/users/{id}`
`{ "name": "...", "status": "active|inactive|suspended" }`. Mengubah akun admin lain wajib `admins.manage`. Nonaktifkan memakai `status` (bukan `deleted_at`) supaya data historis booking/payment tetap merujuk user yang sama; status non-aktif langsung me-revoke access & refresh token user. Admin tidak bisa menonaktifkan diri sendiri (`422 CANNOT_DISABLE_SELF`). Audit `admin.change_user_status`.

### `PATCH /v1/admin/users/{id}/role`
`{ "role": "tour_guide" }` (menjadi admin: `{ "role": "admin", "admin_roles": [...] }`; ke/dari admin wajib `admins.manage`) — profil role baru dibuat bila belum ada, token user lama di-revoke (role lama ada di JWT). Tidak bisa mengubah role sendiri (`422 CANNOT_CHANGE_OWN_ROLE`). Audit `admin.change_role`.

### `GET /v1/admin/users/{id}/activity`
`{ user, last_login_at, recent_bookings (20), recent_activity (50 audit log terakhir dengan actor = user) }` (product.md §39 "Melihat aktivitas").

## Tour Guide Management

### `GET /v1/admin/tourguides?verification_status=pending`
Antrian review KYC.

### `GET /v1/admin/tourguides/{id}`
Profil lengkap + `email` + `verification_documents` (URL presigned 10 menit) + `bank_account` (didekripsi, hanya admin), `verified_at`, `verified_by`. Setiap akses dicatat audit `admin.view_guide_kyc`.

### `PATCH /v1/admin/tourguides/{id}/verify`
`{ "verification_status": "verified" | "rejected", "note": "..." }` — `note` wajib saat menolak; guide `unsubmitted` tidak bisa langsung di-verify (`422 VERIFICATION_NOT_SUBMITTED`). Syarat sebelum guide bisa `publish` schedule & muncul di search. Notifikasi tipe `account`, audit `admin.verify_tourguide`.

### `PATCH /v1/admin/tourguides/{id}/commission`
`{ "commission_rate": 12.5 }` atau `{ "commission_rate": null }` (kembali ke default global). Berlaku untuk bukti transfer yang dikirim setelahnya saja (rate di-snapshot saat bukti dikirim). Audit `admin.set_guide_commission`.

## Country & Destination Management

### `POST/PATCH /v1/admin/countries`, `POST/PATCH/DELETE /v1/admin/destinations`, `POST/PATCH/DELETE /v1/admin/tourist-places`
CRUD konten (product.md §40). Negara sudah di-seed; admin melengkapi konten deskriptif (create negara wajib `name`, `iso_code`, `iso2`; duplikat → `409 COUNTRY_EXISTS`). Destinasi wajib `country_id` + `name`; tempat wajib `destination_id` + `name`. Foto katalog di-upload via presign purpose `catalog_photo` (prefix `public/catalog/`) lalu URL publiknya disimpan. Negara tidak punya endpoint DELETE. `DELETE` destinasi/tempat = soft delete (`deleted_at`); destinasi ditolak bila masih dipakai `tour_schedules` aktif (`422 DESTINATION_IN_USE`).

### `PUT /v1/admin/tourist-places/{id}/crowd-patterns`
Request: `{ "patterns": [ { "day_of_week": 1, "hour": 12, "level": 72 } ] }` — `level` 0–100, maks 168 slot, slot duplikat ditolak. Mengganti seluruh pola tempat tsb; `crowd_data_source` otomatis `estimated` bila ada pola, `unavailable` bila dikosongkan (keputusan wawancara 2026-10-19). Audit `admin.set_crowd_patterns`.

## Tour & Schedule Management

### `GET /v1/admin/tour-schedules`
Semua schedule semua tour guide (dengan data guide), filter `?status=&destination_id=&tourguide_id=&date=&upcoming=true`.

Override schedule (ubah harga, kapasitas, jadwal, publish/cancel — product.md §40) memakai endpoint yang sama dengan guide (`PATCH /v1/tour-schedules/{id}` dst.) karena role admin diizinkan di sana tanpa batas ownership — lihat [04-tourguide-booking.md](04-tourguide-booking.md).

## Booking & Payment Monitoring

Keputusan 2026-10-22: tidak ada payment gateway. Admin memverifikasi bukti transfer manual dan mentransfer refund manual. Alur lengkap di [05-payment.md](05-payment.md).

### Rekening platform: `GET/POST /v1/admin/bank-accounts`, `PATCH/DELETE /v1/admin/bank-accounts/{id}`
Tabel `platform_bank_accounts`, rekening tujuan transfer traveller (satu atau lebih per mata uang). Body: `{ "bank_name", "account_number", "account_holder", "currency", "swift_code"?, "notes"?, "is_active"?, "display_order"? }`. Create wajib `bank_name`, `account_number`, `account_holder`, `currency` (`400 VALIDATION_ERROR`). Spasi di nomor rekening dibuang. `PATCH` parsial. `DELETE` menghapus rekening yang belum pernah dipakai; rekening yang sudah dirujuk `payments` hanya di-set `is_active=false` (respons tetap `{ "deleted": true }`). Tidak ditemukan → `404 BANK_ACCOUNT_NOT_FOUND`. Audit `admin.create_bank_account` / `admin.update_bank_account` / `admin.delete_bank_account`. List diurutkan `currency, display_order, bank_name`.

### `GET /v1/admin/bookings`, `GET /v1/admin/payments`, `GET /v1/admin/payments/{id}`
Filter booking `?status=&traveller_id=&tourguide_id=&tour_schedule_id=&date_from=&date_to=`; payment `?status=submitted|paid|rejected|refunded|partially_refunded&date_from=&date_to=` (YYYY-MM-DD, terhadap `submitted_at`). `?status=submitted` = antrean verifikasi, diurutkan **terlama dulu**; filter lain terbaru dulu. View admin menyertakan `bank_account`, `sender_name`, `sender_bank`, `transfer_date`, `transferred_amount`, `proof_url` (presigned 10 menit), `reviewed_by`, `commission_rate`, `commission_amount`, `payout_amount`.

### `POST /v1/admin/payments/{id}/approve`
Body opsional `{ "note": "Mutasi cocok" }` (maks 500). Admin wajib mencocokkan nominal, nama pengirim, dan tanggal dengan mutasi rekening sebelum approve, karena sistem tidak membandingkan `transferred_amount` dengan `amount`. **Idempotent**: payment yang sudah `paid` → `200` tanpa efek ganda (aman untuk double click / request paralel; baris payment dikunci `FOR UPDATE`). Payment `submitted → paid`, booking `confirmed`, `guide_earnings` dibuat, notifikasi `payment_success` + `booking_confirmation`. Audit `admin.approve_payment`. Bila booking sudah ditutup (misal dibatalkan traveller saat bukti menunggu), payment tetap `paid` dan refund 100% `pending` dibuat otomatis (`late_payment:100%`, tanpa rekening), audit `admin.approve_payment_late`. Status lain → `422 PAYMENT_NOT_UNDER_REVIEW`; tidak ditemukan → `404 PAYMENT_NOT_FOUND`.

### `POST /v1/admin/payments/{id}/reject`
`{ "reason": "Bukti buram" }` (3–500 karakter, wajib). Hanya payment `submitted` (`422 PAYMENT_NOT_UNDER_REVIEW`). Payment → `rejected`, booking kembali `pending` dengan hold diperpanjang minimal `now + 6 jam` (maks `starts_at − 1 jam`). Notifikasi `payment_failure` ke traveller berisi alasan + batas unggah ulang. Audit `admin.reject_payment`.

### `POST /v1/admin/payments/{id}/refund`
`{ "percent": 50, "reason": "...", "refund_account": { "bank_name", "account_number", "account_holder", "swift_code"? } }`. Refund langsung (sengketa/goodwill) di luar alur pembatalan. Refund parsial pada booking aktif **tidak** mengubah status booking (tetap `confirmed`, kursi tidak dilepas); hanya refund penuh atau refund atas booking yang sudah dibatalkan yang memindahkan booking ke `refunded`. Selain itu: di luar alur cancel; `refund_account` **wajib**. Hanya untuk payment `paid`/`partially_refunded` (`422 PAYMENT_NOT_REFUNDABLE`); `policy_tier=admin_refund:{percent}%`. Membuat refund `pending` → respons `{ "requested": true }`. Uang ditransfer manual lalu diselesaikan via `complete`.

### `GET /v1/admin/refunds?status=pending` · `POST /v1/admin/refunds/{id}/complete`
- List (`?status=pending|completed|cancelled`, terlama dulu) menyertakan `destination_account` **terdekripsi**, `account_provided`, `proof_url`. Setiap listing diaudit `admin.view_refund_accounts`.
- `complete`: `{ "reference": "no. transfer" (wajib, maks 100), "proof_file_key"? }`. Bukti opsional di-upload via presign `purpose=refund_proof` (role admin, key milik admin pemanggil). Hanya refund `pending` (`422 REFUND_NOT_PENDING`) yang rekeningnya sudah diisi (`422 REFUND_ACCOUNT_MISSING`). Hasil: refund `completed`, `payments.refunded_amount`/status (`refunded`/`partially_refunded`), earning guide dihitung ulang, booking `refunded`, notifikasi `refund_update`. Audit `admin.complete_refund`. Tidak ditemukan → `404 REFUND_NOT_FOUND`.

## Payout

### `GET /v1/admin/payouts/available`
Ringkasan earnings `available` per guide per mata uang: `[{ tourguide_id, guide_name, currency, amount, earnings_count }]`.

### `POST /v1/admin/payouts`
`{ "tourguide_id": "uuid", "currency": "IDR", "note": "..." }` → membundel **semua** earnings `available` guide di mata uang tsb menjadi `payouts` `pending`; earnings langsung ditandai `paid_out` + `payout_id`. Tidak ada saldo → `422 NO_AVAILABLE_EARNINGS`. Audit `admin.create_payout`.

### `POST /v1/admin/payouts/{id}/mark-paid`
`{ "reference": "no. referensi transfer", "note": "..." }` — keputusan wawancara 2026-10-19: transfer dilakukan **manual** di luar sistem. Payout → `paid` (+`paid_at`), notifikasi tipe `account` ke guide, audit `admin.payout_paid`. Tidak ada upload bukti transfer.

### `POST /v1/admin/payouts/{id}/cancel`
Hanya payout `pending` (`422 PAYOUT_NOT_PENDING`); earnings dikembalikan ke `available`. Audit `admin.payout_cancelled`.

### `GET /v1/admin/payouts`
Filter `?status=&tourguide_id=`.

## Revenue

### `GET /v1/admin/revenue`
Query: `?from=2026-01-01&to=2026-12-31&tourguide_id=&destination_id=` (tanggal `created_at` payment). **Semua angka dikelompokkan per mata uang** (tidak dijumlahkan lintas mata uang).

Response (product.md §41):
```json
{
  "by_currency": [
    { "currency": "IDR", "total_revenue": "25000", "paid": "22000", "pending": "2000", "refunded": "1000", "total_commission": "2200", "guide_payouts": "19800" }
  ],
  "by_tour": [ { "tour_schedule_id": "uuid", "title": "Tokyo City Tour", "currency": "IDR", "revenue": "600", "commission": "60" } ],
  "by_tour_guide": [ { "tourguide_id": "uuid", "currency": "IDR", "revenue": "800", "payout": "720", "commission": "80" } ]
}
```
`total_revenue` = jumlah payment `paid/partially_refunded/refunded`; `paid` = nominal setelah dikurangi refund; `pending` = jumlah payment berstatus `submitted` (bukti transfer yang menunggu verifikasi admin). `by_tour`/`by_tour_guide` maks 50 baris, urut revenue. Dihitung agregasi langsung dari `payments` join `bookings`/`tour_schedules` — **bukan** tabel ledger terpisah untuk MVP (*Default/Rekomendasi: pindah ke materialized summary table kalau query makin berat di Phase 3+*).

## Document Review

### `GET /v1/admin/documents` · `GET /v1/admin/documents/{id}` · `PATCH /v1/admin/documents/{id}/review`
List `?status=&traveller_id=`; detail menyertakan `file_url` presigned (setiap akses diaudit `admin.view_document`). Review: `{ "status": "verified" | "rejected", "reason": "..." }` (`reason` wajib saat menolak) → `verified_by=admin`; dokumen ditolak memicu notifikasi `document_reminder` ke traveller. Audit `admin.review_document`.

## Visa Data Management

### `GET/POST/PATCH/DELETE /v1/admin/visa-requirements`
CRUD `visa_requirements` (product.md §40 "Mengelola data visa"). Create wajib `destination_country_id`, `nationality_country_id`, `visa_required`, `official_source_url` (`https://`, selain itu `422 OFFICIAL_SOURCE_REQUIRED`); `travel_purpose` default `tourism`; kombinasi duplikat → `409 VISA_REQUIREMENT_EXISTS`. Setiap create/update mengisi `last_verified_at` (hari ini, atau nilai yang dikirim — tidak boleh di masa depan) dan `managed_by_admin_id = current_user.id` — ini satu-satunya sumber data visa di sistem (keputusan wawancara: manual CMS, bukan third-party API), jadi kedisiplinan update sangat penting untuk akurasi. Perubahan memicu `visa_reminder` ke traveller dengan trip `planning/upcoming` yang terdampak. List diurutkan `last_verified_at` terlama dulu. `DELETE` = hard delete.

## System Settings

### `GET /v1/admin/settings` · `PUT /v1/admin/settings/...`
`GET` mengembalikan map semua key (`commission_rate_default`, `refund_policy`, `supported_currencies`, `booking_hold_hours`). Update per key lewat endpoint khusus (respons = semua settings terbaru, audit `admin.update_setting`):

| Endpoint | Body | Validasi |
|---|---|---|
| `PUT /settings/commission-rate` | `{ "rate": 10 }` | 0–100 |
| `PUT /settings/refund-policy` | `{ "tiers": [ { "min_hours_before": 168, "percent": 100 }, ... ] }` | min 1 tier, percent 0–100, wajib ada tier `min_hours_before: 0` |
| `PUT /settings/supported-currencies` | `{ "currencies": ["IDR","USD"] }` | 1–30 kode ISO 4217 |
| `PUT /settings/booking-hold-hours` | `{ "hours": 24 }` | 1–72 |

## System & Support

### `GET /v1/admin/support-inbox`
List chat room `traveller_admin` + `guide_admin` yang sudah punya pesan, urut `last_message_at` DESC; `?unanswered=true` hanya room yang pesan terakhirnya bukan dari admin (product.md §42).

### `GET /v1/admin/chat-rooms/{id}/messages` · `POST /v1/admin/chat-rooms/{id}/assign`
History room support (cursor `?before=&limit=`); `assign` menjadikan admin pemanggil `assigned_admin_id` (room non-support → `404`). Audit `admin.assign_support_chat`. Membalas memakai `POST /v1/chat-rooms/{id}/messages` (admin pertama yang membalas otomatis di-assign).

### Broadcast: `POST /v1/admin/broadcasts/preview` · `POST /v1/admin/broadcasts` · `GET /v1/admin/broadcasts[/{id}]`
Permission `broadcasts.write`. Body `{ "title" (≤100), "body" (≤500), "audience" }`; preview hanya `audience` → `{ "recipient_count" }`. `audience` berisi **tepat satu** dari:
- `{ "roles": ["traveller", "tour_guide"] }`
- `{ "segment": "trip_country", "country_id" }` — traveller dengan trip `planning/upcoming/ongoing` ke negara tsb
- `{ "segment": "schedule_participants", "tour_schedule_id" }` — traveller dengan booking `paid/confirmed`
- `{ "segment": "destination_guides", "destination_id" }` — guide yang punya schedule `published/full/completed` di destinasi tsb

Hanya user `active` dan belum dihapus. Tidak valid → `422 INVALID_AUDIENCE`; tanpa penerima → `422 NO_RECIPIENTS`; maks 10 broadcast/jam per admin (`429 TOO_MANY_BROADCASTS`). Create → `202` dengan status `queued`; job `broadcast-dispatch` (tiap menit) menyimpan notifikasi tipe `announcement` per batch 1000, event WS `notification:new`, dan push FCM (multicast per 500 token). Status `sending → sent` (atau `failed` + `error`), `sent_count` menunjukkan progres. Audit `admin.create_broadcast`.

### `GET /v1/admin/audit-logs`
Query: `?actor_user_id=&action=&date_from=&date_to=`. Read-only, untuk investigasi insiden.
