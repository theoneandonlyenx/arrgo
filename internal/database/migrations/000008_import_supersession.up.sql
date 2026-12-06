-- A committed upgrade tombstones the previous import (removed_at) and records
-- the library file left to delete; superseded_cleaned_at marks that durable
-- cleanup as done.
ALTER TABLE fulfillment_imported_media_files ADD COLUMN superseded_path TEXT;
ALTER TABLE fulfillment_imported_media_files ADD COLUMN superseded_cleaned_at TEXT;
