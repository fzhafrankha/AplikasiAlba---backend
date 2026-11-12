# 02 — Database Schema (MySQL)

> Diperbarui sesuai **keputusan wawancara 2026-10-19** (Trip dibuat traveller, komisi per guide, payout manual, refund bertingkat, OTP email, TOTP admin, KYC guide, crowd_patterns, location sharing) dan **keputusan 2026-10-22** (Xendit dihapus → tabel `platform_bank_accounts`, `payments` berbasis bukti transfer, `refunds` manual dengan rekening terenkripsi). **Sumber kebenaran adalah migration SQL** di `migrations/*.up.sql` (`000001_core` … `000006_admin_roles_broadcasts`); dokumen ini menyalin nama tabel/kolom/tipe/index dari sana. Bila migration berubah, dokumen ini wajib ikut diperbarui.

## 0. Konvensi

- **Primary key:** `CHAR(36)` UUID v4 untuk semua tabel yang bisa diakses lewat API publik (kecuali `system_settings` yang ber-PK `key`, dan `idempotency_keys` yang ber-PK komposit). Alasan: product.md §50 — UUID mengurangi risiko ID-enumeration, tapi **tidak menggantikan** ownership check di service layer (lihat [04-auth-security.md](04-auth-security.md)).
- Kolom waktu: `created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3)` dan (bila tabelnya bisa diubah) `updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3)`. Tabel append-only hanya punya `created_at` (ditandai di bawah). Tabel yang mendukung soft delete punya `deleted_at DATETIME(3) NULL` (GORM).
- Semua waktu disimpan **UTC** (MySQL lokal di `docker-compose.yml` dijalankan dengan `--default-time-zone=+00:00`).
- **Uang:** `DECIMAL(14,2)` + kolom `currency VARCHAR(3)` (ISO 4217) di setiap baris yang berisi nominal. Tidak ada konversi kurs di database — angka selalu dalam mata uang baris tersebut (keputusan wawancara: guide memilih mata uang per schedule).
- Migration pakai **golang-migrate** versioned `.sql` di `migrations/` (di-embed lewat `migrations/embed.go`), bukan GORM AutoMigrate.
- Data sensitif (nomor paspor, rekening bank guide, rekening tujuan refund traveller, TOTP secret) disimpan **terenkripsi** AES-256-GCM (`VARBINARY`), key dari env `ENCRYPTION_KEY` — detail di [04-auth-security.md](04-auth-security.md).
- Charset `utf8mb4`, collation `utf8mb4_unicode_ci`, engine InnoDB untuk semua tabel.
- FK di bawah ditulis `FK→tabel.kolom`; bila migration tidak mendefinisikan constraint, kolom ditulis tanpa `FK` (misal `tourguide_profiles.verified_by`).

## 1. Entity Relationship (ringkas)

```mermaid
erDiagram
    USERS ||--o| TRAVELLER_PROFILES : has
    USERS ||--o| TOURGUIDE_PROFILES : has
    TOURGUIDE_PROFILES ||--o{ TOURGUIDE_VERIFICATION_DOCUMENTS : uploads
    COUNTRIES ||--o{ DESTINATIONS : contains
    DESTINATIONS ||--o{ TOURIST_PLACES : contains
    TOURIST_PLACES ||--o{ CROWD_PATTERNS : has
    TOURGUIDE_PROFILES ||--o{ TOUR_SCHEDULES : creates
    TOUR_SCHEDULES ||--o{ BOOKINGS : receives
    USERS ||--o{ TRIPS : plans
    TRIPS ||--o{ BOOKINGS : "links (optional)"
    USERS ||--o{ BOOKINGS : makes
    BOOKINGS ||--o{ PAYMENTS : has
    PLATFORM_BANK_ACCOUNTS ||--o{ PAYMENTS : receives
    PAYMENTS ||--o{ REFUNDS : has
    BOOKINGS ||--o| GUIDE_EARNINGS : produces
    TOURGUIDE_PROFILES ||--o{ PAYOUTS : receives
    PAYOUTS ||--o{ GUIDE_EARNINGS : settles
    TRIPS ||--o{ ITINERARIES : has
    ITINERARIES ||--o{ ITINERARY_ITEMS : has
    TRIPS ||--o{ AI_CONVERSATIONS : has
    AI_CONVERSATIONS ||--o{ AI_MESSAGES : has
    USERS ||--o{ DOCUMENTS : owns
    COUNTRIES ||--o{ VISA_REQUIREMENTS : "destination of"
    USERS ||--o{ CHAT_ROOMS : participates
    CHAT_ROOMS ||--o{ MESSAGES : has
    USERS ||--o{ NOTIFICATIONS : receives
    BOOKINGS ||--o| REVIEWS : has
    BOOKINGS ||--o{ LOCATION_SESSIONS : has
    USERS ||--o{ REFRESH_TOKENS : has
    USERS ||--o{ FCM_TOKENS : has
    USERS ||--o{ EMAIL_OTPS : has
```

Tidak ada tabel antrian ekspor/hapus data: ekspor data berjalan **sinkron** (`GET /api/v1/me/export`) dan hapus akun langsung meng-anonymize (`POST /api/v1/me/delete`) — lihat [03-api/01-auth-user.md](03-api/01-auth-user.md#privasi-data-uu-pdp--keputusan-wawancara-2026-10-19).

## 2. Identity & Akun (`000001_core`)

### `users`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| email | VARCHAR(255) NOT NULL | disimpan lowercase |
| phone_number | VARCHAR(32) NULL | E.164 |
| password_hash | VARCHAR(255) NOT NULL | bcrypt; dikosongkan (`''`) saat akun dihapus |
| role | ENUM('traveller','tour_guide','admin') NOT NULL | |
| admin_roles | SET('super_admin','finance','support','content','ops') NULL | `000006`; sub-role admin (minimal satu untuk role `admin`, NULL untuk role lain). Admin yang sudah ada di-backfill `super_admin`. Lihat [04-auth-security.md §3](04-auth-security.md#3-rbac-matrix) |
| status | ENUM('active','inactive','suspended') NOT NULL DEFAULT 'active' | |
| name | VARCHAR(255) NOT NULL | |
| profile_photo_key | VARCHAR(512) NULL | object key R2 dengan prefix `public/profile-photos/{user_id}/` |
| country_of_origin_id | CHAR(36) NULL FK→countries.id | dipakai sebagai nationality default |
| date_of_birth | DATE NULL | |
| preferred_language | VARCHAR(10) NOT NULL DEFAULT 'id' | |
| email_verified_at | DATETIME(3) NULL | **wajib terisi sebelum traveller bisa booking** |
| totp_secret_encrypted | VARBINARY(512) NULL | AES-GCM; **wajib** untuk admin |
| totp_enabled_at | DATETIME(3) NULL | NULL → admin harus `mfa/setup` dulu saat login |
| last_login_at | DATETIME(3) NULL | |
| anonymized_at | DATETIME(3) NULL | diisi saat hapus akun (UU PDP), PII ditimpa |
| created_at, updated_at, deleted_at | DATETIME(3) | |

Index: `UNIQUE uq_users_email(email)`, `UNIQUE uq_users_phone(phone_number)`, `KEY idx_users_role_status(role, status)`.

Tidak ada kolom lockout (`failed_login_count`/`locked_until`): pembatasan percobaan login memakai Redis (10 percobaan / 15 menit per identifier → `429 TOO_MANY_LOGIN_ATTEMPTS`). Tidak ada `preferred_currency` maupun `phone_verified_at`.

### `refresh_tokens` (append-only, hanya `created_at`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| user_id | CHAR(36) NOT NULL FK→users.id ON DELETE CASCADE | |
| family_id | CHAR(36) NOT NULL | satu rantai rotasi; reuse token yang sudah dirotasi → revoke semua token user |
| token_hash | CHAR(64) NOT NULL | SHA-256 hex dari token opaque |
| expires_at | DATETIME(3) NOT NULL | default 30 hari (`REFRESH_TOKEN_TTL`) |
| revoked_at | DATETIME(3) NULL | |
| user_agent | VARCHAR(255) NULL | |
| ip | VARCHAR(64) NULL | |
| created_at | DATETIME(3) | |

Index: `UNIQUE uq_refresh_tokens_hash(token_hash)`, `KEY idx_refresh_tokens_user(user_id)`, `KEY idx_refresh_tokens_family(family_id)`. Token yang sudah kedaluwarsa > 24 jam dihapus job `auth-cleanup`.

### `email_otps` (append-only, hanya `created_at`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| user_id | CHAR(36) NOT NULL FK→users.id ON DELETE CASCADE | |
| purpose | ENUM('verify_email','reset_password') NOT NULL | |
| code_hash | CHAR(64) NOT NULL | HMAC-SHA256 hex kode 6 digit; key HMAC diturunkan dari `ENCRYPTION_KEY` — tidak pernah plaintext |
| attempts | TINYINT UNSIGNED NOT NULL DEFAULT 0 | maks 5, setelah itu OTP hangus |
| expires_at | DATETIME(3) NOT NULL | 10 menit |
| consumed_at | DATETIME(3) NULL | |
| created_at | DATETIME(3) | |

Index: `KEY idx_email_otps_user_purpose(user_id, purpose, created_at)`. OTP > 7 hari dihapus job `auth-cleanup`.

### `fcm_tokens`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| user_id | CHAR(36) NOT NULL FK→users.id ON DELETE CASCADE | |
| token_hash | CHAR(64) NOT NULL | SHA-256 dari `device_token` (kunci unik, karena token bisa > 255 karakter) |
| device_token | VARCHAR(1024) NOT NULL | |
| platform | ENUM('android','ios','web') NOT NULL | |
| last_seen_at | DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) | |
| created_at | DATETIME(3) | tidak ada `updated_at` |

Index: `UNIQUE uq_fcm_tokens_hash(token_hash)`, `KEY idx_fcm_tokens_user(user_id)`. Token yang ditolak FCM dihapus otomatis.

## 3. Profil (`000002_profiles_catalog`)

### `traveller_profiles`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| user_id | CHAR(36) NOT NULL FK→users.id ON DELETE CASCADE | 1-1 |
| travel_preferences | JSON NULL | array: nature/culture/shopping/food/adventure/history/family/luxury/budget/photography |
| passport_number_encrypted | VARBINARY(512) NULL | AES-GCM |
| passport_expiration_date | DATE NULL | |
| passport_country_id | CHAR(36) NULL FK→countries.id | |
| created_at, updated_at | DATETIME(3) | |

Index: `UNIQUE uq_traveller_profiles_user(user_id)`.

### `tourguide_profiles`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| user_id | CHAR(36) NOT NULL FK→users.id ON DELETE CASCADE | 1-1 |
| bio | TEXT NULL | |
| experience_years | SMALLINT UNSIGNED NULL | |
| languages | JSON NULL | array tag bahasa BCP 47 |
| certifications | JSON NULL | ringkasan teks; file bukti ada di `tourguide_verification_documents` |
| base_price_per_day | DECIMAL(14,2) NULL | |
| currency | VARCHAR(3) NOT NULL DEFAULT 'IDR' | mata uang default saat buat schedule |
| rating_avg | DECIMAL(3,2) NOT NULL DEFAULT 0 | denormalized dari `reviews` |
| rating_count | INT UNSIGNED NOT NULL DEFAULT 0 | |
| commission_rate | DECIMAL(5,2) NULL | persen; **NULL → fallback `system_settings.commission_rate_default`** |
| bank_account_encrypted | VARBINARY(1024) NULL | AES-GCM JSON `{bank_name, account_number, account_holder, swift_code?, country?}` untuk payout manual |
| verification_status | ENUM('unsubmitted','pending','verified','rejected') NOT NULL DEFAULT 'unsubmitted' | |
| verification_note | VARCHAR(500) NULL | alasan reject dari admin |
| verified_at | DATETIME(3) NULL | |
| verified_by | CHAR(36) NULL | user id admin (tanpa FK constraint) |
| created_at, updated_at | DATETIME(3) | |

Index: `UNIQUE uq_tourguide_profiles_user(user_id)`, `KEY idx_tourguide_profiles_verification(verification_status)`. Tidak ada kolom `destination_ids` — destinasi yang dilayani guide diturunkan dari `tour_schedules` (search guide memfilter lewat schedule yang `published`).

### `tourguide_verification_documents`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| tourguide_id | CHAR(36) NOT NULL FK→tourguide_profiles.id ON DELETE CASCADE | |
| type | ENUM('id_card','certificate','other') NOT NULL | minimal 1 `id_card` saat submit KYC |
| file_key | VARCHAR(512) NOT NULL | R2 private, prefix `private/guide-kyc/{user_id}/` |
| content_type | VARCHAR(100) NULL | dari HEAD object saat verifikasi upload |
| created_at, deleted_at | DATETIME(3) | tidak ada `updated_at`/status per dokumen |

Index: `KEY idx_tg_verif_docs_guide(tourguide_id)`. Submit ulang KYC mengganti seluruh set dokumen.

## 4. Master data

### `countries` (`000001_core`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| name | VARCHAR(100) NOT NULL | |
| official_name | VARCHAR(200) NULL | |
| iso_code | CHAR(3) NOT NULL | ISO 3166-1 alpha-3 |
| iso2 | CHAR(2) NOT NULL | ISO 3166-1 alpha-2 |
| flag_url | VARCHAR(512) NULL | |
| flag_emoji | VARCHAR(16) NULL | |
| calling_code | VARCHAR(16) NULL | |
| languages | JSON NULL | |
| currency | VARCHAR(3) NULL | |
| timezone | VARCHAR(64) NULL | IANA tz utama — dipakai juga sebagai timezone destinasi & tour schedule |
| climate_info | TEXT NULL | |
| culture_notes | TEXT NULL | |
| transportation_info | TEXT NULL | |
| local_regulations | TEXT NULL | |
| safety_info | TEXT NULL | |
| emergency_numbers | JSON NULL | object `{ "police": "110", ... }` |
| created_at, updated_at, deleted_at | DATETIME(3) | |

Index: `UNIQUE uq_countries_iso_code(iso_code)`, `UNIQUE uq_countries_iso2(iso2)`, `KEY idx_countries_name(name)`.

**Seed:** negara referensi dari `seeds/countries.json` (nama, nama resmi, alpha-2/alpha-3, mata uang, bahasa, emoji/URL bendera, timezone utama, kode telepon) di-insert lewat `migrate seed` / `migrate up` (dan saat API start dengan `MIGRATE_ON_START=true`), idempotent (`INSERT IGNORE`) — negara yang sudah ada tidak diubah. Konten deskriptif (budaya, regulasi, dsb) diisi admin (keputusan wawancara 2026-10-19).

### `destinations`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| country_id | CHAR(36) NOT NULL FK→countries.id | |
| name | VARCHAR(100) NOT NULL | |
| description | TEXT NULL | |
| weather_info | JSON NULL | |
| transportation_info | TEXT NULL | |
| photo_url | VARCHAR(512) NULL | |
| latitude, longitude | DECIMAL(10,7) NULL | |
| tags | JSON NULL | interest tags untuk search/rekomendasi |
| popularity_score | INT NOT NULL DEFAULT 0 | |
| created_at, updated_at, deleted_at | DATETIME(3) | |

Index: `KEY idx_destinations_country(country_id)`, `KEY idx_destinations_name(name)`. Tidak ada kolom `timezone` (timezone diambil dari `countries.timezone`) dan tidak ada FULLTEXT index.

### `tourist_places`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| destination_id | CHAR(36) NOT NULL FK→destinations.id | |
| name | VARCHAR(150) NOT NULL | |
| category | VARCHAR(50) NULL | |
| description | TEXT NULL | |
| photos | JSON NULL | array URL |
| address | VARCHAR(255) NULL | |
| latitude, longitude | DECIMAL(10,7) NULL | |
| opening_hours | JSON NULL | `{ "mon": "06:00-18:00", ... }` |
| rating | DECIMAL(3,2) NULL | |
| website | VARCHAR(512) NULL | |
| contact_phone | VARCHAR(50) NULL | |
| estimated_cost | DECIMAL(14,2) NULL | |
| cost_currency | VARCHAR(3) NULL | |
| google_place_id | VARCHAR(255) NULL | |
| crowd_data_source | ENUM('actual','estimated','unavailable') NOT NULL DEFAULT 'unavailable' | otomatis `estimated` bila admin mengisi `crowd_patterns`, kembali `unavailable` bila dikosongkan; `actual` disiapkan, belum ada provider |
| created_at, updated_at, deleted_at | DATETIME(3) | |

Index: `KEY idx_tourist_places_destination(destination_id, category)`, `KEY idx_tourist_places_name(name)`.

### `crowd_patterns` (menggantikan `crowd_snapshots`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| tourist_place_id | CHAR(36) NOT NULL FK→tourist_places.id ON DELETE CASCADE | |
| day_of_week | TINYINT UNSIGNED NOT NULL | 0=Minggu … 6=Sabtu |
| hour | TINYINT UNSIGNED NOT NULL | 0–23, jam lokal (timezone negara) |
| level | TINYINT UNSIGNED NOT NULL | **0–100** (persen keramaian tipikal) |
| created_at, updated_at | DATETIME(3) | |

Index: `UNIQUE uq_crowd_patterns_slot(tourist_place_id, day_of_week, hour)`. Diisi admin (keputusan wawancara 2026-10-19) — data ini **selalu** ditampilkan dengan `source=estimated` / label "Perkiraan". Label level diturunkan API dari angka: `< 35 → low`, `< 65 → medium`, `< 85 → high`, selain itu `very_high`.

### `visa_requirements`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| destination_country_id | CHAR(36) NOT NULL FK→countries.id | |
| nationality_country_id | CHAR(36) NOT NULL FK→countries.id | |
| travel_purpose | VARCHAR(30) NOT NULL DEFAULT 'tourism' | divalidasi API: tourism/business/study/work/transit/family |
| visa_required | BOOLEAN NOT NULL | |
| visa_type | VARCHAR(50) NULL | |
| max_stay_days | SMALLINT UNSIGNED NULL | |
| required_documents | JSON NULL | array tipe dokumen (enum `documents.type`) |
| application_process | TEXT NULL | |
| fees | VARCHAR(100) NULL | |
| min_passport_validity_months | TINYINT UNSIGNED NULL | NULL → default 6 |
| official_source_url | VARCHAR(512) NOT NULL | **wajib** `https://` — product.md §19 |
| last_verified_at | DATE NOT NULL | default hari ini setiap kali admin menyimpan |
| managed_by_admin_id | CHAR(36) NULL | admin terakhir yang mengubah (tanpa FK constraint) |
| created_at, updated_at | DATETIME(3) | |

Index: `UNIQUE uq_visa_requirements_pair(destination_country_id, nationality_country_id, travel_purpose)`. Hapus = hard delete.

## 5. Trip & Itinerary (`000003_trips_tours_bookings`)

**Keputusan wawancara 2026-10-19:** Trip dibuat **oleh traveller sendiri** saat "Plan Trip" (product.md §10), bukan otomatis dari booking. Itinerary, dokumen, percakapan AI, dan booking tour guide menempel ke Trip. Tabel `travel_plans` **dihapus**.

### `trips`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| traveller_id | CHAR(36) NOT NULL FK→users.id | ownership |
| country_id | CHAR(36) NOT NULL FK→countries.id | |
| destination_id | CHAR(36) NULL FK→destinations.id | harus berada di `country_id` |
| title | VARCHAR(150) NOT NULL | default "Trip ke {destinasi}, {negara}" |
| start_date, end_date | DATE NOT NULL | `end_date >= start_date`, durasi maks 60 hari |
| traveller_count | SMALLINT UNSIGNED NOT NULL DEFAULT 1 | |
| budget_level | ENUM('low','medium','high','luxury') NULL | |
| budget_amount | DECIMAL(14,2) NULL | |
| budget_currency | VARCHAR(3) NULL | |
| preferences | JSON NULL | array interest |
| travel_purpose | VARCHAR(30) NOT NULL DEFAULT 'tourism' | untuk document/visa checker |
| status | ENUM('planning','upcoming','ongoing','completed','cancelled') NOT NULL DEFAULT 'planning' | lihat [07](07-business-rules-state-machines.md) |
| created_at, updated_at, deleted_at | DATETIME(3) | |

Index: `KEY idx_trips_traveller_status(traveller_id, status)`, `KEY idx_trips_dates(status, start_date, end_date)`.

### `itineraries`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| trip_id | CHAR(36) NOT NULL FK→trips.id ON DELETE CASCADE | |
| day_number | SMALLINT UNSIGNED NOT NULL | |
| date | DATE NULL | |
| generated_by | ENUM('ai','manual') NOT NULL DEFAULT 'manual' | |
| created_at, updated_at | DATETIME(3) | |

Index: `UNIQUE uq_itineraries_trip_day(trip_id, day_number)`.

### `itinerary_items`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| itinerary_id | CHAR(36) NOT NULL FK→itineraries.id ON DELETE CASCADE | |
| order_index | SMALLINT UNSIGNED NOT NULL | |
| start_time, end_time | TIME NULL | jam lokal destinasi |
| title | VARCHAR(150) NOT NULL | "Lunch", "Hotel", nama tempat |
| tourist_place_id | CHAR(36) NULL FK→tourist_places.id ON DELETE SET NULL | |
| booking_id | CHAR(36) NULL FK→bookings.id ON DELETE SET NULL | disiapkan untuk item dari tour terbooking |
| latitude, longitude | DECIMAL(10,7) NULL | disalin dari tourist place bila ada |
| travel_minutes_from_prev | SMALLINT UNSIGNED NULL | dari AI planner |
| notes | VARCHAR(500) NULL | |
| edited_by_user | BOOLEAN NOT NULL DEFAULT FALSE | hari yang punya item hasil edit manual tidak ditimpa saat regenerate AI |
| created_at, updated_at | DATETIME(3) | |

Index: `KEY idx_itinerary_items_order(itinerary_id, order_index)`.

### `ai_conversations` (`000005`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| user_id | CHAR(36) NOT NULL FK→users.id ON DELETE CASCADE | |
| trip_id | CHAR(36) NULL FK→trips.id ON DELETE SET NULL | konteks percakapan |
| title | VARCHAR(150) NULL | 80 karakter pertama pesan pertama |
| created_at, updated_at | DATETIME(3) | |

Index: `KEY idx_ai_conversations_user(user_id, updated_at)`.

### `ai_messages` (append-only, hanya `created_at`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| conversation_id | CHAR(36) NOT NULL FK→ai_conversations.id ON DELETE CASCADE | |
| role | ENUM('user','assistant') NOT NULL | |
| content | MEDIUMTEXT NOT NULL | |
| input_tokens, output_tokens | INT UNSIGNED NULL | untuk monitoring biaya (diisi pada pesan assistant) |
| created_at | DATETIME(3) | |

Index: `KEY idx_ai_messages_conversation(conversation_id, created_at)`. Hanya 20 pesan terakhir yang dikirim ke model.

## 6. Tour, Booking, Payment

### `tour_schedules` (`000003`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| tourguide_id | CHAR(36) NOT NULL FK→tourguide_profiles.id | diambil dari sesi, bukan body |
| destination_id | CHAR(36) NOT NULL FK→destinations.id | |
| title | VARCHAR(150) NOT NULL | |
| description | TEXT NULL | |
| category | VARCHAR(50) NULL | |
| date | DATE NOT NULL | tanggal lokal destinasi |
| start_time, end_time | TIME NOT NULL | jam lokal destinasi |
| timezone | VARCHAR(64) NOT NULL | dari `countries.timezone` negara destinasi saat simpan |
| starts_at, ends_at | DATETIME(3) NOT NULL | UTC, dihitung server dari date/time/timezone |
| capacity | SMALLINT UNSIGNED NOT NULL | 1–500 |
| booked_count | SMALLINT UNSIGNED NOT NULL DEFAULT 0 | |
| price | DECIMAL(14,2) NOT NULL | per orang (bilangan bulat untuk IDR/VND/JPY/KRW) |
| currency | VARCHAR(3) NOT NULL | **dipilih guide**, harus ada di `system_settings.supported_currencies` |
| meeting_point | VARCHAR(255) NULL | |
| meeting_point_lat, meeting_point_lng | DECIMAL(10,7) NULL | |
| status | ENUM('draft','published','full','cancelled','completed') NOT NULL DEFAULT 'draft' | |
| cancelled_reason | VARCHAR(255) NULL | |
| created_at, updated_at, deleted_at | DATETIME(3) | |

Index: `KEY idx_tour_schedules_search(destination_id, date, status)`, `KEY idx_tour_schedules_guide(tourguide_id, date)`, `KEY idx_tour_schedules_starts(status, starts_at)`.

### `bookings` (`000003`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | tidak ada `booking_code` terpisah — `id` dipakai sebagai referensi |
| tour_schedule_id | CHAR(36) NOT NULL FK→tour_schedules.id | |
| traveller_id | CHAR(36) NOT NULL FK→users.id | |
| trip_id | CHAR(36) NULL FK→trips.id ON DELETE SET NULL | **opsional**, harus milik traveller yang sama dan trip masih bisa diedit |
| participant_count | SMALLINT UNSIGNED NOT NULL | 1–50 |
| unit_price | DECIMAL(14,2) NOT NULL | snapshot harga |
| total_price | DECIMAL(14,2) NOT NULL | |
| currency | VARCHAR(3) NOT NULL | snapshot dari schedule |
| status | ENUM('pending','awaiting_verification','paid','confirmed','completed','cancelled','refunded','failed') NOT NULL DEFAULT 'pending' | `awaiting_verification` = bukti transfer menunggu verifikasi admin (slot tetap ditahan); `paid`/`failed` tidak ditulis kode saat ini |
| hold_expires_at | DATETIME(3) NOT NULL | `now + booking_hold_hours`, dibatasi maks `starts_at − 1 jam`; diperpanjang ke minimal `now + 6 jam` saat bukti ditolak |
| cancelled_reason | VARCHAR(255) NULL | |
| cancelled_by | ENUM('traveller','tour_guide','admin','system') NULL | menentukan tier refund |
| cancelled_at | DATETIME(3) NULL | |
| confirmed_at, completed_at | DATETIME(3) NULL | |
| created_at, updated_at | DATETIME(3) | tidak ada `deleted_at` |

Index: `KEY idx_bookings_traveller(traveller_id, status)`, `KEY idx_bookings_schedule(tour_schedule_id, status)`, `KEY idx_bookings_hold(status, hold_expires_at)`, `KEY idx_bookings_trip(trip_id)`.

### `reviews` (`000003`, append-only, hanya `created_at`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| booking_id | CHAR(36) NOT NULL FK→bookings.id | |
| traveller_id | CHAR(36) NOT NULL FK→users.id | |
| tourguide_id | CHAR(36) NOT NULL FK→tourguide_profiles.id | |
| rating | TINYINT UNSIGNED NOT NULL | 1–5 |
| comment | TEXT NULL | di-NULL-kan saat akun traveller dihapus |
| created_at | DATETIME(3) | |

Index: `UNIQUE uq_reviews_booking(booking_id)`, `KEY idx_reviews_guide(tourguide_id, created_at)`.

### `platform_bank_accounts` (`000004_payments`)
Keputusan 2026-10-22: rekening tujuan transfer traveller, dikelola admin (`/api/v1/admin/bank-accounts`). Satu atau lebih per mata uang.

| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| bank_name | VARCHAR(100) NOT NULL | |
| account_number | VARCHAR(50) NOT NULL | plaintext (rekening platform, memang ditampilkan ke traveller); spasi dibuang |
| account_holder | VARCHAR(150) NOT NULL | |
| currency | VARCHAR(3) NOT NULL | traveller hanya melihat rekening dengan mata uang booking |
| swift_code | VARCHAR(20) NULL | untuk transfer internasional |
| notes | VARCHAR(255) NULL | |
| is_active | BOOLEAN NOT NULL DEFAULT TRUE | `DELETE` atas rekening yang sudah dipakai payment hanya menonaktifkan |
| display_order | SMALLINT NOT NULL DEFAULT 0 | |
| created_at, updated_at | DATETIME(3) | |

Index: `KEY idx_platform_bank_accounts_currency(currency, is_active, display_order)`.

### `payments` (`000004_payments`)
Satu baris per bukti transfer yang dikirim traveller. `submitted → paid` (approve admin) atau `rejected`.

| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| booking_id | CHAR(36) NOT NULL FK→bookings.id | 1 booking bisa punya beberapa bukti (mis. setelah ditolak) |
| provider | VARCHAR(20) NOT NULL DEFAULT 'manual_transfer' | |
| bank_account_id | CHAR(36) NOT NULL FK→platform_bank_accounts.id | rekening tujuan yang dipilih traveller |
| amount | DECIMAL(14,2) NOT NULL | tagihan (= `bookings.total_price`, dibulatkan per mata uang) |
| currency | VARCHAR(3) NOT NULL | |
| transferred_amount | DECIMAL(14,2) NOT NULL | nominal yang diklaim traveller; tidak divalidasi otomatis |
| sender_name | VARCHAR(150) NOT NULL | ditimpa `Pengguna Terhapus` saat akun dihapus |
| sender_bank | VARCHAR(100) NOT NULL | |
| transfer_date | DATE NOT NULL | maks 24 jam di masa depan |
| proof_file_key | VARCHAR(512) NOT NULL | object key `private/payment-proofs/{user_id}/...`; dikosongkan & file dihapus saat akun dihapus |
| commission_rate | DECIMAL(5,2) NOT NULL DEFAULT 0 | **snapshot** saat bukti dikirim (per guide → fallback global) |
| commission_amount | DECIMAL(14,2) NOT NULL DEFAULT 0 | dihitung saat approve, dihitung ulang setelah refund `completed` |
| payout_amount | DECIMAL(14,2) NOT NULL DEFAULT 0 | `amount − refunded_amount − commission_amount` |
| refunded_amount | DECIMAL(14,2) NOT NULL DEFAULT 0 | total refund yang sudah `completed` |
| status | ENUM('submitted','paid','rejected','refunded','partially_refunded') NOT NULL DEFAULT 'submitted' | |
| submitted_at | DATETIME(3) NOT NULL | |
| reviewed_by | CHAR(36) NULL | admin yang approve/reject (tanpa FK constraint) |
| reviewed_at | DATETIME(3) NULL | |
| review_note | VARCHAR(500) NULL | catatan approve / alasan reject |
| paid_at | DATETIME(3) NULL | |
| created_at, updated_at | DATETIME(3) | |

Index: `KEY idx_payments_booking(booking_id)`, `KEY idx_payments_status(status, submitted_at)`. Kunci idempotensi dari client (`Idempotency-Key`) disimpan di `idempotency_keys`, bukan di tabel ini.

### `refunds` (`000004`)
Refund ditransfer **manual** oleh admin ke rekening traveller.

| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| payment_id | CHAR(36) NOT NULL FK→payments.id | |
| booking_id | CHAR(36) NOT NULL FK→bookings.id | |
| amount | DECIMAL(14,2) NOT NULL | dibatasi sisa nominal yang belum direfund/`pending` |
| currency | VARCHAR(3) NOT NULL | |
| percent | DECIMAL(5,2) NOT NULL | hasil tier/override |
| policy_tier | VARCHAR(50) NOT NULL | label jejak, misal `>=168h:100%`, `>=48h:50%`, `guide_cancelled:100%`, `admin_cancelled:100%`, `admin_override:30%`, `admin_refund:50%`, `late_payment:100%` |
| reason | VARCHAR(255) NULL | |
| initiated_by_user_id | CHAR(36) NULL | NULL = sistem |
| destination_account_encrypted | VARBINARY(1024) NULL | AES-256-GCM dari JSON `{bank_name, account_number, account_holder, swift_code}`. NULL = traveller belum mengisi (pembatalan guide/admin, approve terlambat) |
| status | ENUM('pending','completed','cancelled') NOT NULL DEFAULT 'pending' | `cancelled` belum ditulis kode |
| reference | VARCHAR(100) NULL | no. referensi transfer dari admin |
| proof_file_key | VARCHAR(512) NULL | opsional, `private/refund-proofs/{admin_id}/...` |
| completed_by | CHAR(36) NULL | admin (tanpa FK constraint) |
| completed_at | DATETIME(3) NULL | |
| created_at, updated_at | DATETIME(3) | |

Index: `KEY idx_refunds_payment(payment_id)`, `KEY idx_refunds_status(status, created_at)`.

### `guide_earnings` (ledger, `000004`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| tourguide_id | CHAR(36) NOT NULL FK→tourguide_profiles.id | |
| booking_id | CHAR(36) NOT NULL FK→bookings.id | 1 entri per booking |
| payment_id | CHAR(36) NOT NULL FK→payments.id | |
| gross_amount | DECIMAL(14,2) NOT NULL | nominal yang ditahan platform (setelah refund) |
| commission_amount | DECIMAL(14,2) NOT NULL | |
| net_amount | DECIMAL(14,2) NOT NULL | dihitung ulang setelah refund |
| currency | VARCHAR(3) NOT NULL | |
| status | ENUM('pending','available','paid_out','reversed') NOT NULL DEFAULT 'pending' | `pending` saat payment di-approve, `available` setelah tour completed, `paid_out` saat masuk payout, `reversed` bila direfund penuh sebelum payout |
| available_at | DATETIME(3) NULL | |
| payout_id | CHAR(36) NULL FK→payouts.id | |
| created_at, updated_at | DATETIME(3) | |

Index: `UNIQUE uq_guide_earnings_booking(booking_id)`, `KEY idx_guide_earnings_guide(tourguide_id, status, currency)`. Refund setelah earning `paid_out` tidak menulis ulang ledger; dicatat audit `payment.earning_clawback_required` untuk rekonsiliasi manual.

### `payouts` (`000004`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| tourguide_id | CHAR(36) NOT NULL FK→tourguide_profiles.id | |
| amount | DECIMAL(14,2) NOT NULL | jumlah `net_amount` earnings yang dibundel |
| currency | VARCHAR(3) NOT NULL | 1 payout = 1 mata uang |
| status | ENUM('pending','paid','cancelled') NOT NULL DEFAULT 'pending' | |
| reference | VARCHAR(100) NULL | no. referensi transfer bank (diisi saat `mark-paid`) |
| note | VARCHAR(500) NULL | |
| created_by | CHAR(36) NOT NULL | user id admin (tanpa FK constraint) |
| paid_at | DATETIME(3) NULL | |
| created_at, updated_at | DATETIME(3) | |

Index: `KEY idx_payouts_guide(tourguide_id, status)`. Tidak ada kolom bukti transfer (file).

## 7. Dokumen (`000005`)

### `documents`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| traveller_id | CHAR(36) NOT NULL FK→users.id | **ownership check wajib** (bagian dari query) |
| trip_id | CHAR(36) NULL FK→trips.id ON DELETE SET NULL | |
| type | ENUM('passport','visa','flight_ticket','hotel_booking','travel_insurance','identity_card','photo','bank_statement','other') NOT NULL | |
| file_key | VARCHAR(512) NOT NULL | R2 private `private/documents/{user_id}/{uuid}.{ext}` |
| content_type | VARCHAR(100) NULL | dari HEAD object |
| status | ENUM('uploaded','verified','rejected') NOT NULL DEFAULT 'uploaded' | baris baru dibuat setelah upload terverifikasi, jadi tidak ada status `pending_upload` |
| verified_by | ENUM('traveller','admin') NULL | `traveller` = konfirmasi mandiri "data benar"; `admin` = review admin |
| verified_at | DATETIME(3) NULL | |
| rejection_reason | VARCHAR(255) NULL | |
| ocr_extracted_data | JSON NULL | bantuan administratif |
| ocr_confidence | DECIMAL(4,3) NULL | 0–1 |
| ocr_analyzed_at | DATETIME(3) NULL | |
| created_at, updated_at, deleted_at | DATETIME(3) | |

Index: `KEY idx_documents_owner(traveller_id, type)`, `KEY idx_documents_trip(trip_id)`.

## 8. Chat, Notifikasi, Lokasi (`000005`)

### `chat_rooms`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| type | ENUM('traveller_guide','traveller_admin','guide_admin') NOT NULL | ditentukan server dari role, bukan input client |
| participant_a_id | CHAR(36) NOT NULL FK→users.id | traveller (room guide) / pemilik tiket support |
| participant_b_id | CHAR(36) NULL FK→users.id | guide untuk `traveller_guide`; **NULL** untuk room `*_admin` (milik antrian support admin bersama) |
| pair_key | VARCHAR(100) NOT NULL | `tg:{traveller}:{guide}` atau `{type}:{user}` — 1 room per pasangan |
| booking_id | CHAR(36) NULL | booking terakhir yang dirujuk (tanpa FK constraint) |
| subject | VARCHAR(150) NULL | untuk support inbox ("Payment Problem") |
| assigned_admin_id | CHAR(36) NULL | admin yang menangani room support |
| last_message_at | DATETIME(3) NULL | |
| last_sender_id | CHAR(36) NULL | dipakai filter "belum dibalas" di support inbox |
| created_at | DATETIME(3) | tidak ada `updated_at` |

Index: `UNIQUE uq_chat_rooms_pair(pair_key)`, `KEY idx_chat_rooms_a(participant_a_id, last_message_at)`, `KEY idx_chat_rooms_b(participant_b_id, last_message_at)`, `KEY idx_chat_rooms_type(type, last_message_at)`.

### `messages` (append-only, hanya `created_at`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| chat_room_id | CHAR(36) NOT NULL FK→chat_rooms.id ON DELETE CASCADE | |
| sender_id | CHAR(36) NOT NULL FK→users.id | |
| type | ENUM('text','image','document','location','booking_reference') NOT NULL | |
| content | TEXT NULL | teks, atau object key lampiran (`private/chat/...`) |
| metadata | JSON NULL | `{lat,lng,label}` / `{booking_id}` / `{content_type,size_bytes}` |
| read_at | DATETIME(3) NULL | |
| created_at | DATETIME(3) | |

Index: `KEY idx_messages_room(chat_room_id, created_at)`. Tidak ada `client_message_id` di DB — `client_message_id` dari event WebSocket hanya di-echo di `message:ack`.

### `notifications` (append-only, hanya `created_at`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| user_id | CHAR(36) NOT NULL FK→users.id ON DELETE CASCADE | |
| type | ENUM('booking_confirmation','payment_success','payment_failure','schedule_reminder','tour_reminder','chat_message','document_reminder','visa_reminder','schedule_change','booking_cancelled','refund_update','account','announcement') NOT NULL | `account` dipakai untuk hasil verifikasi KYC guide dan payout terkirim; `announcement` (`000006`) untuk broadcast admin |
| title | VARCHAR(150) NOT NULL | |
| body | TEXT NOT NULL | |
| data | JSON NULL | deep-link (`booking_id`, `trip_id`, `chat_room_id`, …) |
| dedupe_key | VARCHAR(150) NULL | mencegah notifikasi job terkirim dua kali |
| read_at | DATETIME(3) NULL | |
| created_at | DATETIME(3) | |

Index: `KEY idx_notifications_user(user_id, read_at, created_at)`, `UNIQUE uq_notifications_dedupe(user_id, dedupe_key)`.

### `broadcasts` (`000006_admin_roles_broadcasts`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| created_by | CHAR(36) NOT NULL FK→users.id | admin pembuat |
| title | VARCHAR(100) NOT NULL | |
| body | VARCHAR(500) NOT NULL | |
| audience | JSON NOT NULL | `{ "roles": [...] }` atau `{ "segment", "country_id" \| "tour_schedule_id" \| "destination_id" }` |
| status | ENUM('queued','sending','sent','failed') NOT NULL DEFAULT 'queued' | dikirim job `broadcast-dispatch` |
| recipient_count | INT NOT NULL | perkiraan saat dibuat, diperbarui dengan jumlah final saat terkirim |
| sent_count | INT NOT NULL | progres pengiriman |
| error | VARCHAR(500) NULL | alasan `failed` |
| created_at, started_at, finished_at | DATETIME(3) | |

Index: `KEY idx_broadcasts_status(status, created_at)`, `KEY idx_broadcasts_created(created_at)`. Notifikasi per penerima memakai `dedupe_key = "broadcast:{id}"` sehingga pengiriman ulang tidak menggandakan notifikasi.

### `location_sessions`
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| booking_id | CHAR(36) NOT NULL FK→bookings.id | hanya booking `confirmed` |
| user_id | CHAR(36) NOT NULL FK→users.id | pihak yang membagikan lokasi (traveller atau guide); viewer = pihak lawan di booking |
| started_at | DATETIME(3) NOT NULL | |
| expires_at | DATETIME(3) NOT NULL | maks `started_at + 12 jam` dan maks `ends_at` tour + 1 jam |
| revoked_at | DATETIME(3) NULL | dihentikan user |
| created_at | DATETIME(3) | |

Index: `KEY idx_location_sessions_booking(booking_id, expires_at)`. Tabel ini hanya catatan consent. Posisi live **tidak** disimpan di MySQL — hanya posisi terakhir di Redis key `loc:{booking_id}:{user_id}` dengan TTL = sisa durasi sesi (tanpa riwayat jejak).

## 9. Sistem (`000001_core`)

### `system_settings`
| Kolom | Tipe | Keterangan |
|---|---|---|
| key | VARCHAR(100) PK | |
| value | JSON NOT NULL | |
| updated_by | CHAR(36) NULL | admin terakhir yang mengubah |
| updated_at | DATETIME(3) | tidak ada `created_at` |

Seed di migration:

| key | value awal |
|---|---|
| `commission_rate_default` | `10` |
| `refund_policy` | `{"tiers":[{"min_hours_before":168,"percent":100},{"min_hours_before":48,"percent":50},{"min_hours_before":0,"percent":0}]}` |
| `supported_currencies` | `["IDR","USD","SGD","MYR","PHP","THB","VND"]` — *Default/Rekomendasi*, pastikan setiap mata uang punya minimal satu `platform_bank_accounts` aktif |
| `booking_hold_hours` | `24` |

Tidak ada `location_sharing_max_hours` di tabel: batas 12 jam location sharing adalah konstanta kode.

### `idempotency_keys`
| Kolom | Tipe | Keterangan |
|---|---|---|
| user_id | CHAR(36) NOT NULL | bagian PK |
| scope | VARCHAR(64) NOT NULL | bagian PK; saat ini hanya `payment.proof` |
| key | VARCHAR(128) NOT NULL | bagian PK; header `Idempotency-Key` dari client |
| resource_id | CHAR(36) NULL | id resource yang dibuat (mis. `payments.id`) — request ulang dengan key sama mengembalikan resource ini |
| created_at | DATETIME(3) | |

Index: `PRIMARY KEY(user_id, scope, key)`. Tidak menyimpan response body. Dibersihkan job `idempotency-cleanup` (> 7 hari). Approve admin tidak memakai tabel ini; idempotensinya dari pengecekan status payment di dalam transaksi.

### `audit_logs` (append-only, hanya `created_at`)
| Kolom | Tipe | Keterangan |
|---|---|---|
| id | CHAR(36) PK | |
| actor_user_id | CHAR(36) NULL | NULL = sistem/job |
| action | VARCHAR(100) NOT NULL | misal `admin.change_role` |
| target_type | VARCHAR(50) NULL | |
| target_id | CHAR(36) NULL | |
| metadata | JSON NULL | before/after (tanpa data sensitif) |
| ip | VARCHAR(64) NULL | |
| request_id | VARCHAR(64) NULL | |
| created_at | DATETIME(3) | |

Index: `KEY idx_audit_logs_actor(actor_user_id, created_at)`, `KEY idx_audit_logs_action(action, created_at)`, `KEY idx_audit_logs_target(target_type, target_id)`.

## 10. Catatan desain khusus

- **Anti-overbooking:** `booked_count` dan `bookings.status` diupdate dalam **satu transaksi** dengan `SELECT ... FOR UPDATE` pada `tour_schedules` (lihat [07](07-business-rules-state-machines.md)).
- **Hapus akun (UU PDP):** baris `users` tidak di-hard-delete karena dirujuk booking/payment; PII ditimpa (`name='Pengguna Terhapus'`, `email=deleted+{id}@deleted.invalid`, phone/dob/foto/TOTP NULL, `password_hash=''`, `status=inactive`, `anonymized_at` diisi), data paspor & preferensi di `traveller_profiles` di-NULL-kan, dokumen traveller & KYC guide (beserta file R2) dihapus, bio/rekening guide di-NULL-kan, isi chat yang dikirim diganti `[pesan dihapus]`, komentar review di-NULL-kan, token direvoke. Ditolak bila masih ada booking aktif (`HAS_ACTIVE_BOOKINGS`) atau (guide) jadwal mendatang yang masih `published/full` (`HAS_UPCOMING_TOURS`).
- **Tabel yang dihapus dari versi sebelumnya:** `travel_plans` (diganti `trips` status `planning`), `crowd_snapshots` (diganti `crowd_patterns`), `data_export_requests` (ekspor sinkron, hapus akun langsung).
