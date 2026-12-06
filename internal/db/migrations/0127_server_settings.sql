-- Server settings an operator saves on the settings screen. A host's flag, environment
-- variable or config file always wins over a row here, so a row only applies while nothing
-- pins its setting. A plain setting keeps its text in value; a secret keeps only sealed, the
-- value sealed with the server key and bound to its name, and is never read back out.
CREATE TABLE server_settings (
    name TEXT NOT NULL PRIMARY KEY CHECK (
        typeof(name) = 'text'
        AND instr(CAST(name AS BLOB), x'00') = 0
        AND length(name) BETWEEN 2 AND 40
        AND name GLOB '[a-z]*'
        AND name NOT GLOB '*[^a-z0-9_]*'
    ),
    value TEXT CHECK (
        value IS NULL
        OR (length(CAST(value AS BLOB)) <= 4096 AND instr(CAST(value AS BLOB), x'00') = 0)
    ),
    sealed BLOB CHECK (sealed IS NULL OR (typeof(sealed) = 'blob' AND length(sealed) BETWEEN 1 AND 8192)),
    updated_by INTEGER,
    updated_at TEXT NOT NULL,
    CHECK ((value IS NULL) <> (sealed IS NULL))
);
