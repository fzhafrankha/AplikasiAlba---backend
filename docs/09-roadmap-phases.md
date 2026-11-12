# 09 — Roadmap: Phase 1–4 & Future Development

Mapping langsung dari product.md §55–§56 ke modul/endpoint konkret, supaya tim tahu urutan build backend.

## Phase 1 — Core System

| Fitur (product.md) | Modul | Endpoint kunci |
|---|---|---|
| Authentication, Role management | auth | [03-api/01-auth-user.md](03-api/01-auth-user.md) |
| Traveller / Tour Guide profile | user | `PATCH /v1/me/*-profile` |
| Country information | country | `GET /v1/countries*` |
| Destination information | country | `GET /v1/destinations*` |
| Tour schedule | tourguide | `POST/PATCH /v1/tour-schedules` |
| Tour guide search | tourguide | `GET /v1/tour-guides` |
| Booking | booking | `POST /v1/bookings` |
| Payment transfer bank manual + verifikasi admin (keputusan 2026-10-22), refund bertingkat manual, earnings, payout manual | payment | [03-api/05-payment.md](03-api/05-payment.md) |
| Admin dashboard (dasar) | admin | user/tour/booking management di [03-api/08-admin.md](03-api/08-admin.md) |

**Keluaran Phase 1:** traveller bisa daftar, verifikasi email, cari tour guide, booking, bayar (end-to-end). Tabel: `users`, `refresh_tokens`, `email_otps`, `traveller_profiles`, `tourguide_profiles`, `tourguide_verification_documents`, `countries` (seed ISO), `destinations`, `tour_schedules`, `bookings`, `platform_bank_accounts`, `payments`, `refunds`, `guide_earnings`, `payouts`, `system_settings`, `idempotency_keys`, `audit_logs` (ekspor data berjalan sinkron, tanpa tabel antrian).

> **Keputusan wawancara 2026-10-19:** seluruh Phase 1–4 dibangun dalam satu rangkaian milestone (bukan rilis bertahap). Pembagian fase di bawah tetap dipakai sebagai urutan implementasi.

## Phase 2 — Travel Preparation

| Fitur | Modul | Endpoint |
|---|---|---|
| Document checker | document | [03-api/06-document-visa-passport.md](03-api/06-document-visa-passport.md) (bagian Document, tanpa OCR dulu — upload+manual checklist) |
| Passport information | document/user | `GET /v1/me/passport-status` |
| Visa information | visa | `GET /v1/visa-requirements` + admin CRUD |
| Trip management (dibuat traveller) | trip | `POST/GET /v1/trips*`, state machine trip di [07-business-rules-state-machines.md](07-business-rules-state-machines.md) |
| Itinerary (manual, belum AI) | trip | `GET /v1/trips/{id}/itinerary`, `PATCH /v1/itinerary-items/{id}` |
| Notification | notification | [03-api/07-chat-notification.md](03-api/07-chat-notification.md) + FCM |

**Tabel baru:** `trips`, `itineraries`, `itinerary_items`, `documents`, `visa_requirements`, `notifications`, `fcm_tokens`. (`bookings.trip_id` nullable FK ditambahkan di fase ini.)

## Phase 3 — Intelligence & Communication

| Fitur | Modul | Endpoint |
|---|---|---|
| AI Travel Assistant, AI recommendation, AI itinerary | ai | [03-api/03-trip-itinerary-ai.md](03-api/03-trip-itinerary-ai.md) |
| Realtime chat | chat | [06-realtime-chat.md](06-realtime-chat.md) |
| Push notification (sudah ada dari Phase 2, dipakai penuh di sini) | notification | — |
| OCR document assistance | document + ai | `POST /v1/documents/{id}/analyze` |

**Tabel baru:** `chat_rooms`, `messages`, `ai_conversations`, `ai_messages`. Kolom: `documents.ocr_*`.

## Phase 4 — Maps & Advanced Travel

| Fitur | Modul | Endpoint |
|---|---|---|
| Google Maps, Places, Routes, Directions | maps | proxy di [03-api/02-country-destination.md](03-api/02-country-destination.md) + deeplink itinerary |
| Tourist place information | country | `GET /v1/tourist-places/{id}` |
| Crowd/busyness information | country | field `crowd` di tourist place detail |
| Smart route, Crowd-aware itinerary | ai | `POST /v1/trips/{id}/itinerary/regenerate` |
| Tour guide location, Optional realtime location sharing | booking/chat | opt-in per booking, maks 12 jam, posisi terakhir di Redis — [06-realtime-chat.md](06-realtime-chat.md#6-location-sharing-phase-4) |

**Tabel baru:** `tourist_places`, `crowd_patterns` (input admin), `reviews`, `location_sessions`.

## Future Development (backlog, product.md §56)

Tidak didesain detail di dokumen ini — dicatat sebagai backlog yang **tidak boleh** mempengaruhi desain schema/API Phase 1-4 di atas (hindari over-engineering sekarang untuk fitur yang belum pasti):

Flight booking · Hotel booking · Travel insurance · Airport transfer · Public transportation · Currency converter · Weather forecast · Emergency assistance/SOS · Offline map · Multilingual AI · Voice assistant · Personalized recommendation lanjutan · Smart budget tracking · Expense tracking · Group travel management · Geofencing · Live ETA · Automatic itinerary adjustment.

Kalau salah satu dari ini mulai dikerjakan, buat dokumen baru `11-feature-<nama>.md` mengikuti format file di [03-api/](03-api/00-index.md), jangan sisipkan ke file Phase 1-4 yang sudah ada.
