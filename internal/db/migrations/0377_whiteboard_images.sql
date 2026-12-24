-- The images of whiteboards (docs/whiteboard.md): each a file of its board's space, in
-- .taskto/whiteboard-images/, which the board's document names by id. An id means something only
-- in its space.
CREATE TABLE whiteboard_images (
    space_id     INTEGER NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    generation   INTEGER NOT NULL,
    id           TEXT NOT NULL CHECK (length(id) = 32 AND id NOT GLOB '*[^0-9a-f]*'),
    state        TEXT NOT NULL CHECK (state IN ('writing', 'ready', 'removing')),
    content_type TEXT NOT NULL CHECK (content_type IN ('image/png', 'image/jpeg', 'image/webp', 'image/gif')),
    size         INTEGER NOT NULL CHECK (size > 0),
    width        INTEGER NOT NULL CHECK (width > 0),
    height       INTEGER NOT NULL CHECK (height > 0),
    sha256       TEXT NOT NULL CHECK (length(sha256) = 64),
    created_at   TEXT NOT NULL,
    PRIMARY KEY (space_id, id)
) STRICT, WITHOUT ROWID;

-- Which boards an image belongs to, by the path of the document: a board can show, and serve,
-- only its own. kept is set when a version of that document with the image is committed: the
-- version can be restored from history, so the image stays. It is cleared only when the old
-- versions of that document are taken out of history. A move adds the new path and leaves the
-- old one, whose history still has the image.
CREATE TABLE whiteboard_image_links (
    space_id INTEGER NOT NULL,
    path     TEXT NOT NULL,
    image_id TEXT NOT NULL,
    kept     INTEGER NOT NULL DEFAULT 0 CHECK (kept IN (0, 1)),
    PRIMARY KEY (space_id, path, image_id),
    FOREIGN KEY (space_id, image_id) REFERENCES whiteboard_images (space_id, id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

CREATE INDEX whiteboard_image_links_image ON whiteboard_image_links (space_id, image_id);
