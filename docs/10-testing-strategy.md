# 10 — Testing Strategy

## 1. Piramida test

```
        ┌─────────────┐
        │   E2E smoke │   scripts/e2e_smoke.py terhadap server dev yang sedang jalan (manual / sebelum rilis)
        ├─────────────┤
        │ Integration │   seluruh app HTTP (httptest) + MySQL & Redis nyata — internal/app, internal/chat
        ├─────────────┤
        │     Unit    │   logika murni + client provider vs server palsu (crypto, refund policy, uang, AI, SMTP)
        └─────────────┘
```

Perintah:

| Perintah | Isi |
|---|---|
| `make test-unit` | `go test -short ./...` — integration test otomatis di-skip bila `TEST_DATABASE_URL`/`TEST_REDIS_URL` tidak di-set |
| `make test` | `go test -race -count=1 ./...` — set `TEST_DATABASE_URL` & `TEST_REDIS_URL` dulu (misal ke container `make deps-up`) agar integration test ikut jalan |
| `make lint` | `go vet ./...` + `golangci-lint run` (`.golangci.yml`) |
| `python3 scripts/e2e_smoke.py ...` | E2E smoke test (§4) |

## 2. Unit Test (yang ada saat ini)

- Tools: Go stdlib `testing` (tanpa testify/mock framework).

| File | Test | Cakupan |
|---|---|---|
| `internal/platform/crypto/crypto_test.go` | `TestCipherRoundTripAndTamper`, `TestRandomDigits` | AES-GCM round-trip, ciphertext yang diubah ditolak, kode OTP numerik |
| `internal/platform/settings/settings_test.go` | `TestRefundPolicyPercentFor` | tier refund (batas 168/48 jam) dan label tier |
| `internal/payment/model_test.go` | `TestRoundAmount` | pembulatan nominal per mata uang (IDR bilangan bulat, dst.) |
| `internal/platform/types/types_test.go` | `TestDateAndTimeOfDayJSON` | (de)serialisasi `date` dan `HH:MM` |
| `internal/ai/openai_test.go` | `TestJSONSchemaRequest` | request `POST /chat/completions` ke server httptest: header `Authorization`, `response_format` `json_schema` strict, decode output |
| | `TestFallsBackToJSONObject` | provider menolak `json_schema` (400) → diulang sekali dengan `json_object` |
| | `TestFinishReasonsAndRetries` | `503` di-retry; `finish_reason=length` → `AI_INCOMPLETE`; `content_filter` → `AI_REFUSED` |
| | `TestImageSentAsDataURIAndPDFRejected` | OCR memakai `AI_VISION_MODEL`, gambar dikirim sebagai data URI base64; PDF → `OCR_UNSUPPORTED_FILE` tanpa memanggil provider |
| `internal/platform/mailer/mailer_test.go` | `TestSMTPSendsOverSTARTTLS` | server SMTP palsu lokal (sertifikat self-signed): AUTH hanya setelah STARTTLS, header From/To/Message-ID, `multipart/alternative` |
| | `TestSMTPRefusesServerWithoutSTARTTLS` | server tanpa STARTTLS → error, kredensial tidak pernah dikirim |

Boundary interface provider (`ai.Provider`, `mailer.Mailer`, `notification.Pusher`, `storage.Storage`) memungkinkan service diuji tanpa provider asli — lihat §5.

## 3. Integration Test (HTTP level, MySQL + Redis nyata)

- Tools: `net/http/httptest` + `app.New(...)` lengkap + MySQL & Redis nyata (bukan SQLite/miniredis). Variabel `TEST_DATABASE_URL` (format `mysql://user:pass@host:port/db`) dan `TEST_REDIS_URL`; **bila salah satu kosong, test di-skip** (`t.Skip`). Di CI keduanya di-set ke service container ([08 §5](08-deployment-railway.md#5-cicd-github-actions)).
- Setup per test: jalankan migration (`database.Migrate`), seed negara, `FLUSHDB` Redis, lalu server httptest dengan `Dependencies` pengganti: `mailer.Log`, `notification.LogPusher`, `ai.Unconfigured`, dan storage in-memory milik test (agar bukti transfer bisa "diunggah"). Helper test membuat rekening platform, mengunggah bukti, mengirim `payment-proofs`, dan memanggil approve sebagai admin. Data dibuat dengan UUID unik per test (tidak ada truncate antar test).

| File | Test | Skenario |
|---|---|---|
| `internal/app/app_integration_test.go` | `TestConcurrentBookingsNeverOverbook` | booking paralel pada slot terakhir — tidak pernah overbooking |
| | `TestApproveIsIdempotentUnderConcurrency` | 8 approve paralel atas payment yang sama → booking `confirmed`, 1 earning (net komisi), 1 notifikasi `payment_success` |
| | `TestRejectReopensBookingWithExtendedHold` | reject → booking `pending` dengan hold ≥ ~6 jam; payment `rejected` tidak bisa di-approve; unggah ulang lalu approve berhasil |
| | `TestProofUnderReviewKeepsSeatsPastHold` | job `booking-expire-holds`: booking `awaiting_verification` yang hold-nya lewat tetap menahan slot, booking `pending` dibatalkan |
| | `TestLateCancellationRefundsHalfManually` | cancel 3 hari sebelum tour tanpa rekening → `REFUND_ACCOUNT_REQUIRED`; dengan rekening → refund 50% `pending`, rekening terenkripsi di DB & terdekripsi di `GET /admin/refunds`; `complete` → payment `partially_refunded`, earning dihitung ulang, booking `refunded`, slot dilepas |
| | `TestPaymentReviewIsAdminOnlyAndProofOwnerChecked` | file bukti milik user lain → `INVALID_FILE_KEY`; traveller approve → `403` |
| | `TestDocumentsAreOwnerOnly` | dokumen user lain → 404 |
| | `TestRevokedTokensAndRoleChange` | token ditolak setelah revoke/ganti role |
| `internal/chat/hub_test.go` | `TestHubFanOutAcrossInstances` (butuh `TEST_REDIS_URL`) | dua instance hub: event dari satu instance sampai ke koneksi di instance lain lewat Redis pub/sub |

*Default/Rekomendasi* — skenario yang belum punya test otomatis dan layak ditambah: alur auth lengkap (OTP attempts/expiry, refresh rotation & reuse detection, TOTP admin), booking ditolak bila email belum verified, approve terlambat (booking sudah ditutup → refund 100% otomatis), `PUT /bookings/:id/refund-account` setelah tour dibatalkan guide, refund dengan `REFUND_ACCOUNT_MISSING`, CRUD rekening platform, location sharing window. Sebagian sudah tercakup E2E smoke (§4).

## 4. E2E smoke test (`scripts/e2e_smoke.py`)

Script Python 3 (stdlib saja) yang memukul **server dev yang sedang berjalan** dari ujung ke ujung. Prasyarat setup development: mailer log (`SMTP_USERNAME` kosong — kode OTP dibaca dari file log API), storage S3 lokal dari `docker-compose.yml` (bucket dibuat `make bucket`), dan admin yang sudah dibuat:

```bash
make run 2>&1 | tee api.log            # di terminal lain
ADMIN_PASSWORD=... bin/migrate create-admin admin+e2e@trevora.test "E2E Admin"   # atau go run ./cmd/migrate create-admin ...
python3 scripts/e2e_smoke.py --log api.log --admin-email admin+e2e@trevora.test --admin-password ...
# opsi: --base http://localhost:8080
```

Yang diverifikasi (PASS/FAIL per langkah, exit code 1 bila ada yang gagal): login admin wajib TOTP; crowd `unavailable` tanpa nilai palsu dan crowd admin berlabel `estimated`; data visa tanpa sumber resmi ditolak; error login generik; rotasi & reuse refresh token; masking paspor; presigned upload ke storage dan penolakan file key milik orang lain; lokalisasi timezone schedule; guide belum verified tidak bisa publish; rekening guide ter-mask vs didekripsi untuk admin; trip dibuat `planning`; email belum verified tidak bisa booking; total harga, booking ganda & guide booking ditolak; **alur pembayaran manual**: admin membuat rekening platform, `payment-instructions` menampilkan nominal + rekening IDR, presign `payment_proof` + upload bukti, `payment-proofs` idempoten dengan `Idempotency-Key`, booking `awaiting_verification`/`under_review`, traveller tidak bisa approve sendiri, antrean admin `?status=submitted` dengan `proof_url`, reject membuka booking untuk unggah ulang, approve (+ double approve) → booking `confirmed` + trip → `upcoming`; earning guide net komisi 12,5% dan tidak ganda; registered travellers hanya display name; notifikasi tersimpan; checklist dokumen dari data visa resmi; passport validity check; add-to-trip dengan directions link; chat guide & support inbox; ticket WebSocket; cancel ≥7 hari tanpa rekening → `REFUND_ACCOUNT_REQUIRED`, dengan rekening → refund 100% `pending` (traveller melihat rekening ter-mask, admin melihat lengkap), admin `complete` → `refunded`, slot dilepas, earning `reversed`; overbooking ditolak; RBAC/ownership; revenue per mata uang; ekspor data; hapus akun → token `TOKEN_REVOKED` dan tidak bisa login.

## 5. Mock External Provider

| Provider | Strategi di test |
|---|---|
| Pembayaran | Tidak ada provider (keputusan 2026-10-22). Test memakai endpoint asli: unggah bukti ke storage test, `POST /bookings/:id/payment-proofs`, lalu approve/reject sebagai admin. |
| AI (OpenAI-compatible) | `internal/ai/openai_test.go` memakai server `httptest` yang meniru `/chat/completions` (tanpa jaringan/biaya). Integration test memakai `ai.Unconfigured` (endpoint AI → `503`). Untuk test logika AI, implementasikan `ai.Provider` palsu dengan respons tetap — fokus ke sanitasi kandidat, disclaimer, penyimpanan, bukan kualitas model. |
| Google Maps | tanpa `GOOGLE_MAPS_API_KEY` → `503 MAPS_UNAVAILABLE` / `travel: null`; jangan panggil API asli di test (biaya + flaky). |
| SMTP | `mailer_test.go` memakai server SMTP palsu lokal dengan STARTTLS; integration test & E2E memakai `mailer.Log` (E2E membaca OTP dari log `DEV EMAIL`). |
| R2 | storage in-memory milik test di integration test; E2E memakai SeaweedFS S3 lokal. |
| FCM | `notification.LogPusher`. |

## 6. Test khusus state machine

Setiap transisi di [07-business-rules-state-machines.md](07-business-rules-state-machines.md) (booking, payment, trip) idealnya punya test case eksplisit untuk:
- Transisi valid → berhasil.
- Transisi invalid (misal admin approve bukti saat booking sudah `cancelled`, atau approve payment yang sudah `rejected`) → di-reject/no-op atau ditangani (refund otomatis), **tidak** silently overwrite state yang sudah final.

## 7. Coverage target

*Default/Rekomendasi:* tidak perlu coverage % arbitrary untuk semua kode (misal DTO/model trivial), tapi **wajib** coverage test untuk: state machine booking/payment, RBAC middleware, ownership check di document/visa/passport, verifikasi pembayaran oleh admin (approve/reject/refund). Modul yang menyentuh uang atau data sensitif = non-negotiable test coverage; modul read-only (country/destination listing) boleh lebih ringan.

## 8. CI

**Keputusan wawancara 2026-10-19:** GitHub Actions — `.github/workflows/ci.yml` menjalankan `gofmt`, `go vet`, `golangci-lint`, `go test -race -count=1 ./...` (dengan service MySQL & Redis sehingga integration test ikut jalan), build, dan `docker build` di setiap push ke `main` dan pull request **sebelum** deploy (Railway menunggu CI hijau) — gagal test = blokir deploy, jangan sampai migration production jalan duluan sebelum test state-machine lolos. E2E smoke tidak dijalankan di CI (butuh server dev + log mailer).
