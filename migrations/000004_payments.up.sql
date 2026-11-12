-- Manual bank-transfer payments (proof upload + admin review), manual refunds, guide earnings
-- ledger and manual payouts.

-- Accounts travellers transfer to. Managed by admins; one or more per currency.
CREATE TABLE platform_bank_accounts (
    id             CHAR(36)     NOT NULL PRIMARY KEY,
    bank_name      VARCHAR(100) NOT NULL,
    account_number VARCHAR(50)  NOT NULL,
    account_holder VARCHAR(150) NOT NULL,
    currency       VARCHAR(3)   NOT NULL,
    swift_code     VARCHAR(20)  NULL,
    notes          VARCHAR(255) NULL,
    is_active      BOOLEAN      NOT NULL DEFAULT TRUE,
    display_order  SMALLINT     NOT NULL DEFAULT 0,
    created_at     DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at     DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    KEY idx_platform_bank_accounts_currency (currency, is_active, display_order)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- One row per submitted transfer proof. submitted -> paid (approved) | rejected.
CREATE TABLE payments (
    id                 CHAR(36)      NOT NULL PRIMARY KEY,
    booking_id         CHAR(36)      NOT NULL,
    provider           VARCHAR(20)   NOT NULL DEFAULT 'manual_transfer',
    bank_account_id    CHAR(36)      NOT NULL,
    amount             DECIMAL(14,2) NOT NULL,
    currency           VARCHAR(3)    NOT NULL,
    transferred_amount DECIMAL(14,2) NOT NULL,
    sender_name        VARCHAR(150)  NOT NULL,
    sender_bank        VARCHAR(100)  NOT NULL,
    transfer_date      DATE          NOT NULL,
    proof_file_key     VARCHAR(512)  NOT NULL,
    commission_rate    DECIMAL(5,2)  NOT NULL DEFAULT 0,
    commission_amount  DECIMAL(14,2) NOT NULL DEFAULT 0,
    payout_amount      DECIMAL(14,2) NOT NULL DEFAULT 0,
    refunded_amount    DECIMAL(14,2) NOT NULL DEFAULT 0,
    status             ENUM('submitted','paid','rejected','refunded','partially_refunded') NOT NULL DEFAULT 'submitted',
    submitted_at       DATETIME(3)   NOT NULL,
    reviewed_by        CHAR(36)      NULL,
    reviewed_at        DATETIME(3)   NULL,
    review_note        VARCHAR(500)  NULL,
    paid_at            DATETIME(3)   NULL,
    created_at         DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at         DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    KEY idx_payments_booking (booking_id),
    KEY idx_payments_status (status, submitted_at),
    CONSTRAINT fk_payments_booking FOREIGN KEY (booking_id) REFERENCES bookings(id),
    CONSTRAINT fk_payments_bank_account FOREIGN KEY (bank_account_id) REFERENCES platform_bank_accounts(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- Refunds are transferred by an admin to the account the traveller provided (stored encrypted).
CREATE TABLE refunds (
    id                            CHAR(36)      NOT NULL PRIMARY KEY,
    payment_id                    CHAR(36)      NOT NULL,
    booking_id                    CHAR(36)      NOT NULL,
    amount                        DECIMAL(14,2) NOT NULL,
    currency                      VARCHAR(3)    NOT NULL,
    percent                       DECIMAL(5,2)  NOT NULL,
    policy_tier                   VARCHAR(50)   NOT NULL,
    reason                        VARCHAR(255)  NULL,
    initiated_by_user_id          CHAR(36)      NULL,
    destination_account_encrypted VARBINARY(1024) NULL,
    status                        ENUM('pending','completed','cancelled') NOT NULL DEFAULT 'pending',
    reference                     VARCHAR(100)  NULL,
    proof_file_key                VARCHAR(512)  NULL,
    completed_by                  CHAR(36)      NULL,
    completed_at                  DATETIME(3)   NULL,
    created_at                    DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at                    DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    KEY idx_refunds_payment (payment_id),
    KEY idx_refunds_status (status, created_at),
    CONSTRAINT fk_refunds_payment FOREIGN KEY (payment_id) REFERENCES payments(id),
    CONSTRAINT fk_refunds_booking FOREIGN KEY (booking_id) REFERENCES bookings(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE payouts (
    id           CHAR(36)      NOT NULL PRIMARY KEY,
    tourguide_id CHAR(36)      NOT NULL,
    amount       DECIMAL(14,2) NOT NULL,
    currency     VARCHAR(3)    NOT NULL,
    status       ENUM('pending','paid','cancelled') NOT NULL DEFAULT 'pending',
    reference    VARCHAR(100)  NULL,
    note         VARCHAR(500)  NULL,
    created_by   CHAR(36)      NOT NULL,
    paid_at      DATETIME(3)   NULL,
    created_at   DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at   DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    KEY idx_payouts_guide (tourguide_id, status),
    CONSTRAINT fk_payouts_guide FOREIGN KEY (tourguide_id) REFERENCES tourguide_profiles(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- pending: paid but tour not done; available: tour completed; paid_out: included in a payout;
-- reversed: fully refunded before payout.
CREATE TABLE guide_earnings (
    id                CHAR(36)      NOT NULL PRIMARY KEY,
    tourguide_id      CHAR(36)      NOT NULL,
    booking_id        CHAR(36)      NOT NULL,
    payment_id        CHAR(36)      NOT NULL,
    gross_amount      DECIMAL(14,2) NOT NULL,
    commission_amount DECIMAL(14,2) NOT NULL,
    net_amount        DECIMAL(14,2) NOT NULL,
    currency          VARCHAR(3)    NOT NULL,
    status            ENUM('pending','available','paid_out','reversed') NOT NULL DEFAULT 'pending',
    available_at      DATETIME(3)   NULL,
    payout_id         CHAR(36)      NULL,
    created_at        DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at        DATETIME(3)   NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uq_guide_earnings_booking (booking_id),
    KEY idx_guide_earnings_guide (tourguide_id, status, currency),
    CONSTRAINT fk_guide_earnings_guide FOREIGN KEY (tourguide_id) REFERENCES tourguide_profiles(id),
    CONSTRAINT fk_guide_earnings_booking FOREIGN KEY (booking_id) REFERENCES bookings(id),
    CONSTRAINT fk_guide_earnings_payment FOREIGN KEY (payment_id) REFERENCES payments(id),
    CONSTRAINT fk_guide_earnings_payout FOREIGN KEY (payout_id) REFERENCES payouts(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
