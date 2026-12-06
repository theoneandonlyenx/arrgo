DELETE FROM settings WHERE key = 'movie_availability_delay_days';
ALTER TABLE movies DROP COLUMN physical_release_at;
ALTER TABLE movies DROP COLUMN digital_release_at;
ALTER TABLE movies DROP COLUMN in_cinemas_at;
ALTER TABLE movies DROP COLUMN minimum_availability;
