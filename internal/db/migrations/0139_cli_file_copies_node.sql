-- Where a CLI conversation's working folder is (docs/cli-files.md): NULL on the server's CLI worker,
-- or the paired computer of its owner that holds it. All the rows of a conversation are in one place.
-- Removing the computer for good removes the rows with it: its folder was only ever on that computer,
-- and the server can no longer reach it. A computer that is only offline keeps its rows, and the
-- changes in its folder are saved when it is back.
ALTER TABLE cli_file_copies ADD COLUMN node_id INTEGER REFERENCES nodes (id) ON DELETE CASCADE;
