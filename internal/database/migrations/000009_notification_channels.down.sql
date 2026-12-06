DROP TABLE notification_deliveries;
UPDATE notifications SET implementation = 'Bazarr' WHERE implementation = 'ArrWebhook';
ALTER TABLE notifications DROP COLUMN on_manual_interaction_required;
ALTER TABLE notifications DROP COLUMN on_download_failure;
