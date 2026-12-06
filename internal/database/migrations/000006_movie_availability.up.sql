ALTER TABLE movies ADD COLUMN minimum_availability TEXT NOT NULL DEFAULT 'released';
ALTER TABLE movies ADD COLUMN in_cinemas_at TEXT;
ALTER TABLE movies ADD COLUMN digital_release_at TEXT;
ALTER TABLE movies ADD COLUMN physical_release_at TEXT;
INSERT OR IGNORE INTO settings (key, value) VALUES ('movie_availability_delay_days', '0');
