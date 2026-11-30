package speech

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strconv"

	"taskto.ai/taskto/internal/audit"
)

const (
	EngineAPI   = "api"
	EngineLocal = "local"
	EngineOff   = "off"
)

const defaultBaseURL = "https://api.openai.com/v1"

type settings struct {
	engine         string
	baseURL, model string
	voice          string
	sealed         []byte
	updatedAt      string
}

func (a settings) same(b settings) bool {
	return a.engine == b.engine && a.baseURL == b.baseURL && a.model == b.model && a.voice == b.voice &&
		bytes.Equal(a.sealed, b.sealed) && (a.sealed == nil) == (b.sealed == nil)
}

func defaults() settings {
	return settings{engine: EngineLocal, baseURL: defaultBaseURL, model: "tts-1", voice: "alloy"}
}

func keyAD(workspaceID int64) []byte {
	return []byte("taskto speech_settings " + strconv.FormatInt(workspaceID, 10) + " api_key")
}

func (s *Service) load(ctx context.Context, workspaceID int64) (settings, error) {
	st := defaults()
	err := s.db.QueryRowContext(ctx, `SELECT engine, api_base_url, api_model, api_voice, api_key, updated_at
		FROM speech_settings WHERE workspace_id = ?`, workspaceID).
		Scan(&st.engine, &st.baseURL, &st.model, &st.voice, &st.sealed, &st.updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return defaults(), nil
	}
	return st, err
}

func (s *Service) apiKey(workspaceID int64, st settings) (string, error) {
	if st.sealed == nil {
		return "", nil
	}
	plain, err := s.key.Open(st.sealed, keyAD(workspaceID))
	return string(plain), err
}

func (s *Service) save(ctx context.Context, workspaceID, userID int64, st settings, newKey *string) error {
	sealed := st.sealed
	if newKey != nil {
		sealed = nil
		if *newKey != "" {
			var err error
			if sealed, err = s.key.Seal([]byte(*newKey), keyAD(workspaceID)); err != nil {
				return err
			}
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO speech_settings
			(workspace_id, engine, api_base_url, api_model, api_voice, api_key, updated_by)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (workspace_id) DO UPDATE SET
			engine = excluded.engine, api_base_url = excluded.api_base_url, api_model = excluded.api_model,
			api_voice = excluded.api_voice, api_key = excluded.api_key, updated_by = excluded.updated_by,
			updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`,
		workspaceID, st.engine, st.baseURL, st.model, st.voice, sealed, userID); err != nil {
		return err
	}
	details := audit.Details{"engine": st.engine, "api_key_changed": newKey != nil, "api_key_set": sealed != nil}
	details["base_host"] = audit.Host(st.baseURL)
	if err := audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Actor: userID, Action: audit.SpeechSettingsChanged,
		TargetType: audit.TargetWorkspace, Target: workspaceID, Details: details}); err != nil {
		return err
	}
	return tx.Commit()
}
