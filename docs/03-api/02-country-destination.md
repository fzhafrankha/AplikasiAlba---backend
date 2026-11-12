# API — Country, Destination, Tourist Place, Crowd Info, Maps

Lihat konvensi umum di [00-index.md](00-index.md). Modul ini melayani product.md §12–§17. Kode: `internal/country/handler.go`, `internal/maps/maps.go`, `internal/trip/handler.go` (add-to-trip).

## Daftar endpoint

Path relatif terhadap `/api/v1`. Semua butuh Bearer.

| Method | Path | Role | Keterangan |
|---|---|---|---|
| GET | `/countries` | semua | list ringkas, `?search=` |
| GET | `/countries/:id` | semua | detail + visa info + destinasi populer |
| GET | `/countries/:id/destinations` | semua | `?search=&page=&per_page=` |
| GET | `/destinations` | semua | search destinasi (alias `/destinations/search`) |
| GET | `/destinations/search` | semua | `?q=` (atau `search`), `?country_id=`, `?interests=culture,food` |
| GET | `/destinations/:id` | semua | `?lat=&lng=` opsional |
| GET | `/destinations/:id/tourist-places` | semua | `?category=&search=&page=&per_page=` |
| GET | `/tourist-places/:id` | semua | `?lat=&lng=` opsional |
| POST | `/tourist-places/:id/add-to-trip` | traveller | lihat [03-trip-itinerary-ai.md](03-trip-itinerary-ai.md) |
| GET | `/maps/route` | semua | proxy Routes API |
| GET | `/maps/places/search` | semua | proxy Places API (New) Text Search |
| GET | `/maps/places/:place_id` | semua | proxy Places API (New) Place Details |

Endpoint CMS admin (`/admin/countries`, `/admin/destinations`, `/admin/tourist-places`, crowd patterns) ada di [08-admin.md](08-admin.md).

## Country

### `GET /v1/countries`
**Auth:** Bearer · **Role:** semua — query `?search=japan`. Response array ringkas (`id`, `name`, `iso_code`, `iso2`, `flag_url`, `flag_emoji`) tanpa `meta`. Data negara di-seed otomatis (keputusan wawancara 2026-10-19).

### `GET /v1/countries/{id}`
**Auth:** Bearer — response penuh: `official_name`, `calling_code`, `languages`, `currency`, `timezone`, `climate_info`, `culture_notes`, `transportation_info`, `local_regulations`, `safety_info`, `emergency_numbers`, **plus** `visa_info` (lookup `visa_requirements` purpose `tourism` untuk nationality dari query `?nationality_country_id=`, atau — bila kosong dan user adalah traveller — dari profil (`passport_country_id`, fallback `country_of_origin_id`); bila data tidak ada → `{ "status": "unknown", "message": "..." }`, lihat [06-document-visa-passport.md](06-document-visa-passport.md)), dan `popular_destinations` (destinasi teratas by `popularity_score`).

## Destination

### `GET /v1/countries/{id}/destinations`
**Auth:** Bearer — query `?search=tokyo`, paginated (`meta`). List destinasi dalam negara tersebut.

### `GET /v1/destinations` · `GET /v1/destinations/search`
**Auth:** Bearer — handler yang sama. Query `?q=` (atau `?search=`), `?country_id=`, `?interests=culture,food` (dicocokkan dengan `tags`), paginated. Dipakai di Home "Search Destination" (product.md §9).

### `GET /v1/destinations/{id}`
**Auth:** Bearer — deskripsi, `weather_info`, `transportation_info`, `country` ringkas, `timezone` (dari negara), lat/lng, `tourist_places` ringkas, `maps_url`, dan `travel` `{ distance_km, travel_time_minutes, mode }` bila query `?lat=&lng=` dikirim **dan** `GOOGLE_MAPS_API_KEY` terpasang (Routes API, cache Redis; lihat [05-integrations.md](../05-integrations.md#google-maps-platform)). Tanpa itu `travel` = `null`.

## Tourist Place

### `GET /v1/destinations/{id}/tourist-places`
**Auth:** Bearer — query `?category=nature&search=&page=1`. Ringkasan tiap tempat menyertakan `crowd_source`.

### `GET /v1/tourist-places/{id}`
**Auth:** Bearer

Response:
```json
{
  "id": "uuid",
  "destination_id": "uuid",
  "name": "Mount Fuji",
  "category": "Tourist Attraction",
  "rating": "4.8",
  "crowd_source": "estimated",
  "opening_hours": { "mon": "06:00-18:00" },
  "address": "...",
  "photos": [],
  "estimated_cost": "250000", "cost_currency": "IDR",
  "travel": { "distance_km": 24, "travel_time_minutes": 52, "mode": "drive" },
  "maps_url": "https://www.google.com/maps/search/?api=1&query=...",
  "directions_url": "https://www.google.com/maps/dir/?api=1&destination=...",
  "crowd": {
    "source": "estimated",
    "label": "Perkiraan: high",
    "current_level": "high",
    "current_percent": 72,
    "typical_busyness": [
      { "hour": "08:00", "percent": 20, "level": "low" },
      { "hour": "12:00", "percent": 72, "level": "high" }
    ]
  }
}
```

**Aturan wajib** (product.md §16, prinsip #2 di [00-overview.md](../00-overview.md)): `crowd.source` selalu salah satu dari `actual` | `estimated` | `unavailable`. Jika `unavailable`, `label` = `"Data Tidak Tersedia"` dan `current_level`/`current_percent`/`typical_busyness` dikirim `null` — client **harus** menampilkan "Data Tidak Tersedia"; backend tidak pernah mengembalikan `[]` yang bisa disalahartikan sebagai "crowd rendah". `travel` hanya diisi kalau query `lat`/`lng` dikirim.

**Keputusan wawancara 2026-10-19:** sumber crowd = **input admin** di `crowd_patterns` (`level` 0–100 per jam per hari). Bila tempat punya pola untuk hari ini → `source=estimated`, `typical_busyness` = pola **hari ini** (hari & jam lokal timezone negara destinasi), `current_level`/`current_percent` = slot jam lokal saat ini (atau `null` bila jam ini tidak diisi; `label` lalu `"Perkiraan"`). Level diturunkan dari persen: `<35 low`, `<65 medium`, `<85 high`, selain itu `very_high`. Tanpa pola (atau tanpa pola untuk hari ini) → `unavailable`. `actual` disiapkan di enum untuk provider di masa depan, saat ini tidak pernah dikirim.

### `POST /v1/tourist-places/{id}/add-to-trip`
**Auth:** Bearer · **Role:** traveller — `{ "trip_id": "uuid", "day_number": 1, "scheduled_time": "14:00" }` → `201` item itinerary baru (ownership trip dicek; lihat [03-trip-itinerary-ai.md](03-trip-itinerary-ai.md)).

## Maps proxy (Phase 4)

**Auth:** Bearer · semua role · rate limit tambahan 60 request/menit per user. API key tidak pernah dikirim ke client. Tanpa `GOOGLE_MAPS_API_KEY` → `503 MAPS_UNAVAILABLE`; error Google → `502 MAPS_UNAVAILABLE`.

### `GET /v1/maps/route`
Query wajib `from_lat`, `from_lng`, `to_lat`, `to_lng`; opsional `mode=drive|walk|transit|bicycle|two_wheeler` (default `drive`). Response `{ "route": { "distance_km", "travel_time_minutes", "mode" }, "directions_url": "https://www.google.com/maps/dir/?api=1&origin=...&destination=..." }`. Hasil di-cache Redis 6 jam dengan koordinat dibulatkan ~100 m. Rute tidak ada → `404 ROUTE_NOT_FOUND`.

### `GET /v1/maps/places/search`
Query `q` (wajib, 2–200 karakter), opsional `lat`/`lng` (location bias radius 20 km), `lang`. Response array tempat (`place_id`, `name`, `address`, `latitude`, `longitude`, `rating`, `types`, `google_maps_url`, `directions_url`), maks 20.

### `GET /v1/maps/places/{place_id}`
Query opsional `lang`. Detail tempat: field yang sama + `website`, `phone` (internasional), `opening_hours` (array teks per hari), `open_now`. `place_id` tidak valid → `404`.
