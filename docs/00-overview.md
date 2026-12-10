# 00 — Overview

> Sumber: `Trevora's product.md`. Dokumen ini adalah terjemahan teknis dari spec produk tersebut untuk membangun backend **Traveller Assistant System**.

## 1. Apa produk ini

Traveller Assistant System adalah asisten digital bagi traveller yang melakukan perjalanan internasional, dari tahap merencanakan perjalanan sampai perjalanan selesai. Backend ini melayani **mobile app** (traveller & tour guide, Android/iOS) dan **web admin dashboard** untuk 3 role pengguna:

| Role | Inti aktivitas |
|---|---|
| **Traveller** | Cari negara/destinasi, AI travel planner, document/visa/passport checker, cari & booking tour guide, bayar, lihat trip & itinerary, chat, notifikasi |
| **Tour Guide** | Kelola profil & jadwal tour, terima booking, lihat peserta, chat dengan traveller/admin, lihat pendapatan |
| **Admin** | Kelola users, negara, destinasi, tour, booking, transaksi, revenue, data visa, support chat, monitor sistem |

## 2. Siklus utama

```
PLAN → PREPARE → BOOK → TRAVEL → SUPPORT
```

- **PLAN** — traveller membuat **Trip** (negara, kota, tanggal, durasi, budget, jumlah traveller, minat; status `planning`) → AI membuat rekomendasi & itinerary untuk trip tersebut.
- **PREPARE** — traveller menyiapkan paspor, visa, tiket, hotel, asuransi, dokumen lain.
- **BOOK** — cari tour guide, pilih jadwal, booking, bayar.
- **TRAVEL** — mengikuti itinerary, pakai Google Maps, chat dengan tour guide.
- **SUPPORT** — chat dengan admin/tour guide, notifikasi, bantuan selama perjalanan.

Siklus ini menentukan urutan modul backend yang dipakai per endpoint (lihat [09-roadmap-phases.md](09-roadmap-phases.md)).

## 3. Modul backend (ringkas)

Auth · User · Country · Trip · Booking · Payment · Document · Visa · AI · Maps · Chat · Notification · Admin — detail di [01-architecture.md](01-architecture.md).

## 4. Prinsip non-negotiable

Prinsip berikut **wajib** dipatuhi di seluruh implementasi backend, karena berasal langsung dari batasan yang digariskan di product.md. Tidak boleh di-override oleh kemudahan teknis.

1. **AI bukan sumber hukum.** AI Travel Assistant adalah asisten & pemberi rekomendasi, **bukan** sumber kebenaran final untuk validitas visa/dokumen. Response AI untuk topik visa/dokumen harus menyertakan disclaimer dan mengarahkan ke sumber resmi (imigrasi/kedutaan). (product.md §11, §19)
2. **Crowd data harus diberi label jujur.** Sistem harus membedakan 3 state: `actual` (data asli dari provider), `estimated` (prediksi sistem sendiri — **wajib** diberi label "Estimated/Perkiraan"), dan `unavailable` (tidak ada data). Tidak boleh mengklaim punya crowd data untuk semua tempat. (product.md §16, §48)
3. **OCR/AI document checker bersifat administratif, bukan keputusan hukum.** Hasil baca dokumen oleh AI vision model adalah bantuan pengisian checklist, bukan keputusan final keabsahan dokumen. (product.md §18)
4. **Dokumen sensitif hanya bisa diakses pemiliknya.** Paspor, visa, dokumen identitas tidak boleh diakses pengguna lain hanya karena tahu ID traveller — wajib dicek ownership di setiap request, bukan hanya mengandalkan ID tidak tertebak. (product.md §50)
5. **Location sharing bersifat opt-in, reversible, dan bisa dibatasi waktu.** Tidak boleh berjalan permanen tanpa persetujuan eksplisit. (product.md §31)
6. **Konfirmasi pembayaran hanya lewat verifikasi admin di server, bukan klaim client.** Booking tidak boleh dikonfirmasi hanya karena mobile app bilang "sudah transfer". Traveller mengunggah bukti transfer bank, lalu **admin** (role admin, lolos TOTP) mencocokkannya dengan mutasi rekening platform dan menyetujuinya lewat `POST /v1/admin/payments/{id}/approve`. Keputusan 2026-10-22 mengganti konfirmasi webhook gateway dengan verifikasi admin ini. (product.md §26, lihat [03-api/05-payment.md](03-api/05-payment.md) dan [04-auth-security.md](04-auth-security.md))
7. **RBAC ketat per role.** Setiap endpoint wajib dicek terhadap matrix akses di [04-auth-security.md](04-auth-security.md#3-rbac-matrix), diturunkan dari product.md §49.
8. **Data privat vs visible ke peserta tour dibedakan jelas.** Nomor paspor, dokumen, nomor telepon, lokasi realtime, info pembayaran = privat. Nama/display name, jumlah peserta, status booking = bisa visible ke peserta tour lain jika relevan. (product.md §51)

## 5. Keputusan wawancara 2026-10-19 (ringkas)

Xendit menggantikan Midtrans · Claude menggantikan AI OpenAI-compatible · Trip dibuat traveller sendiri · Redis sejak awal · TOTP wajib admin · email OTP & wajib verified sebelum booking · komisi per guide · payout manual · refund bertingkat · hold slot 24 jam · KYC guide · location sharing opt-in maks 12 jam · hapus akun & ekspor data (UU PDP) · staging + production · GitHub Actions. Detail di [README.md](README.md).

**Keputusan 2026-10-22** (menggantikan sebagian keputusan di atas): payment gateway Xendit **dihapus**, diganti transfer bank manual + verifikasi admin + refund manual · AI kembali ke endpoint **OpenAI-compatible** (`/chat/completions`, provider bebas via `AI_BASE_URL`), menggantikan Claude · email lewat **SMTP** (Gmail App Password), menggantikan Resend.

## 6. Cara membaca dokumen ini

Lihat [README.md](README.md) untuk index lengkap dan urutan baca yang disarankan.
