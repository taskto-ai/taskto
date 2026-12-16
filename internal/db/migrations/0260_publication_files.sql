ALTER TABLE publication_snapshots ADD COLUMN files BLOB CHECK (length(files) <= 12582912);
ALTER TABLE publication_snapshots ADD COLUMN assets TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(assets));
ALTER TABLE publication_snapshots ADD COLUMN folder TEXT NOT NULL DEFAULT '';
