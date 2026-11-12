-- Core: countries, users, auth, settings, audit.

CREATE TABLE countries (
    id                  CHAR(36)     NOT NULL PRIMARY KEY,
    name                VARCHAR(100) NOT NULL,
    official_name       VARCHAR(200) NULL,
    iso_code            CHAR(3)      NOT NULL,
    iso2                CHAR(2)      NOT NULL,
    flag_url            VARCHAR(512) NULL,
    flag_emoji          VARCHAR(16)  NULL,
    calling_code        VARCHAR(16)  NULL,
    languages           JSON         NULL,
    currency            VARCHAR(3)   NULL,
    timezone            VARCHAR(64)  NULL,
    climate_info        TEXT         NULL,
    culture_notes       TEXT         NULL,
    transportation_info TEXT         NULL,
    local_regulations   TEXT         NULL,
    safety_info         TEXT         NULL,
    emergency_numbers   JSON         NULL,
    created_at          DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at          DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    deleted_at          DATETIME(3)  NULL,
    UNIQUE KEY uq_countries_iso_code (iso_code),
    UNIQUE KEY uq_countries_iso2 (iso2),
    KEY idx_countries_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE users (
    id                    CHAR(36)     NOT NULL PRIMARY KEY,
    email                 VARCHAR(255) NOT NULL,
    phone_number          VARCHAR(32)  NULL,
    password_hash         VARCHAR(255) NOT NULL,
    role                  ENUM('traveller','tour_guide','admin') NOT NULL,
    status                ENUM('active','inactive','suspended') NOT NULL DEFAULT 'active',
    name                  VARCHAR(255) NOT NULL,
    profile_photo_key     VARCHAR(512) NULL,
    country_of_origin_id  CHAR(36)     NULL,
    date_of_birth         DATE         NULL,
    preferred_language    VARCHAR(10)  NOT NULL DEFAULT 'id',
    email_verified_at     DATETIME(3)  NULL,
    totp_secret_encrypted VARBINARY(512) NULL,
    totp_enabled_at       DATETIME(3)  NULL,
    last_login_at         DATETIME(3)  NULL,
    anonymized_at         DATETIME(3)  NULL,
    created_at            DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at            DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    deleted_at            DATETIME(3)  NULL,
    UNIQUE KEY uq_users_email (email),
    UNIQUE KEY uq_users_phone (phone_number),
    KEY idx_users_role_status (role, status),
    CONSTRAINT fk_users_country FOREIGN KEY (country_of_origin_id) REFERENCES countries(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE refresh_tokens (
    id          CHAR(36)    NOT NULL PRIMARY KEY,
    user_id     CHAR(36)    NOT NULL,
    family_id   CHAR(36)    NOT NULL,
    token_hash  CHAR(64)    NOT NULL,
    expires_at  DATETIME(3) NOT NULL,
    revoked_at  DATETIME(3) NULL,
    user_agent  VARCHAR(255) NULL,
    ip          VARCHAR(64) NULL,
    created_at  DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    UNIQUE KEY uq_refresh_tokens_hash (token_hash),
    KEY idx_refresh_tokens_user (user_id),
    KEY idx_refresh_tokens_family (family_id),
    CONSTRAINT fk_refresh_tokens_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE email_otps (
    id          CHAR(36)    NOT NULL PRIMARY KEY,
    user_id     CHAR(36)    NOT NULL,
    purpose     ENUM('verify_email','reset_password') NOT NULL,
    code_hash   CHAR(64)    NOT NULL,
    attempts    TINYINT UNSIGNED NOT NULL DEFAULT 0,
    expires_at  DATETIME(3) NOT NULL,
    consumed_at DATETIME(3) NULL,
    created_at  DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    KEY idx_email_otps_user_purpose (user_id, purpose, created_at),
    CONSTRAINT fk_email_otps_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE fcm_tokens (
    id           CHAR(36)     NOT NULL PRIMARY KEY,
    user_id      CHAR(36)     NOT NULL,
    token_hash   CHAR(64)     NOT NULL,
    device_token VARCHAR(1024) NOT NULL,
    platform     ENUM('android','ios','web') NOT NULL,
    last_seen_at DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    created_at   DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    UNIQUE KEY uq_fcm_tokens_hash (token_hash),
    KEY idx_fcm_tokens_user (user_id),
    CONSTRAINT fk_fcm_tokens_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE system_settings (
    `key`      VARCHAR(100) NOT NULL PRIMARY KEY,
    value      JSON         NOT NULL,
    updated_by CHAR(36)     NULL,
    updated_at DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE audit_logs (
    id            CHAR(36)     NOT NULL PRIMARY KEY,
    actor_user_id CHAR(36)     NULL,
    action        VARCHAR(100) NOT NULL,
    target_type   VARCHAR(50)  NULL,
    target_id     CHAR(36)     NULL,
    metadata      JSON         NULL,
    ip            VARCHAR(64)  NULL,
    request_id    VARCHAR(64)  NULL,
    created_at    DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    KEY idx_audit_logs_actor (actor_user_id, created_at),
    KEY idx_audit_logs_action (action, created_at),
    KEY idx_audit_logs_target (target_type, target_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE idempotency_keys (
    user_id     CHAR(36)     NOT NULL,
    scope       VARCHAR(64)  NOT NULL,
    `key`       VARCHAR(128) NOT NULL,
    resource_id CHAR(36)     NULL,
    created_at  DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    PRIMARY KEY (user_id, scope, `key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

INSERT INTO system_settings (`key`, value) VALUES
    ('commission_rate_default', '10'),
    ('refund_policy', '{"tiers":[{"min_hours_before":168,"percent":100},{"min_hours_before":48,"percent":50},{"min_hours_before":0,"percent":0}]}'),
    ('supported_currencies', '["IDR","USD","SGD","MYR","PHP","THB","VND"]'),
    ('booking_hold_hours', '24');
