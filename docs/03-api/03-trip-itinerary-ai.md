# API — Trip Planning, Home, AI Travel Assistant, Itinerary

Melayani product.md §9, §10, §11, §17, §27–§29, §47, §48. Lihat prinsip #1 (AI bukan sumber hukum) dan #2 (crowd label) di [00-overview.md](../00-overview.md). Kode: `internal/trip/handler.go`, `internal/ai/handler.go`, `internal/home/home.go`.

> **Keputusan wawancara 2026-10-19:** Trip dibuat **traveller sendiri** saat Plan Trip (status `planning`) — tabel/endpoint `travel_plans` dihapus. **Keputusan 2026-10-22:** AI provider = endpoint **OpenAI-compatible** `/chat/completions` apa pun (OpenAI, OpenRouter, Groq, vLLM, Ollama, ...), dipilih lewat `AI_BASE_URL` + `AI_MODEL` (menggantikan Claude).

## Daftar endpoint

Path relatif terhadap `/api/v1`. Semua butuh Bearer.

| Method | Path | Role | Keterangan |
|---|---|---|---|
| POST | `/trips` | traveller | buat trip (`planning`) |
| GET | `/trips` | traveller | `?status=`, paginated |
| GET | `/trips/:id` | semua (owner; admin; guide dengan booking confirmed/completed di trip itu) | detail + itinerary |
| PATCH | `/trips/:id` | traveller (owner) | |
| POST | `/trips/:id/confirm` | traveller (owner) | `planning → upcoming` |
| POST | `/trips/:id/cancel` | traveller (owner) | |
| DELETE | `/trips/:id` | traveller (owner) | hanya `planning`/`cancelled` |
| GET | `/trips/:id/itinerary` | semua (aturan baca sama dengan `GET /trips/:id`) | |
| POST | `/trips/:id/itinerary/items` | traveller (owner) | tambah item manual |
| PATCH | `/itinerary-items/:id` | traveller (owner) | |
| DELETE | `/itinerary-items/:id` | traveller (owner) | |
| POST | `/tourist-places/:id/add-to-trip` | traveller (owner trip) | shortcut tambah item dari tempat wisata |
| POST | `/trips/:id/itinerary/generate` | traveller (owner) | AI — susun itinerary |
| POST | `/trips/:id/itinerary/regenerate` | traveller (owner) | AI — handler sama dengan `generate` |
| POST | `/ai/recommendations` | traveller | AI — rencana perjalanan dari trip |
| POST | `/ai/chat` | traveller | AI chat |
| GET | `/ai/conversations` | traveller | `?page=&per_page=` (array, tanpa `meta`) |
| GET | `/ai/conversations/:id/messages` | traveller (owner) | |
| DELETE | `/ai/conversations/:id` | traveller (owner) | |
| GET | `/home` | traveller | agregasi Home |

Endpoint `GET /trips/:id/documents/checklist` ada di [06-document-visa-passport.md](06-document-visa-passport.md).

## Trip

### `POST /v1/trips`
**Auth:** Bearer · **Role:** traveller

Request (product.md §10):
```json
{
  "country_id": "uuid",
  "destination_id": "uuid",
  "title": "Liburan Jepang",
  "start_date": "2026-12-12",
  "end_date": "2026-12-18",
  "traveller_count": 2,
  "budget_level": "medium",
  "budget_amount": 15000000,
  "budget_currency": "IDR",
  "preferences": ["culture", "food", "shopping"],
  "travel_purpose": "tourism"
}
```
Wajib: `country_id`, `start_date`, `traveller_count` (1–50), dan salah satu `end_date` **atau** `duration_days` (1–60). `budget_currency` wajib bila `budget_amount` diisi. `travel_purpose` ∈ tourism/business/study/work/transit/family (default `tourism`). `title` kosong → "Trip ke {destinasi}, {negara}".
Response `201`: trip status `planning` (`id`, `title`, `country_id`, `country_name`, `destination_id`, `destination_name`, tanggal, `duration_days`, budget, `preferences`, `travel_purpose`, `status`, `created_at`). Validasi: `end_date >= start_date`, `start_date` tidak di masa lalu (`422 TRIP_IN_PAST`), durasi maks 60 hari, destinasi harus di negara tsb (`422 DESTINATION_COUNTRY_MISMATCH`).

### `GET /v1/trips`
**Auth:** Bearer · **Role:** traveller — filter `?status=planning|upcoming|ongoing|completed|cancelled` (tab TRIPS product.md §5), paginated (`meta`).

### `GET /v1/trips/{id}`
**Auth:** Bearer — trip + `itinerary` (per hari) + `bookings` tertaut (hanya diisi untuk pemilik; untuk viewer lain `[]`). Trip yang tidak boleh dilihat → `404 TRIP_NOT_FOUND` (bukan 403). Tour guide hanya bisa membaca trip yang punya booking `confirmed`/`completed` miliknya (read-only).

### `PATCH /v1/trips/{id}` · `POST /v1/trips/{id}/confirm` · `POST /v1/trips/{id}/cancel` · `DELETE /v1/trips/{id}`
**Auth:** Bearer · ownership.
- `PATCH` (field opsional `title`, `destination_id`, `start_date`, `end_date`, `traveller_count`, `budget_*`, `preferences`, `travel_purpose`) hanya untuk trip `planning`/`upcoming` (selain itu `422 TRIP_CLOSED`); tanggal divalidasi ulang seperti saat create.
- `confirm`: `planning → upcoming` (selain itu `422 INVALID_TRIP_STATUS`).
- `cancel`: `planning/upcoming → cancelled`; ditolak bila masih ada booking aktif tertaut (`422 TRIP_HAS_ACTIVE_BOOKINGS`) — booking dibatalkan sendiri agar tier refund terlihat jelas.
- `DELETE`: soft delete, hanya trip `planning`/`cancelled` (`422 TRIP_NOT_DELETABLE`) tanpa booking aktif.

## Home

### `GET /v1/home`
**Auth:** Bearer · **Role:** traveller — agregasi Home (product.md §9). Setiap kartu bernilai `null` bila datanya tidak ada (tidak menggagalkan seluruh layar):
```json
{
  "upcoming_trip": { "...": "trip terdekat (ongoing → upcoming → planning)" },
  "document_status": { "completed_count": 4, "total_count": 5, "items": [] },
  "visa_status": { "status": "visa_required", "...": "..." },
  "recommended_destinations": [],
  "recommended_tour_guides": [],
  "unread_notifications": 3
}
```
`visa_status` hanya diisi bila nationality traveller ≠ negara trip; bila data visa tidak ada → `{ "status": "unknown", "message": "..." }`. Destinasi direkomendasikan dari `travel_preferences`, guide dari destinasi trip terdekat.

## AI Travel Assistant

**Rate limit AI** (selain limit global): 10 request/menit dan 200 request/hari per user untuk `POST /ai/recommendations`, `POST /ai/chat`, `POST /trips/:id/itinerary/generate|regenerate`. `AI_MODEL` kosong → `503 AI_NOT_CONFIGURED`. Error provider: `503 AI_UNAVAILABLE` (429/5xx/timeout/jaringan, setelah 2 kali retry), `422 AI_REFUSED` (`refusal` dari model atau `finish_reason=content_filter`), `502 AI_INCOMPLETE` (`finish_reason=length`, respons terpotong `AI_MAX_OUTPUT_TOKENS`). Error 4xx lain dari provider (misal API key/model salah) dan JSON yang tidak bisa di-decode → `500 INTERNAL_ERROR`. Detail integrasi di [05-integrations.md](../05-integrations.md#ai-openai-compatible).

### `POST /v1/ai/recommendations`
**Auth:** Bearer · **Role:** traveller (ownership trip)

Request: `{ "trip_id": "uuid", "fresh": false }`. Hasil di-cache Redis 6 jam per kombinasi input trip (hash data trip + kandidat); `fresh=true` memaksa panggilan baru.

Flow internal (product.md §11, §47):
```
Trip (negara, destinasi, tanggal, durasi, jumlah orang, budget, interests, purpose)
   → kandidat tourist_places destinasi (maks 40, termasuk jam buka, rating, estimasi biaya)
   → crowd_patterns hari mulai trip bila ada (label estimated; null bila tidak ada)
   → kandidat tour guide verified dengan schedule published di destinasi (maks 10)
   → model (`AI_MODEL`) dengan system prompt tetap + structured output (`response_format` `json_schema` strict, fallback `json_object`)
   → sanitasi: buang tourist_place_id / tourguide_id yang bukan kandidat, buang hari di luar durasi trip
```

Response:
```json
{
  "summary": "...",
  "recommended_places": [ { "tourist_place_id": "uuid", "reason": "..." } ],
  "recommended_tour_guides": [ { "tourguide_id": "uuid", "match_reason": "bahasa & destinasi cocok" } ],
  "activities": ["..."], "restaurants": ["..."], "transportation": ["..."],
  "itinerary_draft": [
    { "day": 1, "items": [ { "start_time": "09:00", "end_time": "11:00", "title": "Shibuya", "tourist_place_id": "uuid", "travel_minutes_from_prev": 0, "notes": "" } ] }
  ],
  "estimated_budget": { "currency": "IDR", "total": 12500000, "breakdown": { "accommodation": 5000000, "food": 3000000, "activities": 3000000, "transport": 1500000, "other": 0 } },
  "checklist": ["passport", "visa", "travel_insurance"],
  "crowd_data_used": true,
  "disclaimer": "Rekomendasi AI bersifat asisten perencanaan, bukan sumber hukum resmi untuk visa, imigrasi, atau keabsahan dokumen. Selalu cek kembali ke sumber resmi."
}
```
Rekomendasi tour guide **hanya** dari kandidat yang diberikan (AI tidak boleh mengarang guide). `disclaimer` selalu ada (konstanta service layer, bukan dari model). Item tanpa tempat kandidat (makan, hotel, transit) memakai `tourist_place_id: ""`.

### `POST /v1/trips/{id}/itinerary/generate` · `POST /v1/trips/{id}/itinerary/regenerate`
**Auth:** Bearer · **Role:** traveller (owner) — keduanya memanggil rekomendasi **baru** (`fresh=true`) lalu menulis `itinerary_draft` ke `itineraries` (`generated_by=ai`) + `itinerary_items`. Hari yang punya item hasil edit manual (`edited_by_user=true`) **dipertahankan** (tidak ditimpa); hari lain diganti seluruhnya. Trip `completed`/`cancelled` → `422 TRIP_CLOSED`. Response: `{ "itinerary": [DayView], "summary": "...", "crowd_data_used": bool, "disclaimer": "..." }`. Bila tidak ada kandidat yang punya pola crowd, kandidat dikirim dengan `"crowd": null` dan system prompt melarang model mengasumsikan kepadatan.

### `POST /v1/ai/chat`
**Auth:** Bearer · **Role:** traveller — free-form AI chat (request-response, bukan WebSocket).

Request: `{ "conversation_id": "uuid (opsional)", "trip_id": "uuid (opsional, hanya saat percakapan baru)", "message": "ada rekomendasi makan halal di Shibuya?" }` (pesan 1–4000 karakter) → `{ "conversation_id": "uuid", "reply": "...", "disclaimer": "..." }`. Riwayat di `ai_conversations`/`ai_messages`; hanya 20 pesan terakhir dikirim ke model. Bila percakapan tertaut trip, ringkasan trip ikut dikirim sebagai konteks data. Percakapan milik orang lain → `404 CONVERSATION_NOT_FOUND`.

### `GET /v1/ai/conversations` · `GET /v1/ai/conversations/{id}/messages` · `DELETE /v1/ai/conversations/{id}`
**Auth:** Bearer · ownership. List percakapan terbaru dulu; messages berisi `role`, `content`, `created_at` (jumlah token tidak diekspos).

## Itinerary

### `GET /v1/trips/{id}/itinerary`
**Auth:** Bearer — pemilik, admin, atau guide yang boleh membaca trip (lihat `GET /trips/{id}`; read-only).

Response: array per hari `{ id, day_number, date, generated_by, items: [...] }`, item urut `order_index`, tiap item `{ id, order_index, start_time, end_time, title, tourist_place_id, booking_id, latitude, longitude, travel_minutes_from_prev, notes, edited_by_user, tourist_place, maps_url, directions_url }` — `directions_url` = `https://www.google.com/maps/dir/?api=1&destination=<lat>,<lng>`.

### `POST /v1/trips/{id}/itinerary/items` · `PATCH /v1/itinerary-items/{id}` · `DELETE /v1/itinerary-items/{id}`
**Auth:** Bearer · **Role:** traveller (ownership via trip) — field: `day_number` (wajib saat create; 1..durasi trip), `order_index`, `title`, `start_time`/`end_time` (`HH:MM`), `tourist_place_id`, `notes`. Minimal `title` atau `tourist_place_id` (judul diambil dari nama tempat). Item yang dibuat/diubah ditandai `edited_by_user = true`. Hari (`itineraries`) dibuat otomatis bila belum ada untuk `day_number` tersebut. Trip `completed`/`cancelled` → `422 TRIP_CLOSED`.

### `POST /v1/tourist-places/{id}/add-to-trip`
`{ "trip_id": "uuid", "day_number": 1, "scheduled_time": "14:00" }` — shortcut membuat itinerary item dari tempat wisata (lihat [02-country-destination.md](02-country-destination.md)).

> Booking tour yang `confirmed` **tidak** otomatis menjadi item itinerary; efeknya ke trip hanya memindahkan trip `planning → upcoming`. Kolom `itinerary_items.booking_id` disiapkan untuk itu.
