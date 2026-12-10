-- Backup second factor for admins: a second email address, proven with a code.
ALTER TABLE users
    ADD COLUMN mfa_email VARCHAR(255) NULL,
    ADD COLUMN mfa_email_verified_at DATETIME(3) NULL;

ALTER TABLE email_otps
    MODIFY purpose ENUM('verify_email','reset_password','mfa_login','mfa_email_setup') NOT NULL;
