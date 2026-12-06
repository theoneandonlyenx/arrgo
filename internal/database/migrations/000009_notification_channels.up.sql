ALTER TABLE notifications ADD COLUMN on_download_failure BOOLEAN NOT NULL DEFAULT 0;
ALTER TABLE notifications ADD COLUMN on_manual_interaction_required BOOLEAN NOT NULL DEFAULT 0;
-- The old "Bazarr" channel always sent Radarr-shaped webhooks; it is now the
-- general Radarr/Sonarr webhook channel.
UPDATE notifications SET implementation = 'ArrWebhook' WHERE implementation = 'Bazarr';
CREATE TABLE notification_deliveries (
    dedup_key TEXT PRIMARY KEY,
    created_at DATETIME NOT NULL
);
