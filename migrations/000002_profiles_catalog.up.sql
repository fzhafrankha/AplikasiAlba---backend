-- Profiles, guide KYC, destinations, tourist places, crowd patterns, visa.

CREATE TABLE traveller_profiles (
    id                        CHAR(36)    NOT NULL PRIMARY KEY,
    user_id                   CHAR(36)    NOT NULL,
    travel_preferences        JSON        NULL,
    passport_number_encrypted VARBINARY(512) NULL,
    passport_expiration_date  DATE        NULL,
    passport_country_id       CHAR(36)    NULL,
    created_at                DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at                DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uq_traveller_profiles_user (user_id),
    CONSTRAINT fk_traveller_profiles_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    CONSTRAINT fk_traveller_profiles_passport_country FOREIGN KEY (passport_country_id) REFERENCES countries(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE tourguide_profiles (
    id                     CHAR(36)      NOT NULL PRIMARY KEY,
    user_id                CHAR(36)      NOT NULL,
    bio                    TEXT          NULL,
    experience_years       SMALLINT UNSIGNED NULL,
    languages              JSON          NULL,
    certifications         JSON          NULL,
    base_price_per_day     DECIMAL(14,2) NULL,
    currency               VARCHAR(3)    NOT NULL DEFAULT 'IDR',
    rating_avg             DECIMAL(3,2)  NOT NULL DEFAULT 0,
    rating_count           INT UNSIGNED  NOT NULL DEFAULT 0,
    commission_rate        DECIMAL(5,2)  NULL,
    bank_account_encrypted VARBINARY(1024) NULL,
    verification_status    ENUM('unsubmitted','pending','verified','rejected') NOT NULL DEFAULT 'unsubmitted',
    verification_note      VARCHAR(500)  NULL,
    verified_at            DATETIME(3)   NULL,
    verified_by            CHAR(36)      NULL,
    created_at             DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at             DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uq_tourguide_profiles_user (user_id),
    KEY idx_tourguide_profiles_verification (verification_status),
    CONSTRAINT fk_tourguide_profiles_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE tourguide_verification_documents (
    id           CHAR(36)     NOT NULL PRIMARY KEY,
    tourguide_id CHAR(36)     NOT NULL,
    type         ENUM('id_card','certificate','other') NOT NULL,
    file_key     VARCHAR(512) NOT NULL,
    content_type VARCHAR(100) NULL,
    created_at   DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    deleted_at   DATETIME(3)  NULL,
    KEY idx_tg_verif_docs_guide (tourguide_id),
    CONSTRAINT fk_tg_verif_docs_guide FOREIGN KEY (tourguide_id) REFERENCES tourguide_profiles(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE destinations (
    id               CHAR(36)      NOT NULL PRIMARY KEY,
    country_id       CHAR(36)      NOT NULL,
    name             VARCHAR(100)  NOT NULL,
    description      TEXT          NULL,
    weather_info     JSON          NULL,
    transportation_info TEXT       NULL,
    photo_url        VARCHAR(512)  NULL,
    latitude         DECIMAL(10,7) NULL,
    longitude        DECIMAL(10,7) NULL,
    tags             JSON          NULL,
    popularity_score INT           NOT NULL DEFAULT 0,
    created_at       DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at       DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    deleted_at       DATETIME(3)   NULL,
    KEY idx_destinations_country (country_id),
    KEY idx_destinations_name (name),
    CONSTRAINT fk_destinations_country FOREIGN KEY (country_id) REFERENCES countries(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE tourist_places (
    id                CHAR(36)      NOT NULL PRIMARY KEY,
    destination_id    CHAR(36)      NOT NULL,
    name              VARCHAR(150)  NOT NULL,
    category          VARCHAR(50)   NULL,
    description       TEXT          NULL,
    photos            JSON          NULL,
    address           VARCHAR(255)  NULL,
    latitude          DECIMAL(10,7) NULL,
    longitude         DECIMAL(10,7) NULL,
    opening_hours     JSON          NULL,
    rating            DECIMAL(3,2)  NULL,
    website           VARCHAR(512)  NULL,
    contact_phone     VARCHAR(50)   NULL,
    estimated_cost    DECIMAL(14,2) NULL,
    cost_currency     VARCHAR(3)    NULL,
    google_place_id   VARCHAR(255)  NULL,
    crowd_data_source ENUM('actual','estimated','unavailable') NOT NULL DEFAULT 'unavailable',
    created_at        DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at        DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    deleted_at        DATETIME(3)   NULL,
    KEY idx_tourist_places_destination (destination_id, category),
    KEY idx_tourist_places_name (name),
    CONSTRAINT fk_tourist_places_destination FOREIGN KEY (destination_id) REFERENCES destinations(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- Admin-entered typical busyness. level is 0-100. Always surfaced with label "estimated".
CREATE TABLE crowd_patterns (
    id               CHAR(36)         NOT NULL PRIMARY KEY,
    tourist_place_id CHAR(36)         NOT NULL,
    day_of_week      TINYINT UNSIGNED NOT NULL,
    hour             TINYINT UNSIGNED NOT NULL,
    level            TINYINT UNSIGNED NOT NULL,
    created_at       DATETIME(3)      NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at       DATETIME(3)      NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uq_crowd_patterns_slot (tourist_place_id, day_of_week, hour),
    CONSTRAINT fk_crowd_patterns_place FOREIGN KEY (tourist_place_id) REFERENCES tourist_places(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE visa_requirements (
    id                          CHAR(36)     NOT NULL PRIMARY KEY,
    destination_country_id      CHAR(36)     NOT NULL,
    nationality_country_id      CHAR(36)     NOT NULL,
    travel_purpose              VARCHAR(30)  NOT NULL DEFAULT 'tourism',
    visa_required               BOOLEAN      NOT NULL,
    visa_type                   VARCHAR(50)  NULL,
    max_stay_days               SMALLINT UNSIGNED NULL,
    required_documents          JSON         NULL,
    application_process         TEXT         NULL,
    fees                        VARCHAR(100) NULL,
    min_passport_validity_months TINYINT UNSIGNED NULL,
    official_source_url         VARCHAR(512) NOT NULL,
    last_verified_at            DATE         NOT NULL,
    managed_by_admin_id         CHAR(36)     NULL,
    created_at                  DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at                  DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uq_visa_requirements_pair (destination_country_id, nationality_country_id, travel_purpose),
    CONSTRAINT fk_visa_dest FOREIGN KEY (destination_country_id) REFERENCES countries(id),
    CONSTRAINT fk_visa_nat FOREIGN KEY (nationality_country_id) REFERENCES countries(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
