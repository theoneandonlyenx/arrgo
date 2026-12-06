ALTER TABLE qbittorrent_connection ADD COLUMN client_type TEXT NOT NULL DEFAULT 'qbittorrent'
    CHECK (client_type IN ('qbittorrent', 'transmission', 'deluge'));
ALTER TABLE qbittorrent_connection ADD COLUMN username TEXT NOT NULL DEFAULT '';
CREATE TABLE remote_path_mappings (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    host TEXT NOT NULL,
    remote_path TEXT NOT NULL,
    local_path TEXT NOT NULL,
    UNIQUE (host, remote_path)
);
