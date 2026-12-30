CREATE TABLE server_branding (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    name TEXT NOT NULL,
    version TEXT NOT NULL,
    icon BLOB,
    favicon BLOB,
    CHECK ((version = '' AND icon IS NULL AND favicon IS NULL)
        OR (version <> '' AND icon IS NOT NULL AND favicon IS NOT NULL))
);

INSERT INTO server_branding (id, name, version) VALUES (1, 'taskto.ai', '');
