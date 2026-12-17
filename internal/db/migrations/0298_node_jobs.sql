-- A background job on a person's paired computer: one command the agent started in a conversation's
-- turn and the owner allowed once, which the computer runs detached, so it outlives the turn, the
-- tunnel and the computer's restarts. The row is the server's durable record of it: its state, its
-- own deadline (at most 72 hours), its exit code and the tail of its output as the computer last
-- reported them. `token` is the job's name on the computer, made here, so a retried start finds the
-- job the first try made. `approval` is the id of the owner's one-use allowance of this exact start
-- (empty when the conversation allows everything), and an allowance starts at most one job.
-- `wait` is the conversation's request to be continued when the job ends: the server sends the exit
-- code and the tail as the next message of that conversation, once, and only while the computer, the
-- conversation, the workspace and the account the job was placed on all still hold. A job whose
-- computer is removed is lost; one whose person leaves its workspace is asked to stop, and both lose their wait.
-- `sent` is set before the first start is sent, so a start whose answer was lost is stopped, never just dropped;
-- `wait_attempts` counts the times the end was sent again because the turn it started failed on an offline computer.
-- The check that sends that stop (kind node.job-check) is not dropped with the person's other scheduled work.
CREATE TABLE node_jobs (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    token           TEXT NOT NULL UNIQUE CHECK (length(token) = 33 AND length(CAST(token AS BLOB)) = 33 AND substr(token, 1, 1) = 'j' AND substr(token, 2) NOT GLOB '*[^0-9a-f]*'),
    user_id         INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id         INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    workspace_id    INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    account_id      INTEGER NOT NULL,
    generation      INTEGER NOT NULL,
    approval        TEXT NOT NULL DEFAULT '',
    command         TEXT NOT NULL CHECK (length(command) BETWEEN 1 AND 4096),
    state           TEXT NOT NULL DEFAULT 'starting' CHECK (state IN ('starting', 'running', 'exited', 'stopped', 'timed_out', 'lost', 'failed')),
    exit_code       INTEGER,
    created_at      INTEGER NOT NULL,
    deadline_at     INTEGER NOT NULL,
    ended_at        INTEGER,
    stop_asked      INTEGER NOT NULL DEFAULT 0 CHECK (stop_asked IN (0, 1)),
    truncated       INTEGER NOT NULL DEFAULT 0 CHECK (truncated IN (0, 1)),
    tail            TEXT NOT NULL DEFAULT '' CHECK (length(tail) <= 16384),
    wait            TEXT NOT NULL DEFAULT 'none' CHECK (wait IN ('none', 'open', 'sending', 'sent', 'canceled', 'refused')),
    wait_reason     TEXT NOT NULL DEFAULT '',
    sent            INTEGER NOT NULL DEFAULT 0 CHECK (sent IN (0, 1)),
    wait_sent_at    INTEGER,
    wait_attempts   INTEGER NOT NULL DEFAULT 0 CHECK (wait_attempts BETWEEN 0 AND 5),
    CHECK (deadline_at > created_at AND deadline_at - created_at <= 72 * 3600 * 1000),
    CHECK ((state IN ('starting', 'running')) = (ended_at IS NULL)),
    CHECK (exit_code IS NULL OR state = 'exited')
) STRICT;

CREATE UNIQUE INDEX node_jobs_approval ON node_jobs (approval) WHERE approval <> '';
CREATE INDEX node_jobs_unfinished ON node_jobs (node_id, id) WHERE state IN ('starting', 'running');
CREATE INDEX node_jobs_user ON node_jobs (user_id, id DESC);
CREATE INDEX node_jobs_conversation ON node_jobs (conversation_id, id DESC);
CREATE INDEX node_jobs_waiting ON node_jobs (node_id, id) WHERE wait IN ('open', 'sending');

CREATE TRIGGER node_jobs_node_removed AFTER UPDATE OF removed_at ON nodes
WHEN NEW.removed_at IS NOT NULL AND OLD.removed_at IS NULL
BEGIN
    UPDATE node_jobs SET state = 'lost', ended_at = NEW.removed_at, stop_asked = 0
    WHERE node_id = NEW.id AND state IN ('starting', 'running');
    UPDATE node_jobs SET wait = 'canceled', wait_reason = 'removed'
    WHERE node_id = NEW.id AND wait IN ('open', 'sending');
END;

CREATE TRIGGER node_jobs_member_left AFTER DELETE ON memberships
BEGIN
    UPDATE node_jobs SET stop_asked = 1
    WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id AND state IN ('starting', 'running');
    UPDATE node_jobs SET wait = 'canceled', wait_reason = 'left'
    WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id AND wait IN ('open', 'sending');
END;

DROP TRIGGER memberships_drop_jobs;
CREATE TRIGGER memberships_drop_jobs AFTER DELETE ON memberships
BEGIN
    DELETE FROM scheduled_jobs WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id
        AND kind NOT IN ('account.purge', 'app.reminder-resync', 'app.reminder-catch-up', 'conversation.children', 'node.job-check');
    UPDATE conversation_children SET state = 'stopping'
        WHERE owner_id = OLD.user_id AND workspace_id = OLD.workspace_id AND state IN ('queued','starting','running');
END;
