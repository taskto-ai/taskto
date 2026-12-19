-- A workspace's agent policy: a versioned list of what the workspace's admins deny its agents.
-- It only narrows. A workspace with no row has no policy, which allows everything, and a row's
-- empty lists and its default switches allow everything as well.
--
-- denied_classes holds tool classes; allowed_models is an allow-list where an empty list means
-- every model; denied_spaces holds objects of a shared space's id and generation, so a space that
-- later has a removed space's ID is never taken for it. version starts at 1 and goes up by one
-- with every change.
--
-- length() counts characters. allowed_models is at most 200 names of at most 256 UTF-16 code
-- units, and JSON writes a code unit as up to six characters (a less-than sign or a line
-- separator is \u003c or \u2028), so its longest value is 200 * (256 * 6 + 3) + 1 = 307801
-- characters. denied_spaces is at most 200 objects of an id and a generation.
CREATE TABLE agent_policies (
    workspace_id INTEGER PRIMARY KEY REFERENCES workspaces (id) ON DELETE CASCADE,
    version INTEGER NOT NULL CHECK (version >= 1),
    denied_classes TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(denied_classes) AND json_type(denied_classes) = 'array' AND length(denied_classes) <= 256),
    allowed_models TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_models) AND json_type(allowed_models) = 'array' AND length(allowed_models) <= 307801),
    deny_personal_providers INTEGER NOT NULL DEFAULT 0 CHECK (deny_personal_providers IN (0, 1)),
    deny_personal_cli_logins INTEGER NOT NULL DEFAULT 0 CHECK (deny_personal_cli_logins IN (0, 1)),
    allow_all TEXT NOT NULL DEFAULT 'owner_may' CHECK (allow_all IN ('owner_may', 'never')),
    denied_spaces TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(denied_spaces) AND json_type(denied_spaces) = 'array' AND length(denied_spaces) <= 16384),
    updated_by INTEGER REFERENCES users (id) ON DELETE SET NULL,
    updated_at TEXT NOT NULL CHECK (length(updated_at) = 24)
) STRICT;
