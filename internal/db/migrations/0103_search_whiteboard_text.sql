-- A whiteboard's shapes' words are its document's text now (internal/search, sync), and
-- boards indexed before the change have none, with no commit after them to be seen by an
-- incremental sync. Every space is marked for a full sync, which the server starts at
-- once and every search continues; a document whose text_format is behind is read again
-- and indexed with its text, and the rest are skipped without a read. Its search_docs row
-- stays, and with it its embeddings, which are of the same version.

UPDATE search_spaces SET partial = 1;
