-- Where a membership came from. 'manual' is every row made by a person in the app; 'scim' is
-- reserved for rows a directory sync makes, which nothing writes yet (docs/scim.md).
ALTER TABLE memberships ADD COLUMN source TEXT NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'scim'));
ALTER TABLE space_members ADD COLUMN source TEXT NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'scim'));
