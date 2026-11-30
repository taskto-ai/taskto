-- A person's consent to let an app start agent turns for them (internal/apps).
--
-- The run_agent effect of an app sends the fields of a record to a model and keeps the reply in a
-- conversation of the person who ran the action. It does so only for a person who said yes, for
-- this app, and chose the model: one row per app and person, replaced by a new choice and removed
-- by a revoke. An app that is deleted, a person whose account is deleted and the copy of an app
-- (a new app id) each leave no consent behind: there is nothing to carry over by construction.
--
-- provider and model_id are what the person chose when they said yes. They are checked again
-- when a turn starts, so a provider that is removed or no longer the person's stops the turns
-- instead of sending them to another model.
CREATE TABLE app_agent_consents (
    app_id     INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    provider   TEXT NOT NULL CHECK (length(provider) BETWEEN 1 AND 100),
    model_id   TEXT NOT NULL CHECK (length(model_id) BETWEEN 1 AND 200),
    granted_at TEXT NOT NULL,
    PRIMARY KEY (app_id, user_id)
) STRICT;

CREATE INDEX app_agent_consents_by_user ON app_agent_consents (user_id);
