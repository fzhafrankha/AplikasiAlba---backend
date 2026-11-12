-- Documents, notifications, AI conversations, chat, location sharing.

CREATE TABLE documents (
    id                 CHAR(36)     NOT NULL PRIMARY KEY,
    traveller_id       CHAR(36)     NOT NULL,
    trip_id            CHAR(36)     NULL,
    type               ENUM('passport','visa','flight_ticket','hotel_booking','travel_insurance','identity_card','photo','bank_statement','other') NOT NULL,
    file_key           VARCHAR(512) NOT NULL,
    content_type       VARCHAR(100) NULL,
    status             ENUM('uploaded','verified','rejected') NOT NULL DEFAULT 'uploaded',
    verified_by        ENUM('traveller','admin') NULL,
    verified_at        DATETIME(3)  NULL,
    rejection_reason   VARCHAR(255) NULL,
    ocr_extracted_data JSON         NULL,
    ocr_confidence     DECIMAL(4,3) NULL,
    ocr_analyzed_at    DATETIME(3)  NULL,
    created_at         DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at         DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    deleted_at         DATETIME(3)  NULL,
    KEY idx_documents_owner (traveller_id, type),
    KEY idx_documents_trip (trip_id),
    CONSTRAINT fk_documents_traveller FOREIGN KEY (traveller_id) REFERENCES users(id),
    CONSTRAINT fk_documents_trip FOREIGN KEY (trip_id) REFERENCES trips(id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE notifications (
    id         CHAR(36)     NOT NULL PRIMARY KEY,
    user_id    CHAR(36)     NOT NULL,
    type       ENUM('booking_confirmation','payment_success','payment_failure','schedule_reminder','tour_reminder','chat_message','document_reminder','visa_reminder','schedule_change','booking_cancelled','refund_update','account') NOT NULL,
    title      VARCHAR(150) NOT NULL,
    body       TEXT         NOT NULL,
    data       JSON         NULL,
    dedupe_key VARCHAR(150) NULL,
    read_at    DATETIME(3)  NULL,
    created_at DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    KEY idx_notifications_user (user_id, read_at, created_at),
    UNIQUE KEY uq_notifications_dedupe (user_id, dedupe_key),
    CONSTRAINT fk_notifications_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE ai_conversations (
    id         CHAR(36)     NOT NULL PRIMARY KEY,
    user_id    CHAR(36)     NOT NULL,
    trip_id    CHAR(36)     NULL,
    title      VARCHAR(150) NULL,
    created_at DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    KEY idx_ai_conversations_user (user_id, updated_at),
    CONSTRAINT fk_ai_conversations_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    CONSTRAINT fk_ai_conversations_trip FOREIGN KEY (trip_id) REFERENCES trips(id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE ai_messages (
    id              CHAR(36)    NOT NULL PRIMARY KEY,
    conversation_id CHAR(36)    NOT NULL,
    role            ENUM('user','assistant') NOT NULL,
    content         MEDIUMTEXT  NOT NULL,
    input_tokens    INT UNSIGNED NULL,
    output_tokens   INT UNSIGNED NULL,
    created_at      DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    KEY idx_ai_messages_conversation (conversation_id, created_at),
    CONSTRAINT fk_ai_messages_conversation FOREIGN KEY (conversation_id) REFERENCES ai_conversations(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- For *_admin rooms participant_b_id is NULL: the room belongs to the shared admin support queue.
CREATE TABLE chat_rooms (
    id                CHAR(36)    NOT NULL PRIMARY KEY,
    type              ENUM('traveller_guide','traveller_admin','guide_admin') NOT NULL,
    participant_a_id  CHAR(36)    NOT NULL,
    participant_b_id  CHAR(36)    NULL,
    pair_key          VARCHAR(100) NOT NULL,
    booking_id        CHAR(36)    NULL,
    subject           VARCHAR(150) NULL,
    assigned_admin_id CHAR(36)    NULL,
    last_message_at   DATETIME(3) NULL,
    last_sender_id    CHAR(36)    NULL,
    created_at        DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    UNIQUE KEY uq_chat_rooms_pair (pair_key),
    KEY idx_chat_rooms_a (participant_a_id, last_message_at),
    KEY idx_chat_rooms_b (participant_b_id, last_message_at),
    KEY idx_chat_rooms_type (type, last_message_at),
    CONSTRAINT fk_chat_rooms_a FOREIGN KEY (participant_a_id) REFERENCES users(id),
    CONSTRAINT fk_chat_rooms_b FOREIGN KEY (participant_b_id) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE messages (
    id           CHAR(36)    NOT NULL PRIMARY KEY,
    chat_room_id CHAR(36)    NOT NULL,
    sender_id    CHAR(36)    NOT NULL,
    type         ENUM('text','image','document','location','booking_reference') NOT NULL,
    content      TEXT        NULL,
    metadata     JSON        NULL,
    read_at      DATETIME(3) NULL,
    created_at   DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    KEY idx_messages_room (chat_room_id, created_at),
    CONSTRAINT fk_messages_room FOREIGN KEY (chat_room_id) REFERENCES chat_rooms(id) ON DELETE CASCADE,
    CONSTRAINT fk_messages_sender FOREIGN KEY (sender_id) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- Consent record for live location sharing; the position itself lives only in Redis with TTL.
CREATE TABLE location_sessions (
    id         CHAR(36)    NOT NULL PRIMARY KEY,
    booking_id CHAR(36)    NOT NULL,
    user_id    CHAR(36)    NOT NULL,
    started_at DATETIME(3) NOT NULL,
    expires_at DATETIME(3) NOT NULL,
    revoked_at DATETIME(3) NULL,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    KEY idx_location_sessions_booking (booking_id, expires_at),
    CONSTRAINT fk_location_sessions_booking FOREIGN KEY (booking_id) REFERENCES bookings(id),
    CONSTRAINT fk_location_sessions_user FOREIGN KEY (user_id) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
