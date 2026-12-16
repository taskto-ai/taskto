CREATE TABLE installed_releases (
    id INTEGER PRIMARY KEY,
    version TEXT NOT NULL UNIQUE,
    highlights TEXT NOT NULL
) STRICT;

CREATE TABLE dismissed_releases (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    version TEXT NOT NULL REFERENCES installed_releases(version) ON DELETE CASCADE,
    PRIMARY KEY (user_id, version)
) STRICT;
