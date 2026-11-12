# API — Chat (REST), WebSocket Ticket, Location Sharing, Notification

Melayani product.md §31–§34. Kontrak event WebSocket detail ada di [06-realtime-chat.md](../06-realtime-chat.md) — file ini berisi REST endpoint pendukung. Kode: `internal/chat/handler.go`, `internal/chat/service.go`, `internal/chat/location.go`, `internal/notification/handler.go`.

## Daftar endpoint

Path relatif terhadap `/api/v1`.

| Method | Path | Role | Keterangan |
|---|---|---|---|
| POST | `/ws/ticket` | semua (Bearer) | ticket sekali pakai untuk handshake WebSocket |
| GET | `/ws?ticket=...` | publik (pakai ticket) | upgrade WebSocket |
| GET | `/chat-rooms` | semua | room milik user, `?page=&per_page=` |
| POST | `/chat-rooms` | semua | get-or-create room |
| GET | `/chat-rooms/:id/messages` | participant (+ admin untuk room support) | `?before=<message_id>&limit=30` |
| POST | `/chat-rooms/:id/messages` | participant (+ admin untuk room support) | fallback REST kirim pesan |
| POST | `/chat-rooms/:id/messages/read` | participant (+ admin untuk room support) | |
| GET | `/bookings/:id/location-sharing` | traveller, tour_guide (pihak booking) | status sharing + posisi lawan |
| POST | `/bookings/:id/location-sharing` | traveller, tour_guide (pihak booking) | mulai sharing |
| DELETE | `/bookings/:id/location-sharing` | traveller, tour_guide (pihak booking) | hentikan sharing |
| PUT | `/bookings/:id/location` | traveller, tour_guide (pihak booking) | kirim posisi (fallback REST) |
| GET | `/notifications` | semua | `?unread_only=true&page=`, paginated |
| GET | `/notifications/unread-count` | semua | `{ "unread": n }` |
| POST | `/notifications/read-all` | semua | |
| POST | `/notifications/:id/read` | semua (owner) | |

`POST/DELETE /me/fcm-token` ada di [01-auth-user.md](01-auth-user.md#push-token). Endpoint admin chat (`/admin/support-inbox`, `/admin/chat-rooms/:id/messages`, `/admin/chat-rooms/:id/assign`) di [08-admin.md](08-admin.md#system--support).

## WebSocket ticket

### `POST /v1/ws/ticket`
**Auth:** Bearer → `{ "ticket": "<72 karakter>", "expires_in": 60 }`. Ticket disimpan di Redis (TTL 60 detik) dan hanya bisa dipakai **sekali** di `GET /api/v1/ws?ticket=...` (lihat [06-realtime-chat.md](../06-realtime-chat.md)). Access token tidak pernah ditaruh di URL.

## Chat — REST

### `GET /v1/chat-rooms`
**Auth:** Bearer — room di mana user adalah `participant_a_id`/`participant_b_id`, urut `last_message_at` DESC (room tanpa pesan di akhir). Tiap room: `id`, `type`, `booking_id`, `subject`, `counterpart` (`id`, `name`, `role`, `profile_photo_url`), `assigned_admin_id`, `last_message_at`, `last_message`, `unread_count`, `created_at`. Admin melihat room support lewat `/admin/support-inbox`, bukan di sini (admin bukan participant).

### `POST /v1/chat-rooms`
**Auth:** Bearer

Request: `{ "kind": "guide" | "support", "booking_id": "uuid", "subject": "Payment Problem", "participant_id": "uuid" }` → get-or-create room (`200`). `type` ditentukan otomatis dari role, bukan input client; satu room per pasangan (`pair_key`).
- **`kind=guide`** (traveller ↔ guide): `booking_id` wajib; pemanggil harus traveller pemilik booking atau guide pemilik schedule (selain itu `404 BOOKING_NOT_FOUND`); booking `failed` → `422 BOOKING_NOT_ACTIVE`; admin → `403`. Room `traveller_guide`, `participant_a`=traveller, `participant_b`=guide.
- **`kind=support`** (ke admin): traveller → `traveller_admin`, guide → `guide_admin`; `participant_b_id = NULL` (antrian support bersama — semua admin bisa membuka). `subject`/`booking_id` opsional. Admin membuka room support untuk user tertentu dengan `participant_id` (wajib bagi admin; target admin → `422 INVALID_PARTICIPANT`) dan otomatis menjadi `assigned_admin_id`.

### `GET /v1/chat-rooms/{id}/messages`
**Auth:** Bearer · akses: participant room, atau admin bila room support (`*_admin`). Selain itu `404 CHAT_ROOM_NOT_FOUND`.

Query: `?before=<message_id>&limit=30` (cursor pagination, default 30, maks 100; urut terbaru dulu). Pesan lampiran menyertakan `file_url` presigned.

### `POST /v1/chat-rooms/{id}/messages`
**Auth:** Bearer (akses sama) — fallback REST bila WebSocket gagal; body sama dengan payload event `message:send` tanpa `chat_room_id`: `{ "type": "text|image|document|location|booking_reference", "content": "...", "metadata": {} }`. Response `201` pesan tersimpan, dan broadcast `message:new` yang sama lewat Redis pub/sub.
- `text`: `content` 1–4000 karakter.
- `image`/`document`: `content` = `file_key` hasil `POST /v1/uploads/presign` purpose `chat_attachment` (diverifikasi milik pengirim).
- `location`: `metadata = { "lat", "lng", "label?" }` — aksi eksplisit share lokasi sekali.
- `booking_reference`: `metadata = { "booking_id" }` — booking harus melibatkan pengirim (admin bebas).

Admin pertama yang membalas room support yang belum di-assign otomatis menjadi `assigned_admin_id`. Penerima yang tidak online di WebSocket mendapat push FCM `chat_message`.

### `POST /v1/chat-rooms/{id}/messages/read`
**Auth:** Bearer — set `read_at = now()` untuk semua pesan di room ini yang dikirim pihak lain, lalu kirim event `message:read` ke lawan chat.

## Location sharing (Phase 4)

**Keputusan wawancara 2026-10-19:** opt-in per booking, auto-expire, hanya posisi terakhir. Syarat semua endpoint: pemanggil adalah traveller pemilik booking atau guide pemilik schedule (selain itu `404`), booking `confirmed` (`422 BOOKING_NOT_CONFIRMED`).

### `POST /v1/bookings/{id}/location-sharing`
`{ "duration_minutes": 240 }` (5–720). Hanya bisa dimulai dari 3 jam sebelum `starts_at` sampai 1 jam setelah `ends_at` tour (`422 OUTSIDE_TOUR_WINDOW`). `expires_at` = min(now + durasi, now + 12 jam, `ends_at` + 1 jam). Sesi aktif sebelumnya milik pemanggil dihentikan dulu. Response: `location_sessions` baru. Lawan menerima event `location:sharing` `{ booking_id, user_id, active: true, expires_at }`. Audit `location.sharing_started`.

### `GET /v1/bookings/{id}/location-sharing`
`{ "my_sharing": LocationSession|null, "counterpart_sharing": bool, "counterpart_position": { user_id, booking_id, lat, lng, accuracy_m, at, sharing_expires_at } | null }` — posisi lawan hanya selama lawan sedang berbagi.

### `DELETE /v1/bookings/{id}/location-sharing`
Hentikan sesi pemanggil (`revoked_at`), hapus posisi di Redis, lawan menerima `location:sharing` dengan `active: false`.

### `PUT /v1/bookings/{id}/location`
`{ "lat": -6.2, "lng": 106.8, "accuracy_m": 15 }` — fallback REST untuk event WebSocket `location:update`. Tanpa sesi aktif → `403 LOCATION_SHARING_INACTIVE`; maks 30 update/menit per user (`429 RATE_LIMITED`). Posisi disimpan di Redis `loc:{booking_id}:{user_id}` dengan TTL = sisa sesi lalu diteruskan ke lawan sebagai `location:update`.

## Notification

### `GET /v1/notifications`
**Auth:** Bearer — query `?unread_only=true&page=1`. List notifikasi milik user, terbaru dulu, paginated.

### `GET /v1/notifications/unread-count`
**Auth:** Bearer → `{ "unread": 3 }`.

### `POST /v1/notifications/{id}/read` · `POST /v1/notifications/read-all`
**Auth:** Bearer (ownership) — set `read_at` untuk satu / semua notifikasi user.

## Trigger notifikasi (internal, bukan endpoint publik)

Modul lain memanggil `notification.Service.Send(ctx, userID, Message{Type, Title, Body, Data, DedupeKey})` secara internal (bukan HTTP), yang:
1. Insert row `notifications` (bila `dedupe_key` sudah ada untuk user tsb, tidak dikirim ulang).
2. Kirim push via FCM ke semua `fcm_tokens` milik user (lihat [05-integrations.md](../05-integrations.md#firebase-cloud-messaging-fcm)); token yang ditolak FCM dihapus.
3. Kirim event WebSocket `notification:new` (in-app badge update tanpa refresh) — bila user sedang terhubung di instance mana pun.

Daftar trigger per tipe (product.md §34), sesuai kode saat ini:

| Event sumber | `notifications.type` |
|---|---|
| Admin approve bukti transfer | `payment_success` |
| Admin reject bukti transfer (berisi alasan + batas unggah ulang) / hold booking `pending` habis (job) | `payment_failure` |
| Booking confirmed (ke traveller & guide), tour selesai (ajakan review) | `booking_confirmation` |
| ±24 jam sebelum `starts_at` (job `tour-reminders`, ke traveller) | `tour_reminder` |
| ±24 jam sebelum `starts_at` (ke guide) | `schedule_reminder` |
| Pesan chat baru & penerima offline | `chat_message` |
| Checklist dokumen belum lengkap untuk trip ≤14 hari (job harian, 1×/minggu per trip) · dokumen ditolak admin | `document_reminder` |
| Admin mengubah data visa yang relevan dengan trip `planning/upcoming` | `visa_reminder` |
| Guide/admin ubah waktu atau meeting point schedule berpeserta | `schedule_change` |
| Booking dibatalkan | `booking_cancelled` |
| Admin menandai refund selesai ditransfer | `refund_update` |
| Hasil verifikasi KYC guide · payout ditandai paid · bukti transfer baru masuk (ke admin aktif dengan permission `payments.write`) | `account` |
| Broadcast admin (`/v1/admin/broadcasts`, job `broadcast-dispatch`) | `announcement` |
