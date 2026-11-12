# 07 — Business Rules & State Machines

> Diperbarui sesuai **keputusan wawancara 2026-10-19** (Trip dibuat traveller, hold slot 24 jam, refund bertingkat, komisi per guide, payout manual) dan **keputusan 2026-10-22**: payment gateway dihapus, pembayaran & refund lewat **transfer bank manual** yang diverifikasi admin.

## 1. Booking Status

Kolom `bookings.status` (product.md §25):

```
pending ──(bukti)──► awaiting_verification ──(approve)──► confirmed ──► completed
  │  ▲                      │       │                         │
  │  └──────(reject)────────┘       │                         └──► cancelled ──► refunded
  ▼                                 ▼
cancelled ◄─────────────────────────┘
```
Enum juga memuat `paid` dan `failed`, tetapi kode saat ini **tidak pernah** menulis keduanya: approve admin langsung memindahkan booking ke `confirmed`, dan booking yang tidak dibayar berujung `cancelled`. Status `paid` tetap diperlakukan sebagai "sudah bayar" di semua pengecekan. Field turunan `payment_status` di BookingView: `pending`, `under_review` (`awaiting_verification`), `paid` (`paid/confirmed/completed`), `refunded`, `failed`, selain itu `n/a`.

| Transisi | Trigger |
|---|---|
| (create) `pending` | `POST /v1/bookings`. Syarat: email terverifikasi (`403 EMAIL_NOT_VERIFIED`), slot tersedia, schedule `published`, tour mulai ≥ 2 jam lagi, belum ada booking aktif traveller di schedule yang sama |
| `pending → awaiting_verification` | `POST /v1/bookings/{id}/payment-proofs` (bukti transfer dikirim, hold belum lewat). Slot **tetap ditahan** walau `hold_expires_at` terlewati selama menunggu verifikasi |
| `awaiting_verification → confirmed` | Admin `POST /v1/admin/payments/{id}/approve` (idempotent). Di transaksi yang sama: payment `paid`, snapshot komisi dihitung, `guide_earnings` (`pending`) dibuat, trip tertaut `planning → upcoming`; notifikasi setelah commit. **Tidak** menambah item itinerary |
| `awaiting_verification → pending` | Admin `POST /v1/admin/payments/{id}/reject` `{reason}`. Hold diperpanjang menjadi minimal `now + 6 jam`, dipotong maks `starts_at − 1 jam`; traveller boleh unggah ulang |
| `confirmed → completed` | Job `booking-complete-tours` (tiap 15 menit): schedule `ends_at` sudah lewat → schedule `completed`, booking `completed`, `guide_earnings.status → available` |
| `pending/awaiting_verification → cancelled` | Traveller/admin cancel, schedule dibatalkan, atau job `booking-expire-holds` (hanya booking **`pending`** yang `hold_expires_at`-nya lewat). Bukti `submitted` ikut menjadi `rejected` |
| `confirmed → cancelled → refunded` | Cancel setelah bayar (traveller sebelum tour mulai, admin, atau schedule dibatalkan guide/admin) → refund manual (§4). Tetap `cancelled` selama refund `pending` atau bila tier 0%; `refunded` setelah admin menandai refund `completed` (penuh maupun sebagian) |
| `confirmed → refunded` | Admin refund langsung (`POST /v1/admin/payments/{id}/refund`) lalu refund diselesaikan: booking aktif langsung `refunded` dan slot dilepas |

**Invariant transaksional:** `tour_schedules.booked_count` di-increment saat booking dibuat dan di-decrement saat booking berakhir di `cancelled` (atau langsung `refunded` lewat refund admin pada booking aktif). Keduanya terjadi dalam transaksi yang sama, dengan `SELECT ... FOR UPDATE` di `tour_schedules`. Status schedule `published ↔ full` diupdate otomatis mengikuti `booked_count == capacity` (kembali `published` hanya bila tour belum mulai).

**Hold slot 24 jam** (keputusan wawancara): `bookings.hold_expires_at = now + system_settings.booking_hold_hours`, dipotong maks `starts_at − 1 jam`. Bukti transfer harus dikirim sebelum hold habis (`422 BOOKING_HOLD_EXPIRED`). *Catatan risiko:* slot bisa terkunci hingga 24 jam oleh traveller yang tidak jadi bayar, dan lebih lama lagi selama bukti menunggu verifikasi admin. Mitigasi yang ada: 1 booking aktif per traveller per schedule (`409 DUPLICATE_BOOKING`), rate limit 20 booking/jam per user, dan antrean admin `GET /v1/admin/payments?status=submitted` (terlama dulu) serta counter `payments_awaiting_verification` di overview. *Default/Rekomendasi:* tetapkan SLA verifikasi admin (misal < 2 jam di jam kerja) dan batasi jumlah booking `pending/awaiting_verification` aktif per traveller (belum diimplementasi).

## 2. Payment Status

```
submitted ──► paid ──► partially_refunded ──► refunded
    │           └──────────────────────────► refunded
    └──► rejected
```
Satu baris `payments` per bukti transfer yang dikirim. **Satu-satunya** jalan ke `paid` adalah approve admin (prinsip #6): admin mencocokkan bukti dengan mutasi rekening platform. `rejected` = ditolak admin (wajib alasan) atau booking dibatalkan sebelum diverifikasi. `partially_refunded`/`refunded` diset saat admin menandai refund `completed`, sesuai total `refunded_amount`. Detail di [03-api/05-payment.md](03-api/05-payment.md).

## 3. Trip Status (model baru)

```
planning ──► upcoming ──► ongoing ──► completed
   │            │
   └────────────┴──► cancelled
```

- **Dibuat oleh traveller** lewat `POST /v1/trips` (status `planning`) — product.md §10 "Plan Trip".
- `planning → upcoming`: traveller menandai trip "siap" (`POST /v1/trips/{id}/confirm`) **atau** otomatis saat booking tertaut menjadi `confirmed`.
- `upcoming → ongoing`: job `trip-status-sync` (tiap jam) saat `start_date` tercapai (tanggal kalender **UTC**). Trip `planning` yang `start_date`-nya tercapai juga langsung `ongoing`.
- `ongoing → completed`: job yang sama saat `end_date` lewat (juga dari `planning/upcoming` bila terlewat).
- `cancelled`: dibatalkan traveller dari `planning/upcoming`. Ditolak selama masih ada booking aktif tertaut (`422 TRIP_HAS_ACTIVE_BOOKINGS`) — traveller membatalkan booking secara eksplisit dulu (agar refund tier terlihat jelas).
- Booking boleh dibuat **tanpa** trip (`trip_id` NULL); bila `trip_id` diisi, trip harus milik traveller dan masih `planning/upcoming/ongoing`. Tanggal tour **tidak** divalidasi terhadap rentang trip.

## 4. Refund Policy (bertingkat)

Disimpan di `system_settings.refund_policy` (bisa diubah admin). Default:

| Waktu pembatalan sebelum `tour_schedules.starts_at` | Refund |
|---|---|
| ≥ 7 hari (168 jam) | 100% |
| 48 jam – < 7 hari | 50% |
| < 48 jam | 0% |

- Tier dihitung dari jam tersisa sampai `starts_at` saat pembatalan; label disimpan di `refunds.policy_tier` (misal `>=168h:100%`, `>=48h:50%`, `>=0h:0%`). Traveller tidak bisa membatalkan booking berbayar setelah tour dimulai.
- Dibatalkan oleh **admin** (`admin_cancelled:100%`) atau schedule dibatalkan guide/admin (`guide_cancelled:100%` / `admin_cancelled:100%`) → **100%**, terlepas dari waktu.
- Admin boleh override persen saat cancel (`refund_percent` → `policy_tier = admin_override:{n}%`) atau refund langsung payment (`admin_refund:{n}%`), wajib alasan + audit log. Pembayaran yang masuk setelah booking ditutup → refund otomatis `late_payment:100%`.
- Komisi platform ikut dikembalikan proporsional: setelah refund `completed`, `commission_amount` dan `guide_earnings.net_amount` dihitung ulang dari nominal yang tersisa; earning menjadi `reversed` bila sisa 0. Bila earning sudah `paid_out`, ledger tidak diubah dan dicatat audit `payment.earning_clawback_required`.
- Metode refund (keputusan 2026-10-22): **transfer manual** oleh admin ke rekening traveller. Traveller yang membatalkan booking berbayar dengan refund > 0 wajib mengirim `refund_account` (`422 REFUND_ACCOUNT_REQUIRED`). Pembatalan oleh guide/admin dan approve terlambat membuat refund tanpa rekening, lalu traveller mengisinya via `PUT /v1/bookings/{id}/refund-account`. Rekening disimpan terenkripsi AES-GCM. Status refund `pending → completed` (`cancelled` disiapkan di enum). Admin menyelesaikan via `POST /v1/admin/refunds/{id}/complete` dengan `reference` transfer.

## 5. Komisi & Payout

- `commission_rate` = `tourguide_profiles.commission_rate` bila tidak NULL, selain itu `system_settings.commission_rate_default`. Rate di-**snapshot** ke `payments` saat bukti transfer dikirim, dan `commission_amount`/`payout_amount` dihitung saat admin approve — perubahan rate tidak memengaruhi transaksi lama.
- Earnings guide: `guide_earnings` `pending` (setelah admin approve) → `available` (tour completed) → `paid_out` (saat dibundel ke payout) — atau `reversed` bila direfund penuh sebelum payout.
- **Payout manual** (keputusan wawancara): admin membuat `payouts` per guide per mata uang dari **semua** earnings `available` (earnings langsung `paid_out`), transfer di luar sistem ke rekening (`bank_account_encrypted`), lalu menandai `paid` dengan `reference` (no. transfer). Membatalkan payout `pending` mengembalikan earnings ke `available`. Tidak ada disbursement otomatis.

## 6. Tour Guide Verification (KYC)

`unsubmitted → pending` (guide mengirim dokumen — minimal 1 `id_card` — beserta rekening bank dalam satu request `POST /v1/me/tourguide-profile/verification`) → `verified` / `rejected` (admin, `rejected` wajib `note` → `verification_note`). `rejected → pending` saat guide submit ulang. Hanya guide `verified` yang bisa publish schedule, punya profil publik, dan muncul di search.

## 7. Document Checklist Completeness

- `GET /v1/trips/{trip_id}/documents/checklist` menghitung `completed_count` dari tipe di daftar required yang punya dokumen (trip tsb atau tanpa trip) berstatus `uploaded`/`verified`.
- `rejected` tidak dihitung complete; penolakan admin memicu `document_reminder`, dan job harian mengingatkan trip ≤ 14 hari yang checklist-nya belum lengkap.
- Daftar required = `visa_requirements.required_documents` (negara trip × nationality traveller × `trips.travel_purpose`) ∪ `passport` (∪ `visa` bila `visa_required`), `source=official_visa_data`. Bila data visa tidak ada → checklist dasar `passport, flight_ticket, hotel_booking, travel_insurance` dengan `source=default_checklist`.

## 8. Disclaimer Rule (AI & visa)

- Setiap response yang berasal dari AI (recommendation, chat, OCR) **wajib** menyertakan field `disclaimer` statis dari service layer.
- `visa_requirements.official_source_url` **wajib** non-null; admin CMS menolak save bila kosong.

## 9. Crowd Data Labeling Rule

- Field `crowd` di response selalu object dengan `source` wajib (`actual|estimated|unavailable`).
- `estimated` hanya bila tempat punya `crowd_patterns` (input admin), dengan `label` "Perkiraan: …". Selain itu `unavailable` + nilai `null`.
- AI itinerary hanya mempertimbangkan crowd bila `source != unavailable`, dan prompt menyebut data tersebut sebagai perkiraan.

## 10. Location Sharing Rule

- Hanya untuk booking `confirmed`, antara traveller pemilik booking dan guide pemilik schedule, dan hanya bisa dimulai dari 3 jam sebelum `starts_at` sampai 1 jam setelah `ends_at` tour.
- Dimulai eksplisit oleh pihak yang membagikan, durasi 5–720 menit (maks 12 jam, konstanta kode), dan tidak melewati `ends_at` tour + 1 jam.
- Bisa dihentikan kapan saja (`revoked_at`); posisi di Redis langsung dihapus.
- Hanya posisi terakhir yang disimpan (Redis, TTL); tidak ada riwayat jejak.

## 11. Privacy Rule — Data Visible per Context

| Data | Private (pemilik + admin) | Visible ke peserta/guide |
|---|---|---|
| Nomor paspor, dokumen, KYC, rekening bank | ✓ | – |
| Nomor telepon, email | ✓ | – |
| Lokasi realtime | ✓ | hanya ke lawan di `location_sessions` aktif |
| Info pembayaran | ✓ | – |
| Nama/display name | – | ✓ |
| Jumlah peserta & status booking | – | ✓ (ke guide via `registered-travellers`) |

Endpoint yang melanggar tabel ini dianggap **bug security**.

## 12. Email Verification Gate

Traveller dengan `email_verified_at IS NULL` boleh login, explore, membuat trip, dan memakai AI, tetapi **tidak boleh** membuat booking (`403 EMAIL_NOT_VERIFIED`; bukti pembayaran hanya bisa dikirim untuk booking yang sudah ada) — keputusan wawancara 2026-10-19.


## Pelepasan earning guide (perbaikan 2026-10-22)

- Earning guide berstatus `pending` sejak pembayaran di-approve, lalu menjadi `available` setelah tour selesai (job `booking-complete-tours`).
- Ini juga berlaku untuk booking yang **dibatalkan terlambat**: dengan tier 0% atau refund parsial, platform menahan sebagian/seluruh pembayaran, dan bagian guide atas nominal yang ditahan dilepas setelah tanggal tour lewat.
- Earning tidak dilepas selama masih ada refund `pending` untuk booking tersebut, karena nominalnya belum final. Earning dilepas saat admin menyelesaikan refund, jika tour sudah selesai. Earning dengan `net_amount` 0 (refund penuh) menjadi `reversed`.
- Refund parsial (goodwill/sengketa) pada booking yang masih aktif tidak mengubah status booking.
