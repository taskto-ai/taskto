-- The models a provider account's endpoint lists at GET {base_url}/models, kept with the time
-- they were fetched. An account's own models are the ones offered by default; these are the
-- rest a conversation may search and pick. Fetched on save, by Refresh and at most daily.
CREATE TABLE provider_listed_models (
    account_id INTEGER NOT NULL PRIMARY KEY REFERENCES provider_accounts(id) ON DELETE CASCADE,
    models TEXT NOT NULL CHECK (json_valid(models) AND json_type(models) = 'array'),
    fetched_at TEXT NOT NULL
);
