CREATE TABLE app_gallery_bases (
    app_id INTEGER PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    source TEXT NOT NULL CHECK (length(source) = 64),
    sequence INTEGER NOT NULL CHECK (sequence > 0),
    template TEXT NOT NULL,
    sha256 TEXT NOT NULL CHECK (length(sha256) = 64)
) STRICT;
