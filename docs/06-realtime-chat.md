# 06 — Realtime Chat (WebSocket)

Melayani product.md §32–§33 dan §31 (location sharing). Implementasi: self-hosted `gorilla/websocket` (keputusan wawancara), bukan managed service. **Keputusan wawancara 2026-10-19:** fan-out antar-instance memakai **Redis Pub/Sub** sejak awal, sehingga API bisa dijalankan >1 instance. Kode: `internal/chat/handler.go` (`ws`, `dispatch`), `internal/chat/hub.go`, `internal/chat/service.go`, `internal/chat/location.go`.

## 1. Connection Lifecycle

```
Client ──► POST /api/v1/ws/ticket (Bearer) → { ticket, expires_in: 60 } (Redis ws:ticket:{ticket}, TTL 60 detik)
   │
   ▼
Client ──► GET /api/v1/ws?ticket=<ticket>  (upgrade ke WebSocket)
   │
   ▼
Handshake: GETDEL ws:ticket:{ticket} di Redis → principal (user_id + role); ticket tidak valid/terpakai → 401 INVALID_WS_TICKET
   │
   ▼
Hub.register(client) — registry lokal map[userID]set(*client) (1 user bisa multi-device) + presence Redis
   │
   ▼
Server kirim event `connected` → loop ReadMessage (client→server event) / writePump (server→client)
   │
   ▼
Disconnect (close/error/read timeout) ──► Hub.unregister(client)
```

- **Auth saat handshake:** hanya **ticket sekali pakai** (bukan access token di query string, karena URL bisa tercatat di log proxy). Ticket menyimpan principal saat diterbitkan; koneksi tetap hidup setelah access token kedaluwarsa. *Catatan:* saat ini koneksi yang sudah terbuka **tidak** diputus otomatis bila user dinonaktifkan admin — client akan gagal saat minta ticket baru.
- **Origin check:** klien mobile tidak mengirim Origin; bila Origin ada, harus termasuk `CORS_ALLOWED_ORIGINS`.
- **Batas:** frame masuk maks 16 KB; buffer kirim 64 event per koneksi (event untuk konsumen lambat di-drop — pesan tetap tersimpan, client sinkron ulang lewat history saat reconnect). Rate limit HTTP berlaku untuk REST; event `location:update` dibatasi 30/menit per user.
- **Heartbeat:** server mengirim ping setiap 30 detik; koneksi tanpa pong selama 60 detik ditutup. Client juga boleh mengirim event `ping` (dibalas `pong`).
- **Shutdown/redeploy:** saat SIGTERM server mengirim close frame `1012 service restart` ke semua koneksi lokal; client **wajib** auto-reconnect dengan backoff (minta ticket baru).

## 2. Hub Design (in-process + Redis Pub/Sub)

```go
type Hub struct {
    mu    sync.RWMutex
    users map[string]map[*client]struct{} // key: userID
    rdb   *redis.Client
}

func (h *Hub) SendToUsers(ctx context.Context, users []string, ev Event) // publish ke Redis
func (h *Hub) SendToRole(ctx context.Context, role string, ev Event)    // semua koneksi dengan role tsb (antrian support admin)
func (h *Hub) Online(ctx context.Context, userID string) bool           // presence lintas instance
```

Setiap instance punya hub lokal (koneksi milik instance itu). Semua event dikirim dengan `PUBLISH ws:events` (satu channel) berisi `{ users: [...], role: "...", data: <event> }`; setiap instance `SUBSCRIBE ws:events` (reconnect otomatis bila putus) dan meneruskan ke koneksi lokal yang cocok. Bila publish ke Redis gagal, event dikirim ke koneksi lokal saja. Presence disimpan sebagai Redis key `presence:{user_id}` (TTL 75 detik, diperbarui tiap ping) — dipakai untuk memutuskan fallback push FCM.

## 3. Message Schema (event contract)

Semua event dibungkus envelope seragam:
```json
{ "event": "message:new", "payload": { ... } }
```

| Event (client→server) | Payload |
|---|---|
| `message:send` | `{ "chat_room_id": "uuid", "type": "text\|image\|document\|location\|booking_reference", "content": "...", "metadata": {}, "client_message_id": "opsional" }` |
| `typing` | `{ "chat_room_id": "uuid" }` |
| `message:read` | `{ "chat_room_id": "uuid" }` — tandai pesan pihak lain di room sebagai dibaca |
| `location:update` | `{ "booking_id": "uuid", "lat": ..., "lng": ..., "accuracy_m": ... }` — butuh sesi location sharing aktif |
| `ping` | `{}` |

| Event (server→client) | Payload |
|---|---|
| `connected` | `{ "user_id": "uuid" }` — segera setelah upgrade |
| `message:ack` | `{ "client_message_id": "...", "message": {...} }` — hanya ke koneksi pengirim, setelah pesan tersimpan |
| `message:new` | pesan tersimpan penuh (`id`, `chat_room_id`, `sender_id`, `type`, `content`, `file_url`, `metadata`, `read_at`, `created_at`) — ke semua participant room (termasuk device lain pengirim); room support yang belum di-assign → broadcast ke semua admin yang terhubung |
| `typing` | `{ "chat_room_id": "uuid", "user_id": "uuid" }` — ke lawan chat |
| `message:read` | `{ "chat_room_id": "uuid", "reader_id": "uuid", "read_at": "..." }` — ke lawan chat |
| `notification:new` | row notifikasi yang baru disimpan (lihat [03-api/07-chat-notification.md](03-api/07-chat-notification.md)) |
| `location:sharing` | `{ "booking_id", "user_id", "active": true\|false, "expires_at"? }` — ke pihak lawan saat sharing dimulai/dihentikan |
| `location:update` | `{ "user_id", "booking_id", "lat", "lng", "accuracy_m", "at", "sharing_expires_at" }` — hanya ke pihak lawan booking |
| `pong` | `{ "at": "..." }` |
| `error` | `{ "code": "...", "message": "...", "ref": "client_message_id atau kosong" }` — misal `INVALID_EVENT`, `UNKNOWN_EVENT`, `VALIDATION_ERROR`, `CHAT_ROOM_NOT_FOUND` |

Server, saat terima `message:send`: cek akses room (participant, atau admin untuk room support — sama dengan REST), validasi per tipe, insert ke `messages`, update `last_message_at`/`last_sender_id`, lalu broadcast `message:new`. Penerima yang tidak punya koneksi aktif di instance mana pun (presence Redis) mendapat FCM push (`chat_message`) sebagai fallback — **tidak** mengandalkan WebSocket semata untuk delivery guarantee. `client_message_id` tidak disimpan di DB (tidak ada dedupe server-side); client memakai `message:ack` untuk mencocokkan pesan lokal.

## 4. Tiga jenis chat room

Sesuai product.md §32 — ditegakkan di level pembuatan room ([03-api/07-chat-notification.md](03-api/07-chat-notification.md)), bukan di WebSocket layer:

| Tipe | Participant | Kegunaan |
|---|---|---|
| `traveller_guide` | traveller ↔ tour_guide (butuh booking di antara keduanya) | meeting point, jadwal, perubahan perjalanan |
| `traveller_admin` | traveller ↔ antrian admin (`participant_b_id` NULL, `assigned_admin_id` opsional) | customer support, booking/payment problem |
| `guide_admin` | tour_guide ↔ antrian admin | pengelolaan jadwal, booking, administrasi |

## 5. Content type khusus

- `image`/`document`: `content` = `file_key` purpose `chat_attachment` (prefix `private/chat/{user_id}/`); response menyertakan `file_url` presigned.
- `location`: `metadata = { "lat": ..., "lng": ..., "label"? }` — **hanya** dikirim atas aksi eksplisit user (share lokasi sekali), bukan streaming.
- `booking_reference`: `metadata = { "booking_id": "uuid" }` — client render sebagai card ringkas booking di dalam chat.

## 6. Location Sharing (Phase 4)

**Keputusan wawancara 2026-10-19:** opt-in per booking, auto-expire, hanya posisi terakhir. Endpoint REST (`/api/v1/bookings/{id}/location-sharing`, `/api/v1/bookings/{id}/location`) ada di [03-api/07-chat-notification.md](03-api/07-chat-notification.md#location-sharing-phase-4).

- Syarat: booking `confirmed`, pemanggil traveller pemilik booking atau guide pemilik schedule; viewer = pihak lawan.
- Hanya bisa dimulai antara 3 jam sebelum `starts_at` dan 1 jam setelah `ends_at` tour; durasi 5–720 menit, berakhir paling lambat `ends_at` + 1 jam (maks 12 jam).
- Posisi dikirim lewat event `location:update` (atau `PUT .../location`), disimpan di Redis `loc:{booking_id}:{user_id}` dengan TTL = sisa sesi, lalu di-forward ke lawan. Tidak ada riwayat di MySQL; `location_sessions` hanya mencatat consent (mulai/berakhir/revoke). Sesi lewat `expires_at` otomatis tidak aktif (tidak perlu job).


## Pemutusan koneksi saat akses dicabut

Saat admin menonaktifkan/mengubah role user atau user menghapus akunnya, backend menerbitkan event internal `kick` lewat Redis pub/sub; setiap instance menutup semua koneksi WebSocket user tersebut (close code 1008 `session revoked`). Klien harus login ulang sebelum membuka koneksi baru (tiket WS hanya bisa diambil dengan access token yang masih valid).
