DELETE FROM email_otps WHERE purpose IN ('mfa_login','mfa_email_setup');

ALTER TABLE email_otps
    MODIFY purpose ENUM('verify_email','reset_password') NOT NULL;

ALTER TABLE users
    DROP COLUMN mfa_email_verified_at,
    DROP COLUMN mfa_email;
