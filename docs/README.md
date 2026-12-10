# Backend Documentation Pack — Traveller Assistant System

Dokumen teknis untuk membangun backend **Traveller Assistant System**, diterjemahkan dari `Trevora's product.md`. Ditulis untuk stack: **Go + Gin + GORM + MySQL, modular monolith, deploy di Railway**.

## Urutan baca yang disarankan

1. **[00-overview.md](00-overview.md)** — produk, role, siklus PLAN→SUPPORT, 8 prinsip non-negotiable (baca ini dulu, semua dokumen lain merujuk ke sini).
2. **[01-architecture.md](01-architecture.md)** — struktur folder Go, pembagian modul, request flow.
3. **[02-database-schema.md](02-database-schema.md)** — ERD + definisi semua tabel MySQL.
4. **[03-api/](03-api/00-index.md)** — spesifikasi endpoint REST, per domain:
   - [01-auth-user.md](03-api/01-auth-user.md) — auth, profile, RBAC
   - [02-country-destination.md](03-api/02-country-destination.md) — country, destination, tourist place, crowd info
   - [03-trip-itinerary-ai.md](03-api/03-trip-itinerary-ai.md) — trip planning, AI assistant, itinerary
   - [04-tourguide-booking.md](03-api/04-tourguide-booking.md) — tour guide, schedule, booking, review
   - [05-payment.md](03-api/05-payment.md) — pembayaran transfer bank manual + verifikasi admin, refund manual, payout
   - [06-document-visa-passport.md](03-api/06-document-visa-passport.md) — document checker, visa, passport
   - [07-chat-notification.md](03-api/07-chat-notification.md) — chat REST + notification
   - [08-admin.md](03-api/08-admin.md) — admin dashboard
5. **[04-auth-security.md](04-auth-security.md)** — JWT, TOTP admin, OTP email, RBAC matrix, enkripsi, verifikasi pembayaran oleh admin, R2 presigned URL, audit log, UU PDP.
6. **[05-integrations.md](05-integrations.md)** — AI OpenAI-compatible, SMTP (Gmail), Google Maps Platform, FCM, Cloudflare R2, Redis.
7. **[06-realtime-chat.md](06-realtime-chat.md)** — WebSocket lifecycle & event contract.
8. **[07-business-rules-state-machines.md](07-business-rules-state-machines.md)** — state machine booking/payment/trip, aturan privacy & disclaimer.
9. **[08-deployment-railway.md](08-deployment-railway.md)** — env vars, migration, health check, cron, backup.
10. **[09-roadmap-phases.md](09-roadmap-phases.md)** — mapping Phase 1-4 ke modul/endpoint + backlog Future Development.
11. **[10-testing-strategy.md](10-testing-strategy.md)** — unit/integration test, mock provider eksternal.

## Keputusan arsitektur (ringkas)

| Area | Keputusan |
|---|---|
| Bahasa & Framework | Go + Gin |
| Database | MySQL 8 (GORM untuk query, golang-migrate untuk migration SQL di `migrations/`) |
| Arsitektur | Modular Monolith (`internal/<modul>`, dirangkai di `internal/app/app.go`) |
| Deployment | Railway (Dockerfile + `railway.json`: pre-deploy `/app/migrate up`, health check `/readyz`) |
| Auth | JWT access (15 menit) + refresh token opaque berotasi (30 hari), **TOTP wajib untuk admin**, **sub-role admin** (`super_admin`/`finance`/`support`/`content`/`ops`, keputusan 2026-10-22), email OTP via **SMTP** (Gmail App Password), email terverifikasi sebelum booking |
| Payment | **Transfer bank manual** (keputusan 2026-10-22, tanpa payment gateway): rekening platform per mata uang dikelola admin, traveller unggah bukti transfer, **admin memverifikasi** (approve/reject), refund bertingkat ditransfer manual oleh admin ke rekening traveller (tersimpan terenkripsi), mata uang dipilih guide per schedule, komisi per guide (fallback global), payout **manual** oleh admin, hold slot 24 jam |
| AI | Endpoint **OpenAI-compatible** `/chat/completions` apa pun (OpenAI, OpenRouter, Groq, vLLM, Ollama, ...; keputusan 2026-10-22) via HTTP client sendiri (`internal/ai/openai.go`): structured output `json_schema` strict dengan fallback `json_object`, di balik interface `ai.Provider` |
| Trip | Dibuat traveller sendiri saat Plan Trip (status `planning`), booking opsional ditautkan |
| Realtime Chat | Self-hosted WebSocket (`gorilla/websocket`, handshake dengan ticket sekali pakai) + **Redis Pub/Sub** |
| Cache/Rate limit/Lock | **Redis** sejak awal (rate limit, lock job antar-instance, presence, cache AI & rute Maps) |
| Push Notification | Firebase Cloud Messaging (Android & iOS) |
| File Storage | Cloudflare R2 — **satu bucket** (`R2_BUCKET_NAME`) dengan prefix `public/` & `private/`, presigned URL |
| Data Visa/Destinasi | Manual via Admin CMS; negara di-seed dari `seeds/countries.json` |
| Crowd data | Pola perkiraan 0–100 diinput admin (`estimated`, label low/medium/high/very_high), selain itu `unavailable` |
| Klien | Mobile app (Android/iOS) + web admin dashboard (`../Admin-dashboard`, Next.js di Vercel lewat BFF; `BFF_SHARED_SECRET` meneruskan IP admin asli) |
| Broadcast | Admin mengirim notifikasi `announcement` ke semua/per role atau segmen (trip ke negara, peserta schedule, guide di destinasi), dikirim job `broadcast-dispatch` |
| Environment & CI | Railway staging + production, GitHub Actions (`.github/workflows/ci.yml`) |
| Privasi | Ekspor data sinkron (`GET /api/v1/me/export`) + hapus akun langsung anonymize (`POST /api/v1/me/delete`) sesuai UU PDP, KYC tour guide |

Keputusan di atas hasil wawancara dengan pemilik produk (wawancara awal + **keputusan wawancara 2026-10-19** yang mengganti Midtrans→Xendit, OpenAI-compatible→Claude, model Trip, dan menambah Redis/TOTP/UU PDP; lalu **keputusan 2026-10-22** yang menghapus Xendit → transfer manual, mengganti Claude → OpenAI-compatible, dan Resend → SMTP). Keputusan teknis tambahan yang **tidak** ditanyakan secara eksplisit (bcrypt, slog, robfig/cron, dsb) ditandai di masing-masing dokumen dengan label **"Default/Rekomendasi — dapat diganti"**.

## Menjalankan lokal

Prasyarat: Go (versi di `go.mod`), Docker (compose), `curl`.

```bash
# 1. Dependensi lokal: MySQL 8.4, Redis 7.4, SeaweedFS S3 (pengganti R2) di port 3306/6379/9000
docker compose up -d mysql redis s3      # atau: make deps-up

# 2. Buat bucket S3 lokal "trevora" (sekali saja)
make bucket

# 3. Konfigurasi
cp .env.example .env
#    isi JWT_ACCESS_SECRET  (openssl rand -base64 48)
#    isi ENCRYPTION_KEY     (openssl rand -base64 32  → harus base64 dari tepat 32 byte)

# 4. Migration + seed negara
make migrate                              # = go run ./cmd/migrate up

# 5. Jalankan API (http://localhost:8080)
make run
```

Dengan `.env.example` apa adanya: pembayaran berjalan manual (admin menambah rekening platform via `POST /api/v1/admin/bank-accounts`, traveller mengunggah bukti, admin approve via `POST /api/v1/admin/payments/{id}/approve`; tidak ada gateway atau fake gateway), email & kode OTP dicetak ke log (`SMTP_USERNAME` kosong), push dicatat di log, endpoint AI menjawab `503 AI_NOT_CONFIGURED` sampai `AI_MODEL` diisi (plus `AI_API_KEY` untuk api.openai.com, atau `AI_BASE_URL` ke server lokal seperti Ollama), Maps `503` sampai `GOOGLE_MAPS_API_KEY` diisi. Admin pertama: `ADMIN_PASSWORD='min-12-karakter' go run ./cmd/migrate create-admin admin@trevora.test "Admin"` (login lalu setup TOTP). Cek: `curl localhost:8080/readyz`. Test: `make test-unit`, `make lint`, dan E2E `scripts/e2e_smoke.py` — lihat [10-testing-strategy.md](10-testing-strategy.md).

## Status dokumen

Dokumen ini mencakup **Phase 1–4 penuh** dan sudah diselaraskan dengan kode di `backend/` (migration, route, config, jobs). **Kode adalah sumber kebenaran**: bila perilaku kode berubah, dokumen ini wajib ikut diperbarui.
