-- The one question a conversation opened by a connected assistant waits on. question_id counts
-- up within the row, so an answer to an earlier question never reaches a later one. unanswered
-- says that the last question ended with no answer known to have reached the model.
ALTER TABLE assistant_starts ADD COLUMN question TEXT CHECK (question IS NULL OR length(CAST(question AS BLOB)) <= 4096);
ALTER TABLE assistant_starts ADD COLUMN question_id INTEGER NOT NULL DEFAULT 0 CHECK (question_id >= 0);
ALTER TABLE assistant_starts ADD COLUMN asked_at TEXT CHECK ((asked_at IS NULL) = (question IS NULL));
ALTER TABLE assistant_starts ADD COLUMN unanswered INTEGER NOT NULL DEFAULT 0 CHECK (unanswered IN (0,1));
