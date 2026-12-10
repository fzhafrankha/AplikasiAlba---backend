# API — Payment (Transfer Bank Manual), Refund, Earnings

Melayani product.md §26 dan §41. **Keputusan 2026-10-22:** payment gateway (Xendit, sebelumnya menggantikan Midtrans) **dihapus**. Pembayaran memakai **transfer bank manual**: traveller mentransfer ke rekening platform, mengunggah bukti transfer, lalu **admin memverifikasi** bukti terhadap mutasi rekening. Refund juga ditransfer manual oleh admin. Tidak ada webhook, tidak ada job rekonsiliasi, dan tidak ada fake gateway development. Prinsip #6 di [00-overview.md](../00-overview.md) berlaku: booking hanya menjadi `confirmed` lewat persetujuan admin di server, **bukan** klaim client.

Kode: `internal/payment/handler.go`, `internal/payment/service.go`, `internal/payment/bankaccount.go`, `internal/payment/earnings.go`, `internal/payment/model.go`; transisi booking di `internal/booking/service.go`; skema di `migrations/000004_payments.up.sql`.

## Daftar endpoint

Path relatif terhadap `/api/v1`.

| Method | Path | Role | Keterangan |
|---|---|---|---|
| GET | `/bookings/:id/payment-instructions` | traveller (owner) | nominal, rekening tujuan, batas waktu, bukti terakhir |
| POST | `/uploads/presign` | traveller | `purpose=payment_proof` untuk file bukti transfer (lihat [01-auth-user.md](01-auth-user.md#post-v1uploadspresign)) |
| POST | `/bookings/:id/payment-proofs` | traveller (owner) | kirim bukti transfer; header opsional `Idempotency-Key`; rate limit 20/jam per user |
| GET | `/bookings/:id/payments` | traveller (owner) | riwayat bukti yang pernah dikirim, terbaru dulu |
| GET | `/bookings/:id/refunds` | traveller (owner) | refund booking (nomor rekening di-mask) |
| PUT | `/bookings/:id/refund-account` | traveller (owner) | isi/ganti rekening tujuan refund yang masih `pending` |
| GET | `/me/earnings` | tour_guide | ringkasan + ledger + payout, paginated |

Endpoint admin (`/admin/bank-accounts*`, `/admin/payments*`, `/admin/refunds*`, `/admin/payouts*`, `/admin/revenue`) ada di [08-admin.md](08-admin.md#booking--payment-monitoring).

## Mata uang & rekening platform

Guide memilih `currency` per schedule dari `system_settings.supported_currencies`. Admin mengelola rekening tujuan di tabel `platform_bank_accounts` (satu atau lebih per mata uang, `is_active`, `display_order`). Traveller hanya melihat rekening **aktif** dengan mata uang yang sama dengan booking. Nominal dibulatkan sesuai mata uang (bilangan bulat untuk IDR, VND, JPY, KRW; 2 desimal lainnya). *Catatan operasional:* sebelum menambah mata uang ke allowlist, admin wajib menambahkan minimal satu rekening aktif untuk mata uang itu. Bila belum ada, `bank_accounts` kosong dan traveller tidak bisa membayar. Revenue & earnings selalu dilaporkan per mata uang, tidak dijumlahkan lintas mata uang.

## `GET /v1/bookings/{id}/payment-instructions`
**Auth:** Bearer · **Role:** traveller (ownership; booking orang lain → `404 BOOKING_NOT_FOUND`)

```json
{ "booking_id": "uuid", "booking_status": "pending", "amount": "1500000", "currency": "IDR",
  "pay_before": "2026-12-10T10:00:00Z",
  "bank_accounts": [ { "id": "uuid", "bank_name": "BCA", "account_number": "1234567890", "account_holder": "PT Trevora",
                       "currency": "IDR", "swift_code": null, "notes": null, "is_active": true, "display_order": 0, ... } ],
  "latest_payment": null,
  "steps": ["Transfer nominal persis ke salah satu rekening di atas.", "Unggah foto/screenshot bukti transfer sebelum batas waktu.",
            "Admin memverifikasi pembayaran; booking terkonfirmasi setelah disetujui."] }
```
`pay_before` (= `bookings.hold_expires_at`) hanya diisi saat booking `pending`. `latest_payment` = PaymentView bukti terbaru (bila ada, misal untuk menampilkan alasan penolakan).

## Upload bukti transfer

1. `POST /v1/uploads/presign` `{ "purpose": "payment_proof", "content_type": "image/png", "size_bytes": 123456 }` → `201 { file_key, upload_url, method: "PUT", headers, expires_at }` (URL berlaku 10 menit). Tipe: `image/jpeg`, `image/png`, `image/webp`, `application/pdf`; maks 10 MB; hanya role traveller. Object disimpan private di `private/payment-proofs/{user_id}/...`.
2. Client `PUT` file ke `upload_url` dengan header yang diberikan.
3. `POST /v1/bookings/{id}/payment-proofs`.

## `POST /v1/bookings/{id}/payment-proofs`
**Auth:** Bearer · **Role:** traveller (ownership) · **Header opsional:** `Idempotency-Key` (maks 128 karakter; lebih → `400 VALIDATION_ERROR`)

Request:
```json
{ "bank_account_id": "uuid", "file_key": "private/payment-proofs/{user_id}/....png",
  "sender_name": "Budi Santoso", "sender_bank": "BRI", "transferred_amount": 1500000, "transfer_date": "2026-12-09" }
```

Flow (`SubmitProof`):
1. Lock Redis `payment-proof:{booking_id}` 30 detik; request paralel → `409 PAYMENT_IN_PROGRESS`.
2. `Idempotency-Key` sudah dipakai user ini (`idempotency_keys`, `scope=payment.proof`) → kembalikan payment yang sama (`201`), tanpa membuat baris baru.
3. `bookings.status` harus `pending` → selain itu `422 BOOKING_NOT_AWAITING_PAYMENT` (termasuk saat bukti sebelumnya masih menunggu verifikasi).
4. Rekening harus ada (`404 BANK_ACCOUNT_NOT_FOUND`), aktif, dan mata uangnya sama dengan booking (`422 INVALID_BANK_ACCOUNT`).
5. `file_key` diverifikasi: prefix milik user & purpose `payment_proof` (`422 INVALID_FILE_KEY`), object sudah ada (`422 FILE_NOT_UPLOADED`), ukuran/tipe valid (`422 FILE_TOO_LARGE` / `UNSUPPORTED_FILE_TYPE`).
6. `transfer_date` (format `YYYY-MM-DD`) tidak boleh lebih dari 24 jam di masa depan (`400 VALIDATION_ERROR`).
7. Snapshot `commission_rate` (per guide → fallback `commission_rate_default`) ke baris payment.
8. Dalam satu transaksi: booking `pending → awaiting_verification` (ditolak `422 BOOKING_HOLD_EXPIRED` bila `hold_expires_at` sudah lewat walau job belum sempat membatalkan), insert `payments` (`status=submitted`, `provider=manual_transfer`, `amount` = total booking, `transferred_amount` = isian traveller), simpan `Idempotency-Key` (bila ada).
9. Setelah commit: notifikasi in-app ke semua admin aktif ("Bukti transfer baru").

Response `201` (PaymentView traveller):
```json
{ "id": "uuid", "booking_id": "uuid", "status": "submitted", "amount": "1500000", "currency": "IDR",
  "transferred_amount": "1500000", "refunded_amount": "0", "bank_account": { ... },
  "sender_name": "Budi Santoso", "sender_bank": "BRI", "transfer_date": "2026-12-09",
  "proof_url": "https://...signed (10 menit)", "submitted_at": "...", "reviewed_at": null, "review_note": null, "paid_at": null }
```
`reviewed_by`, `commission_rate`, `commission_amount`, `payout_amount` hanya muncul di view admin. `proof_file_key` tidak pernah dikirim; client memakai `proof_url`.

Setelah bukti dikirim, booking **tetap menahan slot** walaupun `hold_expires_at` terlewati: job `booking-expire-holds` hanya membatalkan booking `pending`. `transferred_amount` tidak dibandingkan otomatis dengan `amount`; admin yang mencocokkannya saat verifikasi. Client **tidak** memanggil endpoint "konfirmasi sukses". Client poll `GET /v1/bookings/{id}` (`status` / `payment_status`: `pending` → `under_review` → `paid`) atau menunggu push/WebSocket `notification:new`.

## `GET /v1/bookings/{id}/payments`
**Auth:** Bearer · **Role:** traveller (ownership). Semua PaymentView booking, `submitted_at` terbaru dulu.

## Verifikasi admin (ringkas, detail di [08-admin.md](08-admin.md#booking--payment-monitoring))

| Aksi | Efek |
|---|---|
| `POST /admin/payments/:id/approve` `{ "note"? }` | **Idempotent**: approve ulang/paralel atas payment `paid` → `200` tanpa efek ganda. Payment `submitted → paid` (+`paid_at`, `reviewed_by/at`, `commission_amount` = `amount × commission_rate` snapshot, `payout_amount`). Booking `awaiting_verification → confirmed` (+`confirmed_at`), trip tertaut `planning → upcoming`, `guide_earnings` `pending` dibuat (unik per booking). Notifikasi `payment_success` + `booking_confirmation` (traveller & guide) setelah commit. Status lain (`rejected`, dst) → `422 PAYMENT_NOT_UNDER_REVIEW` |
| Approve saat booking sudah ditutup | Payment tetap `paid`, booking **tidak** dihidupkan kembali; otomatis dibuat refund 100% `pending` (`policy_tier=late_payment:100%`) **tanpa** rekening → traveller mengisi via `PUT /bookings/:id/refund-account`. Audit `admin.approve_payment_late` |
| `POST /admin/payments/:id/reject` `{ "reason" }` (3–500 karakter) | Payment `submitted → rejected` (+`review_note`). Booking `awaiting_verification → pending` dengan hold diperpanjang: `hold_expires_at = max(hold lama, now + 6 jam)`, dipotong maks `starts_at − 1 jam`. Notifikasi `payment_failure` berisi alasan dan batas unggah ulang |

## Refund (manual)

Refund dibuat (status `pending`) oleh:
- **Traveller** membatalkan booking berbayar (`POST /v1/bookings/{id}/cancel`, tier di [07 §4](../07-business-rules-state-machines.md)). Bila refund > 0, body **wajib** memuat `refund_account` `{ "bank_name", "account_number", "account_holder", "swift_code"? }`. Tanpa itu → `422 REFUND_ACCOUNT_REQUIRED` dan booking tidak dibatalkan.
- **Guide/admin** membatalkan schedule atau admin membatalkan booking (100%). Refund dibuat **tanpa** rekening, dan notifikasi meminta traveller melengkapi rekening.
- **Admin** refund langsung (`POST /v1/admin/payments/{id}/refund`, sengketa/goodwill). `refund_account` wajib di body.
- **Approve terlambat** (100%, di atas).

Aturan:
- Nominal = `amount × percent`, dibatasi sisa yang belum di-refund atau sedang `pending` (sudah penuh → `409 ALREADY_REFUNDED`). Persen 0 tidak membuat baris refund.
- Rekening tujuan disimpan terenkripsi AES-256-GCM (`ENCRYPTION_KEY`) di `refunds.destination_account_encrypted` (JSON `RefundAccount`).
- Status refund: `pending | completed | cancelled`. Kode saat ini tidak menulis `cancelled`; nilai itu disiapkan di enum.

### `GET /v1/bookings/{id}/refunds`
**Auth:** Bearer · **Role:** traveller (ownership). Daftar RefundView: `id, payment_id, booking_id, amount, currency, percent, policy_tier, reason, status, reference, completed_at, ..., account_provided, destination_account` (nomor rekening di-mask, hanya 4 digit terakhir terlihat), `proof_url` (bila admin melampirkan bukti).

### `PUT /v1/bookings/{id}/refund-account`
**Auth:** Bearer · **Role:** traveller (ownership). Body = `RefundAccount`. Mengisi/mengganti rekening **semua** refund `pending` booking itu → `200 { "saved": true }`. Tidak ada refund `pending` → `404 NO_PENDING_REFUND`. Audit `refund.account_set`.

### Penyelesaian oleh admin
`GET /v1/admin/refunds` menampilkan rekening **terdekripsi** (setiap listing diaudit `admin.view_refund_accounts`). Admin mentransfer di luar sistem, opsional mengunggah bukti (`POST /uploads/presign` `purpose=refund_proof`, role admin), lalu `POST /v1/admin/refunds/{id}/complete` `{ "reference", "proof_file_key"? }`:
- Refund bukan `pending` → `422 REFUND_NOT_PENDING`; rekening belum diisi traveller → `422 REFUND_ACCOUNT_MISSING`.
- Refund `completed` (+`reference`, `completed_by`, `completed_at`, `proof_file_key`).
- `payments.refunded_amount` bertambah. `payments.status` menjadi `refunded` bila total ≥ `amount`, selain itu `partially_refunded`.
- Earning guide dihitung ulang dari nominal tersisa (`commission_amount`, `payout_amount`, `net_amount`). Earning menjadi `reversed` bila sisa 0. Bila earning sudah `paid_out`, ledger tidak diubah dan dicatat audit `payment.earning_clawback_required`.
- Booking menjadi `refunded`. Bila booking masih aktif (refund admin langsung), slot juga dilepas.
- Notifikasi `refund_update` ke traveller.

Preview refund untuk traveller ada di field `refund_preview` BookingView ([04-tourguide-booking.md](04-tourguide-booking.md#booking)); tidak ada endpoint refund-quote terpisah.

## Status

- **Payment:** `submitted | paid | rejected | refunded | partially_refunded`. Bukti `submitted` otomatis menjadi `rejected` (`review_note` "Booking dibatalkan sebelum diverifikasi") bila booking dibatalkan sebelum diverifikasi.
- **Refund:** `pending | completed | cancelled`.
- **Booking** (lihat [07 §1](../07-business-rules-state-machines.md#1-booking-status)): `pending → awaiting_verification → confirmed`, reject → `pending`.

## Earnings tour guide

### `GET /v1/me/earnings`
**Auth:** Bearer · **Role:** tour_guide. Response: `{ "summary": [ { "currency", "pending", "available", "paid_out" } ], "earnings": [ledger guide_earnings, paginated], "payouts": [...] }` + `meta`. Earning `reversed` tidak dihitung di summary.

## Payout (manual, admin)

Lihat [08-admin.md](08-admin.md#payout): admin membundel earnings `available` per guide per mata uang menjadi payout, transfer manual di luar sistem, lalu menandai `paid`.
