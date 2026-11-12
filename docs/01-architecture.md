# 01 — Architecture

## 1. Gaya arsitektur: Modular Monolith

Satu Go binary, satu deployment di Railway, tapi dipecah tegas per domain module (package). Alasan:

- Tim/skala awal kecil → microservices (seperti diagram service-mesh di product.md §43) menambah biaya operasional (service discovery, network latency, distributed transaction) yang tidak sepadan di tahap MVP–Phase 4.
- Modular monolith tetap memisahkan **boundary domain** secara ketat di level code (tidak ada cross-module import langsung ke internal package lain, hanya lewat interface publik) — sehingga kalau suatu saat perlu dipecah jadi microservice (misal AI Service atau Chat Service karena beban beda), pemisahannya tinggal "angkat package-nya keluar", bukan rewrite total.
- Satu database (MySQL) dan satu proses WebSocket menyederhanakan konsistensi transaksi booking↔payment↔trip yang saling terkait erat.

> **Default/Rekomendasi — dapat diganti:** keputusan modular monolith sudah dikonfirmasi user. Detail pemisahan internal (nama package, dsb) adalah rekomendasi implementasi.

## 2. Struktur folder Go

```
backend/
├── cmd/
│   ├── api/main.go                 # entrypoint: load config, (opsional) migrate, buka DB/Redis, app.New, server + jobs, graceful shutdown
│   └── migrate/main.go             # CLI: up | down N | version | seed | create-admin EMAIL NAME
├── internal/
│   ├── app/                        # wiring semua module, router Gin (/healthz, /readyz, /api/v1), daftar job
│   ├── auth/                       # register/login, JWT + refresh token rotation, TOTP admin, email OTP, reset password
│   ├── user/                       # users, traveller_profiles, /me, ekspor & hapus akun, admin user management
│   ├── upload/                     # presigned upload R2 + verifikasi kepemilikan object key
│   ├── country/                    # countries, destinations, tourist_places, crowd_patterns (+ CMS admin)
│   ├── visa/                       # visa_requirements (admin CMS), visa lookup, passport checker
│   ├── tourguide/                  # tourguide_profiles, KYC, tour_schedules, search guide
│   ├── booking/                    # bookings, reviews, cancel + tier refund, job hold/complete/reminder
│   ├── payment/                    # rekening platform, bukti transfer + verifikasi admin, refund manual, guide_earnings, payouts, revenue
│   ├── trip/                       # trips (dibuat traveller), itineraries, itinerary_items
│   ├── document/                   # documents, checklist, OCR (lewat ai), review admin
│   ├── ai/                         # client OpenAI-compatible — rekomendasi/itinerary, AI chat, vision OCR (gambar)
│   ├── maps/                       # Google Maps proxy (Routes computeRoutes, Places searchText/details)
│   ├── chat/                       # chat_rooms, messages, WebSocket hub (Redis pub/sub), location_sessions
│   ├── notification/               # notifications, fcm_tokens, FCM push
│   ├── home/                       # agregasi GET /home (traveller) & GET /me/dashboard (guide)
│   ├── admin/                      # overview, system activity, settings, audit log, user activity
│   └── platform/                   # cross-cutting, tanpa business logic:
│       ├── apperr/                 # error terstruktur (status + code)
│       ├── audit/                  # audit_logs writer/reader
│       ├── authn/                  # JWT issuer/claims, principal di context
│       ├── cache/                  # go-redis client, rate limit, lock, JSON cache
│       ├── config/                 # env var loading + validasi fail-fast
│       ├── crypto/                 # AES-GCM field encryption, SHA-256/HMAC, random token
│       ├── database/               # GORM setup, golang-migrate runner, transaksi via context
│       ├── httpx/                  # binding/validasi request, pagination
│       ├── jobs/                   # robfig/cron scheduler + lock Redis per job
│       ├── logger/                 # slog JSON + redaksi
│       ├── mailer/                 # SMTP (STARTTLS, Gmail) + log driver
│       ├── middleware/             # request-id, recovery, access log, security headers, CORS, body limit, auth, RBAC, rate limit
│       ├── reqctx/                 # metadata request (IP, user agent, request id)
│       ├── response/               # standard success/error envelope helpers
│       ├── settings/               # system_settings (komisi, refund policy, mata uang, hold)
│       ├── storage/                # Cloudflare R2 client (S3-compatible SDK)
│       └── types/                  # Date, TimeOfDay, JSON column helper
├── migrations/                     # golang-migrate versioned .sql files (see 08-deployment-railway.md)
├── seeds/                          # countries.json + seeder
├── scripts/e2e_smoke.py            # E2E smoke test (lihat 10-testing-strategy.md)
├── docs/                           # <- dokumen ini
├── Dockerfile, railway.json, docker-compose.yml, Makefile, .env.example
└── go.mod
```

Module umumnya mengikuti struktur berikut (module kecil seperti `visa`, `document`, `maps`, `upload`, `home`, `admin` menggabungkannya dalam satu file):

```
internal/<module>/
├── handler.go     # Gin handler (HTTP layer) + method Routes(...) yang mendaftarkan route & RBAC module ini
├── service.go     # business logic / use case, orchestrate repository + external client
├── repository.go  # GORM query, satu-satunya tempat yang boleh tahu struktur tabel
├── model.go       # GORM struct (table definition)
└── dto.go         # request/response struct khusus API (bukan GORM model)
```

**Aturan boundary:** module A tidak boleh import `internal/B/repository.go` atau `model.go` langsung. Kalau module A butuh data dari module B, A memanggil `service.go` milik B (dependency injection via interface), bukan query langsung ke tabel B. Ini yang menjaga "modular" tetap nyata, bukan cuma pembagian folder kosmetik.

## 3. Komponen request flow

```
Client (mobile/web)
   │  HTTPS
   ▼
Gin Router ──► Middleware chain: request-id → recovery → (Sentry) → access log → security headers → CORS → body limit 1 MB
              → per group: rate-limit publik/IP | JWT auth → rate-limit user → RBAC (per route)
   │
   ▼
Handler (internal/<module>)
   │  bind & validate request (go-playground/validator)
   ▼
Service (business logic)
   │
   ├──► Repository (GORM) ──► MySQL
   ├──► Redis (rate limit, cache, lock, presence)
   ├──► External client: Google Maps / AI OpenAI-compatible / SMTP / FCM / Cloudflare R2
   └──► Chat Hub (lokal) ◄──► Redis Pub/Sub ◄──► instance lain ──► WebSocket connections
   │
   ▼
Response envelope (internal/platform/response) ──► Client
```

Untuk detail tiap endpoint lihat folder [03-api/](03-api/00-index.md). Untuk WebSocket lihat [06-realtime-chat.md](06-realtime-chat.md).

## 4. Dependency arah (siapa bergantung pada siapa)

```
admin      ──depends on──► booking, payment, user, country, tourguide, visa (read aggregation)
booking    ──depends on──► tourguide (schedule), user (traveller), notification
payment    ──depends on──► booking, tourguide (komisi, seat info), upload (bukti transfer), user, notification
trip       ──depends on──► country (destinasi), user
booking    ──depends on──► trip (validasi trip_id opsional, trip planning → upcoming saat confirmed)
ai         ──depends on──► country (candidate places + crowd data), trip, tourguide (kandidat guide), user
chat       ──depends on──► user, booking (booking reference in message), notification
notification──depends on─► (leaf — tidak depend ke siapa pun, dipanggil oleh module lain)
document   ──depends on──► ai (vision OCR), storage (R2)
visa       ──independent (CRUD + admin only, dibaca oleh document & trip untuk checklist)
auth, user ──foundational (semua module lain depend ke sini untuk identity)
```

Tidak ada siklus import (`A→B→A`). Ketergantungan dua arah saat runtime (booking ↔ trip, booking ↔ payment, tourguide ↔ booking, notification → chat hub untuk event realtime, user → semua module untuk ekspor/hapus akun) dipecah lewat interface kecil yang di-inject dengan setter di `internal/app/app.go` (`SetPayments`, `SetTrips`, `SetRealtime`, `AddAccountParticipant`, dst.).

## 5. Observability baseline

- **Logging:** `log/slog` terstruktur JSON, setiap request punya `request_id` yang di-propagate ke semua log line (lihat [08-deployment-railway.md](08-deployment-railway.md)).
- **Health check:** `GET /healthz` (liveness) dan `GET /readyz` (MySQL + Redis), dipakai Railway sebagai health check.
- **Error tracking:** Sentry Go SDK — aktif di production (`SENTRY_DSN`).
