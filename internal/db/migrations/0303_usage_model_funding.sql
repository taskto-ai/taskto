CREATE TABLE agent_usage_daily_v2 (
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    day TEXT NOT NULL CHECK (length(day) = 10),
    source TEXT NOT NULL CHECK (source IN ('cli', 'agent', 'embeddings', 'dictation', 'speech')),
    engine TEXT NOT NULL CHECK (length(engine) BETWEEN 1 AND 64),
    model TEXT NOT NULL DEFAULT '' CHECK (length(model) <= 128),
    funding TEXT NOT NULL DEFAULT '' CHECK (funding IN ('', 'workspace_key', 'workspace_cli_account', 'personal_provider', 'personal_cli_login', 'paired_computer')),
    input_tokens INTEGER CHECK (input_tokens IS NULL OR input_tokens >= 0),
    output_tokens INTEGER CHECK (output_tokens IS NULL OR output_tokens >= 0),
    cache_read_tokens INTEGER CHECK (cache_read_tokens IS NULL OR cache_read_tokens >= 0),
    cache_write_tokens INTEGER CHECK (cache_write_tokens IS NULL OR cache_write_tokens >= 0),
    turns INTEGER NOT NULL DEFAULT 0 CHECK (turns >= 0),
    PRIMARY KEY (user_id, workspace_id, day, source, engine, model, funding)
) STRICT;

INSERT INTO agent_usage_daily_v2 (user_id, workspace_id, day, source, engine, input_tokens, output_tokens, turns)
SELECT user_id, workspace_id, day, source, engine, input_tokens, output_tokens, turns FROM agent_usage_daily;

DROP TABLE agent_usage_daily;

ALTER TABLE agent_usage_daily_v2 RENAME TO agent_usage_daily;
