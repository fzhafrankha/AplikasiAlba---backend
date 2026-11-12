-- Admin sub-roles (super_admin, finance, support, content, ops) and admin broadcast notifications.
ALTER TABLE users
    ADD COLUMN admin_roles SET('super_admin','finance','support','content','ops') NULL AFTER role;

-- Existing admins keep full access.
UPDATE users SET admin_roles = 'super_admin' WHERE role = 'admin';

ALTER TABLE notifications
    MODIFY COLUMN type ENUM('booking_confirmation','payment_success','payment_failure','schedule_reminder','tour_reminder','chat_message','document_reminder','visa_reminder','schedule_change','booking_cancelled','refund_update','account','announcement') NOT NULL;

CREATE TABLE broadcasts (
    id              CHAR(36)     NOT NULL PRIMARY KEY,
    created_by      CHAR(36)     NOT NULL,
    title           VARCHAR(100) NOT NULL,
    body            VARCHAR(500) NOT NULL,
    audience        JSON         NOT NULL,
    status          ENUM('queued','sending','sent','failed') NOT NULL DEFAULT 'queued',
    recipient_count INT          NOT NULL DEFAULT 0,
    sent_count      INT          NOT NULL DEFAULT 0,
    error           VARCHAR(500) NULL,
    created_at      DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    started_at      DATETIME(3)  NULL,
    finished_at     DATETIME(3)  NULL,
    KEY idx_broadcasts_status (status, created_at),
    KEY idx_broadcasts_created (created_at),
    CONSTRAINT fk_broadcasts_creator FOREIGN KEY (created_by) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
