ALTER TABLE desks ADD COLUMN color TEXT NOT NULL DEFAULT '' CHECK (color IN ('', 'blue', 'green', 'orange', 'red'));

CREATE TABLE desk_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    desk_id INTEGER NOT NULL REFERENCES desks(id) ON DELETE CASCADE,
    space_id INTEGER REFERENCES spaces(id) ON DELETE CASCADE,
    folder TEXT NOT NULL DEFAULT '',
    app_id INTEGER REFERENCES apps(id) ON DELETE CASCADE,
    conversation_id INTEGER REFERENCES conversations(id) ON DELETE CASCADE,
    CHECK ((space_id IS NULL AND conversation_id IS NOT NULL AND app_id IS NULL AND folder = '')
        OR (space_id IS NOT NULL AND conversation_id IS NULL AND ((app_id IS NULL) = (folder <> ''))))
) STRICT;

CREATE UNIQUE INDEX desk_item_unique ON desk_items(desk_id, ifnull(space_id,0), folder, ifnull(app_id,0), ifnull(conversation_id,0));
CREATE INDEX desk_items_space ON desk_items(space_id);
CREATE INDEX desk_items_app ON desk_items(app_id);
CREATE INDEX desk_items_conversation ON desk_items(conversation_id);
