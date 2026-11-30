CREATE TABLE gallery_refresh (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    attempted_at TEXT NOT NULL,
    error_code TEXT CHECK (error_code IS NULL OR error_code IN (
        'gallery_unreachable', 'gallery_signature_invalid', 'gallery_catalog_invalid',
        'gallery_rollback', 'gallery_expired', 'gallery_app_invalid'))
) STRICT;
