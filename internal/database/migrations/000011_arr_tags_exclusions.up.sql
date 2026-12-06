-- Tags and import-list exclusions shared by the Radarr- and Sonarr-compatible APIs.
CREATE TABLE arr_tags (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    label TEXT NOT NULL UNIQUE COLLATE NOCASE
);

CREATE TABLE arr_movie_tags (
    movie_id INTEGER NOT NULL REFERENCES movies(id) ON DELETE CASCADE,
    tag_id INTEGER NOT NULL REFERENCES arr_tags(id) ON DELETE CASCADE,
    PRIMARY KEY (movie_id, tag_id)
);

CREATE TABLE arr_show_tags (
    show_id INTEGER NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
    tag_id INTEGER NOT NULL REFERENCES arr_tags(id) ON DELETE CASCADE,
    PRIMARY KEY (show_id, tag_id)
);

CREATE TABLE IF NOT EXISTS import_exclusions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    media_type TEXT NOT NULL CHECK (media_type IN ('movie', 'show')),
    tmdb_id INTEGER NOT NULL DEFAULT 0,
    tvdb_id INTEGER NOT NULL DEFAULT 0,
    title TEXT NOT NULL DEFAULT '',
    year INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    UNIQUE (media_type, tmdb_id, tvdb_id)
);
