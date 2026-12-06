ALTER TABLE indexer_configurations ADD COLUMN source TEXT NOT NULL DEFAULT '';
ALTER TABLE indexer_configurations ADD COLUMN arr_app TEXT NOT NULL DEFAULT '';
ALTER TABLE indexer_configurations ADD COLUMN arr_resource TEXT NOT NULL DEFAULT '{}';
