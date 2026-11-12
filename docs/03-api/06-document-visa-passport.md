# API — Document Checker, Visa Checker, Passport Checker

Melayani product.md §18–§20. Prinsip #3 (OCR administratif) dan #4 (ownership dokumen sensitif) di [00-overview.md](../00-overview.md) **wajib** dipatuhi di semua endpoint ini. Kode: `internal/document/document.go`, `internal/visa/visa.go`.

## Daftar endpoint

Path relatif terhadap `/api/v1`. Semua butuh Bearer.

| Method | Path | Role | Keterangan |
|---|---|---|---|
| POST | `/documents/check-requirements` | traveller | daftar dokumen wajib |
| POST | `/documents` | traveller | daftarkan dokumen yang sudah diupload |
| GET | `/documents` | traveller | `?trip_id=&type=` |
| GET | `/documents/:id` | traveller (owner) | + `file_url` presigned |
| PATCH | `/documents/:id` | traveller (owner) | konfirmasi data / tautkan trip / koreksi OCR |
| DELETE | `/documents/:id` | traveller (owner) | |
| POST | `/documents/:id/analyze` | traveller (owner) | OCR via AI vision (gambar saja); rate limit 20/jam per user |
| GET | `/trips/:id/documents/checklist` | traveller (owner trip) | |
| GET | `/visa-requirements` | traveller, admin | lookup visa |
| GET | `/me/passport-status` | traveller | passport checker |

Endpoint admin (`/admin/documents*`, `/admin/visa-requirements*`) ada di [08-admin.md](08-admin.md).

## Document Checker

### `POST /v1/documents/check-requirements`
**Auth:** Bearer · **Role:** traveller

Request: `{ "destination_country_id": "uuid", "nationality_country_id": "uuid (opsional, default nationality profil)", "travel_purpose": "tourism" }` → lookup `visa_requirements.required_documents` (product.md §18 flow: Destination → Nationality → Travel Purpose → Required Documents).

Response: `{ "required": ["passport", "visa", "photo"], "source": "official_visa_data", "visa_required": true }`. `passport` selalu disertakan, `visa` ditambahkan bila `visa_required`. Bila data visa tidak ada → checklist dasar `["passport","flight_ticket","hotel_booking","travel_insurance"]`, `source: "default_checklist"`, `visa_required: null`, plus `message` yang meminta cek ke sumber resmi.

### `POST /v1/documents`
**Auth:** Bearer · **Role:** traveller — 2-step upload (lihat [05-integrations.md](../05-integrations.md#cloudflare-r2-storage)):

(1) `POST /v1/uploads/presign` purpose `document` → `file_key` + `upload_url`; client PUT file ke R2. (2) Request: `{ "type": "passport", "file_key": "private/documents/<user_id>/<uuid>.jpg", "trip_id": "uuid (opsional)" }` → server cek prefix key milik user (`422 INVALID_FILE_KEY`), object ada (`422 FILE_NOT_UPLOADED`), ukuran & MIME sesuai, lalu insert `documents` status `uploaded`. `type` ∈ passport/visa/flight_ticket/hotel_booking/travel_insurance/identity_card/photo/bank_statement/other. Response `201`.

### `GET /v1/documents` · `GET /v1/documents/{id}` · `DELETE /v1/documents/{id}`
**Auth:** Bearer · ownership — list filter `?trip_id=` (dokumen trip itu + dokumen tanpa trip) `&type=`, maks 200, array tanpa `meta`. Detail mengembalikan `file_url` presigned GET (10 menit). Ownership adalah bagian dari query: dokumen milik orang lain → `404 DOCUMENT_NOT_FOUND` (bukan 403) untuk mencegah enumerasi ID. DELETE soft-delete baris dan hapus object R2.

DocumentView: `id`, `trip_id`, `type`, `content_type`, `status` (`uploaded|verified|rejected`), `verified_by` (`traveller|admin`), `verified_at`, `rejection_reason`, `ocr_extracted_data`, `ocr_confidence`, `file_url` (detail saja), `created_at`, `disclaimer` (bila sudah pernah dianalisis).

### `PATCH /v1/documents/{id}`
**Auth:** Bearer · ownership — `{ "confirmed": true, "trip_id": "uuid", "ocr_extracted_data": { ... } }` (semua opsional). `confirmed=true` = traveller sendiri menyatakan "saya konfirmasi data ini benar" → `status=verified`, `verified_by=traveller` (tidak menimpa hasil review admin; dokumen `rejected` → `422 DOCUMENT_REJECTED`, harus upload ulang). `ocr_extracted_data` untuk koreksi manual hasil OCR.

### `POST /v1/documents/{id}/analyze`
**Auth:** Bearer · **Role:** traveller (ownership: `documents.traveller_id == current_user.id`, **dicek di service layer lewat query, bukan hanya mengandalkan UUID tidak tertebak** — prinsip #4) · rate limit 20/jam per user

**Hanya gambar** (keputusan 2026-10-22): dokumen dengan `content_type` bukan `image/*` (misal PDF) → `422 OCR_UNSUPPORTED_FILE`, karena provider OpenAI-compatible umumnya hanya menerima gambar. PDF tetap sah untuk upload & checklist, tetapi datanya diisi/dikonfirmasi manual. Untuk gambar, backend mengunduh file dari R2 (presigned GET internal, maks 10 MB), lalu mengirimnya **inline** sebagai data URI base64 (`image_url` `data:image/...;base64,...`) ke `AI_VISION_MODEL` (default `AI_MODEL`). URL storage privat tidak pernah keluar dari backend; lihat [05-integrations.md](../05-integrations.md#ai-openai-compatible). Hasilnya mengisi `ocr_extracted_data`, `ocr_confidence`, `ocr_analyzed_at`. Response:
```json
{
  "document": { "...": "DocumentView" },
  "ocr_extracted_data": { "full_name": "...", "document_number": "A1234567", "passport_number": "A1234567", "nationality": "IDN", "date_of_birth": "1995-04-12", "issue_date": "...", "expiration_date": "2028-08-12", "issuing_country": "...", "travel_date": "", "notes": "" },
  "ocr_confidence": 0.94,
  "type_matches": true,
  "suggested_profile_update": { "passport_number": "A1234567", "expiration_date": "2028-08-12", "nationality": "IDN" },
  "disclaimer": "Hasil pembacaan otomatis bersifat bantuan administratif, bukan keputusan final keabsahan dokumen."
}
```
`suggested_profile_update` hanya untuk dokumen `passport` (client yang memutuskan memanggil `PATCH /v1/me/traveller-profile`). `type_matches=false` bila isi dokumen tidak sesuai `type` yang dideklarasikan. `status` **tidak** pernah berubah karena OCR — `verified` hanya lewat konfirmasi traveller (`PATCH`) atau review admin. Error AI mengikuti [03-trip-itinerary-ai.md](03-trip-itinerary-ai.md#ai-travel-assistant) (`503 AI_NOT_CONFIGURED`, `422 AI_REFUSED`, …).

### `GET /v1/trips/{id}/documents/checklist`
**Auth:** Bearer · **Role:** traveller (ownership trip)

Required = hasil check-requirements untuk negara trip × nationality traveller (paspor `passport_country_id`, fallback `country_of_origin_id`) × `trips.travel_purpose`. Dokumen yang dihitung: milik traveller dengan `trip_id` = trip ini **atau** tanpa trip; per tipe dipilih status terbaik (`verified` > `uploaded` > `rejected`). Response (product.md §18 contoh "4/5 Complete"):
```json
{ "trip_id": "uuid",
  "required": ["passport","flight_ticket","hotel_booking","travel_insurance","visa"],
  "uploaded": ["passport","flight_ticket","hotel_booking","visa"],
  "items": [ { "type": "passport", "complete": true, "status": "verified", "document_id": "uuid" }, { "type": "travel_insurance", "complete": false, "status": "missing", "document_id": null } ],
  "completed_count": 4, "total_count": 5,
  "source": "official_visa_data", "visa_required": true }
```
`rejected` tidak dihitung complete. Dipakai juga untuk card "Document Status" di Home (product.md §9).

## Visa Checker

### `GET /v1/visa-requirements`
**Auth:** Bearer · **Role:** traveller, admin
Query: `?destination_country_id=uuid` (wajib) `&nationality_country_id=uuid&travel_purpose=tourism` (product.md §19 flow: Select Destination → Select Nationality → Check Requirement). Tanpa `nationality_country_id` dipakai nationality profil pemanggil; bila profil juga kosong → `400 VALIDATION_ERROR`.

Response:
```json
{
  "id": "uuid",
  "destination_country_id": "uuid",
  "nationality_country_id": "uuid",
  "travel_purpose": "tourism",
  "visa_required": true,
  "status": "visa_required",
  "visa_type": "Tourist Visa",
  "max_stay_days": 90,
  "required_documents": ["passport","photo","bank_statement"],
  "application_process": "...",
  "fees": "IDR 500,000",
  "min_passport_validity_months": 6,
  "official_source_url": "https://www.mofa.go.jp/...",
  "last_verified_at": "2026-09-01",
  "disclaimer": "Informasi visa dikelola admin berdasarkan sumber resmi dan dapat berubah sewaktu-waktu. ..."
}
```
`status` = `visa_required` | `visa_free`. `official_source_url` **wajib** `https://` dan non-null (ditegakkan di admin CMS, [08-admin.md](08-admin.md)) — product.md §19 eksplisit minta sumber resmi selalu ditampilkan. Kalau kombinasi belum ada datanya → `404 VISA_INFO_NOT_AVAILABLE` (tidak ditebak/di-generate AI; wajib data resmi dari admin).

## Passport Checker

### `GET /v1/me/passport-status`
**Auth:** Bearer · **Role:** traveller

Query opsional `?destination_country_id=uuid&return_date=2026-12-18`. Response (product.md §20):
```json
{
  "has_passport": true,
  "status": "valid",
  "passport_number_masked": "*****567",
  "expiration_date": "2028-08-12",
  "days_until_expiry": 660,
  "missing_fields": [],
  "validity_check": {
    "destination_country_id": "uuid", "return_date": "2026-12-18",
    "min_validity_required_months": 6, "min_validity_source": "default_rule",
    "required_valid_until": "2027-06-18", "ok": true
  },
  "disclaimer": "..."
}
```
Status: `missing` (tanggal kedaluwarsa belum diisi) | `expired` | `expiring_soon` (< 180 hari lagi) | `valid`. `validity_check` hanya bila `destination_country_id` dikirim: paspor harus berlaku minimal N bulan setelah `return_date` (default hari ini); N dari `visa_requirements.min_passport_validity_months` (purpose `tourism`, nationality = negara paspor) → `min_validity_source=official_data`, selain itu default 6 bulan (`default_rule` — *Default/Rekomendasi*). `missing_fields` mendaftar field paspor yang belum diisi di profil.

Nomor paspor hanya dikembalikan **ter-mask** (`*****` + 3 karakter terakhir) di endpoint ini dan di `GET /v1/me`; plaintext hanya ada di ekspor data milik sendiri (`GET /v1/me/export`) — lihat [04-auth-security.md](../04-auth-security.md).
