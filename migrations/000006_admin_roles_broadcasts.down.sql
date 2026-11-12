DROP TABLE IF EXISTS broadcasts;
DELETE FROM notifications WHERE type = 'announcement';
ALTER TABLE notifications
    MODIFY COLUMN type ENUM('booking_confirmation','payment_success','payment_failure','schedule_reminder','tour_reminder','chat_message','document_reminder','visa_reminder','schedule_change','booking_cancelled','refund_update','account') NOT NULL;
ALTER TABLE users DROP COLUMN admin_roles;
