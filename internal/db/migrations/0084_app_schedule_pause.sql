-- A person who may publish an app can pause one of its schedules without a new release. A paused
-- schedule keeps its row (and so its name, runner and last result) but has no job; publishing
-- again, rolling back, archiving, restoring or moving the app never plans it, only resuming does.
ALTER TABLE app_schedules ADD COLUMN paused_at TEXT;
