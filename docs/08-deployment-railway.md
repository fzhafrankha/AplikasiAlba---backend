# 08 — Deployment (Railway)

> Diperbarui sesuai **keputusan wawancara 2026-10-19** (Redis sejak awal, environment **staging + production**, CI GitHub Actions, auto-deploy dari `main`) dan **keputusan 2026-10-22** (Xendit dihapus → transfer manual tanpa env payment, AI OpenAI-compatible, email SMTP Gmail). Sumber kebenaran: `internal/platform/config/config.go`, `.env.example`, `Dockerfile`, `railway.json`, `internal/app/app.go` (jobs), `cmd/migrate/main.go`.

## 1. Topologi service di Railway

```
Railway Project: trevora-backend
├── Environment: staging     (akun Gmail/SMTP & AI terpisah dari production, rekening bank dummy, data dummy)
│   ├── Service: api   (Dockerfile, ≥1 instance)
│   ├── Plugin: MySQL
│   └── Plugin: Redis
└── Environment: production
    ├── Service: api   (Dockerfile, ≥2 instance disarankan — aman karena state realtime di Redis)
    ├── Plugin: MySQL  (backup harian aktif)
    └── Plugin: Redis
```

Satu service `api` menjalankan modular monolith (REST + WebSocket di port yang sama) **dan** scheduler cron in-process (`RUN_JOBS=true`). Setiap eksekusi job mengambil lock Redis `job:{name}`, sehingga dengan beberapa instance setiap job hanya berjalan di **satu** instance per jadwal. Object storage = Cloudflare R2 (di luar Railway).

## 2. Environment Variables

Dibaca `config.Load()`; contoh lengkap di `.env.example`. "Wajib deployed" = wajib bila `APP_ENV` = `staging`/`production` — aplikasi **fail-fast** saat startup (dan `cmd/migrate` juga) bila kosong/tidak valid.

| Var | Default kode | Wajib deployed | Keterangan |
|---|---|---|---|
| `APP_ENV` | `development` | — | `development` / `staging` / `production` / `test`. Staging/production: Gin release mode, HSTS aktif |
| `PORT` | `8080` | — | otomatis di-inject Railway |
| `PUBLIC_BASE_URL` | `http://localhost:8080` | — | URL publik API (informasional; tidak wajib) |
| `DATABASE_URL` | — | ✓ (juga dev) | `mysql://user:pass@host:port/db` dari plugin MySQL Railway (dikonversi ke DSN go-sql-driver; pool 25 open / 10 idle) |
| `REDIS_URL` | `redis://localhost:6379/0` | (plugin) | dari plugin Redis Railway |
| `MIGRATE_ON_START` | `false` | — | `true` → API menjalankan migration + seed negara saat start. Di Railway biarkan `false` dan pakai pre-deploy command (§3); `.env.example` lokal mengisi `true` |
| `RUN_JOBS` | `true` | — | `false` untuk instance yang tidak boleh menjalankan scheduler |
| `CORS_ALLOWED_ORIGINS` | kosong | — | origin web admin dashboard (dipisah koma), misal `https://admin.trevora.app`; REST dashboard lewat BFF (server-to-server), tetapi origin ini tetap wajib untuk origin check WebSocket chat yang tersambung langsung dari browser |
| `CLIENT_IP_HEADER` | kosong | — | header berisi IP klien asli yang di-set edge proxy (dipakai sebagai `gin.TrustedPlatform`), misal `X-Real-IP` |
| `BFF_SHARED_SECRET` | kosong | disarankan | rahasia bersama dengan BFF admin dashboard (Next.js di Vercel), min 32 byte. Bila header `X-Trevora-BFF-Secret` cocok, backend memakai `X-Trevora-Client-IP`/`X-Trevora-Client-UA` sebagai IP/UA klien (audit log, rate limit). Kosong = header itu diabaikan |
| `TRUSTED_PROXIES` | kosong | — | daftar IP/CIDR proxy terpercaya untuk `X-Forwarded-For` (koma). Kosong = tidak percaya proxy mana pun |
| `JWT_ACCESS_SECRET` | secret dev tetap | ✓ (≥ 32 byte) | HMAC access token. Generate: `openssl rand -base64 48` |
| `ENCRYPTION_KEY` | key dev tetap | ✓ | base64 dari **tepat 32 byte** (AES-256-GCM untuk paspor, rekening bank, TOTP secret). **Key HMAC OTP diturunkan dari key ini** (`HMAC(ENCRYPTION_KEY, "trevora-otp-v1")`) — tidak ada `OTP_HMAC_SECRET`. Generate: `openssl rand -base64 32` |
| `ACCESS_TOKEN_TTL` | `15m` | — | durasi Go |
| `REFRESH_TOKEN_TTL` | `720h` (30 hari) | — | durasi Go |
| `SMTP_HOST` | `smtp.gmail.com` | — | [05-integrations.md](05-integrations.md#email-smtp-gmail). STARTTLS wajib |
| `SMTP_PORT` | `587` | — | port submission STARTTLS (465/SMTPS tidak didukung) |
| `SMTP_USERNAME` | kosong (→ email dicetak ke log) | ✓ | alamat Gmail pengirim |
| `SMTP_PASSWORD` | kosong | ✓ | **Gmail App Password** (butuh 2-Step Verification), bukan password akun |
| `EMAIL_FROM` | `Trevora <no-reply@example.com>` | ✓ | harus alamat Gmail `SMTP_USERNAME` atau alias "Send mail as" yang terverifikasi |
| `AI_BASE_URL` | `https://api.openai.com/v1` | — | endpoint OpenAI-compatible apa pun ([05-integrations.md](05-integrations.md#ai-openai-compatible)) |
| `AI_API_KEY` | kosong | ✓ hanya bila `AI_BASE_URL` = `api.openai.com` | Bearer token ke provider |
| `AI_MODEL` | kosong (→ `503 AI_NOT_CONFIGURED`) | ✓ | chat, rekomendasi, itinerary |
| `AI_VISION_MODEL` | = `AI_MODEL` | — | OCR dokumen (gambar saja) |
| `AI_MAX_OUTPUT_TOKENS` | `8000` | — | batas token output (`max_tokens`) per panggilan AI |
| `AI_TIMEOUT` | `120s` | — | durasi Go, timeout HTTP per percobaan ke provider |
| `GOOGLE_MAPS_API_KEY` | kosong (→ `503 MAPS_UNAVAILABLE`) | ✓ | |
| `FIREBASE_SERVICE_ACCOUNT_JSON` | kosong (→ push dicatat di log) | ✓ | base64 dari JSON service account |
| `R2_ACCOUNT_ID` | kosong | — | dibaca tapi tidak dipakai (endpoint lengkap di `R2_ENDPOINT`) |
| `R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY` | kosong | ✓ | |
| `R2_BUCKET_NAME` | kosong | ✓ | **satu bucket** dengan prefix `public/` dan `private/` |
| `R2_ENDPOINT` | kosong (→ upload dinonaktifkan) | ✓ | `https://<account>.r2.cloudflarestorage.com` |
| `R2_PUBLIC_BASE_URL` | kosong | — | base URL publik untuk object `public/...` (custom domain R2); kosong → URL foto publik kosong |
| `SENTRY_DSN` | kosong | — | opsional; bila diisi Sentry diinisialisasi dan error 5xx/panic dilaporkan (tanpa PII) |

Secret hanya di Railway Variables; repo hanya berisi `.env.example` (`.env` di-gitignore). Tidak ada env var payment: rekening tujuan transfer dikelola admin lewat `/api/v1/admin/bank-accounts` (keputusan 2026-10-22).

**Risiko email di Railway (keputusan 2026-10-22):** Railway memblokir koneksi **SMTP keluar** pada plan **Free/Trial/Hobby**, dan SMTP hanya berjalan di plan **Pro**. Kebijakan ini bisa berubah, jadi **verifikasi di plan Anda** dengan mengirim email OTP uji dari staging sebelum go-live. Bila diblokir, OTP verifikasi & reset password tidak terkirim (log `smtp dial: ...`). Batas kirim Gmail juga berlaku: sekitar 500 email/hari untuk akun pribadi, sekitar 2.000/hari untuk Google Workspace.

**IP klien di Railway:** rate limit per IP dan audit log memakai `c.ClientIP()` Gin. Tanpa `CLIENT_IP_HEADER`/`TRUSTED_PROXIES`, semua request terlihat berasal dari IP edge Railway (rate limit publik jadi bersama untuk semua user). Isi `CLIENT_IP_HEADER` dengan header yang di-set edge Railway (misal `X-Real-IP` atau `X-Forwarded-For` paling kiri lewat `TRUSTED_PROXIES`) — **header yang benar wajib diverifikasi di deployment aktual** (log header request di staging) sebelum dipakai, karena header yang bisa di-set client sendiri memungkinkan bypass rate limit.

## 3. Migration Strategy

- File versioned SQL di `migrations/NNNNNN_name.up.sql` / `.down.sql` (golang-migrate, di-embed ke binary). **Tidak** pakai GORM AutoMigrate. Skema saat ini: `000001_core` … `000005_documents_notifications_chat_ai` ([02-database-schema.md](02-database-schema.md)).
- Binary `cmd/migrate` ikut dalam image Docker sebagai `/app/migrate`:

  | Perintah | Fungsi |
  |---|---|
  | `migrate up` | jalankan migration pending **lalu** seed negara (idempotent) |
  | `migrate down N` | rollback N migration (default 1; manual saja) |
  | `migrate version` | cetak versi skema + flag dirty |
  | `migrate seed` | insert negara referensi yang belum ada |
  | `migrate create-admin EMAIL NAME` | buat admin pertama; password dari env `ADMIN_PASSWORD` (min 12 karakter), email langsung terverifikasi; TOTP disetup saat login pertama |

  Lokal: `make migrate` (= `go run ./cmd/migrate up` dengan `.env`).
- Railway **pre-deploy command**: `/app/migrate up` dijalankan sebelum instance baru menerima traffic (seed `system_settings` default ada di migration `000001`, seed negara ikut `up`).
- Migration wajib **backward compatible** dengan versi kode sebelumnya (expand → migrate → contract) karena deploy overlap menjalankan versi lama & baru bersamaan sesaat.
- Rollback: `migrate down 1` manual lewat Railway shell — tidak otomatis.
- Admin pertama: `ADMIN_PASSWORD=... /app/migrate create-admin admin@trevora.app "Admin Trevora"` (Railway shell, atau `go run ./cmd/migrate create-admin ...` lokal). Admin berikutnya dibuat via `POST /api/v1/admin/users`.

## 4. Build, Health Check & Zero-downtime

- **Build:** `Dockerfile` multi-stage (`golang:1.26-alpine` → `gcr.io/distroless/static-debian12:nonroot`), menghasilkan `/app/api` (ENTRYPOINT) dan `/app/migrate`, plus zoneinfo (wajib untuk lokalisasi jadwal tour) dan CA certs.
- **`railway.json`** (di root repo) mengonfigurasi service:
  ```json
  {
    "build": { "builder": "DOCKERFILE", "dockerfilePath": "Dockerfile" },
    "deploy": {
      "preDeployCommand": ["/app/migrate up"],
      "healthcheckPath": "/readyz",
      "healthcheckTimeout": 60,
      "restartPolicyType": "ON_FAILURE",
      "restartPolicyMaxRetries": 5,
      "overlapSeconds": 30,
      "drainingSeconds": 30
    }
  }
  ```
  Builder Dockerfile, migration di pre-deploy, health check `/readyz`, restart saat gagal, overlap 30 detik antar versi dan draining 30 detik saat instance lama dihentikan.
- `GET /healthz` — liveness (proses hidup), tidak dicatat di access log.
- `GET /readyz` — readiness: ping MySQL + Redis (timeout 3 detik); `503` bila salah satu gagal. Dipakai sebagai Railway health check path.
- **Graceful shutdown:** saat SIGTERM, kirim close frame `1012` ke semua WebSocket lokal, `http.Server.Shutdown` menunggu request berjalan maks 25 detik, hentikan scheduler (menunggu job berjalan selesai), tutup DB. Timeout server: read header 10 detik, read 30 detik, write 150 detik (panggilan AI bisa lama), idle 120 detik.
- **WebSocket saat redeploy:** koneksi di instance lama terputus; client **wajib** auto-reconnect dengan backoff (ticket baru). Pesan tetap tersimpan di DB.

## 5. CI/CD (GitHub Actions)

`.github/workflows/ci.yml` (job `test`) pada setiap push ke `main` dan setiap pull request, dengan service container MySQL 8.4 (`trevora_test`) dan Redis 7.4, env `TEST_DATABASE_URL=mysql://root:root@127.0.0.1:3306/trevora_test` dan `TEST_REDIS_URL=redis://127.0.0.1:6379/1`:
1. `gofmt -l .` harus kosong.
2. `go vet ./...`.
3. `golangci-lint` v2.5.0 (konfigurasi `.golangci.yml`).
4. `go test -race -count=1 ./...` (unit + integration — lihat [10-testing-strategy.md](10-testing-strategy.md)).
5. `CGO_ENABLED=0 go build ./cmd/...`.
6. `docker build`.

Railway terhubung ke repo GitHub: branch `main` → auto-deploy ke **staging** setelah CI hijau ("Wait for CI"); production di-deploy dengan promote/branch `production` secara manual setelah smoke test staging (`scripts/e2e_smoke.py` ditujukan untuk server dev lokal — lihat [10-testing-strategy.md](10-testing-strategy.md)).

## 6. Logging & Monitoring

- `log/slog` JSON ke stdout (level debug di development), access log per request menyertakan `request_id`, `user_id`, `method`, `path` (route template), `status`, `duration_ms`, `ip`; error 5xx di level error. Field sensitif di-redact oleh logger.
- Header `X-Request-ID` diteruskan/dibuat per request dan ikut di audit log.
- Sentry (`SENTRY_DSN`, opsional) untuk panic/error 5xx dengan konteks request (`SendDefaultPII: false`).
- Alert minimum (*Default/Rekomendasi*): `/readyz` gagal, rasio 5xx > 2%, antrean verifikasi menumpuk (`payments_awaiting_verification` / `refunds_to_transfer` di `/api/v1/admin/overview`), error AI provider berulang, kegagalan kirim email (`smtp ...` di log), log `job failed`.

## 7. Scheduled Jobs (Cron)

In-process `robfig/cron/v3` (zona UTC) + **lock Redis** `job:{name}` (`SET NX`, TTL = timeout job 5 menit) per eksekusi — instance yang tidak mendapat lock melewati jadwal itu. Didaftarkan di `internal/app/app.go`; hanya berjalan bila `RUN_JOBS=true`.

| Job | Jadwal (UTC) | Fungsi |
|---|---|---|
| `booking-expire-holds` | `*/5 * * * *` (tiap 5 menit) | booking **`pending`** dengan `hold_expires_at` lewat → `cancelled` (`system`), lepas slot, notifikasi `payment_failure`. Booking `awaiting_verification` (bukti sedang diverifikasi) **tidak** di-expire |
| `booking-complete-tours` | `*/15 * * * *` | schedule `published/full` yang `ends_at` lewat → `completed`; booking `confirmed` → `completed`, `guide_earnings` → `available`, notifikasi ajakan review |
| `tour-reminders` | `5 * * * *` (tiap jam, menit 5) | tour yang mulai 24–25 jam lagi → `tour_reminder` ke traveller, `schedule_reminder` ke guide (dedupe per schedule) |
| `trip-status-sync` | `15 * * * *` (tiap jam, menit 15) | trip `planning/upcoming` → `ongoing` saat `start_date` (kalender UTC) tercapai; → `completed` setelah `end_date` |
| `document-reminders` | `0 2 * * *` (harian 02:00 UTC = 09:00 WIB) | trip mulai ≤ 14 hari dengan checklist belum lengkap → `document_reminder` (dedupe 1× per minggu per trip) |
| `auth-cleanup` | `30 3 * * *` (harian 03:30 UTC) | hapus refresh token yang kedaluwarsa > 24 jam dan OTP > 7 hari |
| `idempotency-cleanup` | `45 3 * * *` (harian 03:45 UTC) | hapus `idempotency_keys` > 7 hari |
| `broadcast-dispatch` | `* * * * *` (tiap menit, timeout 15 menit) | kirim broadcast admin `queued` (dan lanjutkan `sending` yang terputus): notifikasi `announcement` + push, dedupe per broadcast |

Tidak ada job ekspor data, expiry location session (sesi otomatis tidak aktif setelah `expires_at`), maupun rekonsiliasi payment (keputusan 2026-10-22: tidak ada gateway, verifikasi oleh admin).

## 8. Backup

- Railway MySQL: backup otomatis harian di production; uji restore ke staging minimal sekali sebelum go-live.
- R2: aktifkan object versioning/lifecycle sesuai kebijakan retensi (*Default/Rekomendasi*); file dokumen/KYC user yang dihapus akun sudah dihapus aplikasi.
