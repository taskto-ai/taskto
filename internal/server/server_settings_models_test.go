package server

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/dictation"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/serversettings"
	"taskto.ai/taskto/internal/speech"
)

type stubModel struct {
	model     string
	mu        sync.Mutex
	warms     int
	saw       func() string
	savedWhen []string
	state     string
}

func (m *stubModel) Model() string { return m.model }
func (m *stubModel) State() dictation.LocalState {
	if m.state != "" {
		return dictation.LocalState{State: m.state}
	}
	return dictation.LocalState{State: dictation.LocalReady}
}
func (m *stubModel) Warm() {
	m.mu.Lock()
	m.warms++
	if m.saw != nil {
		m.savedWhen = append(m.savedWhen, m.saw())
	}
	m.mu.Unlock()
}
func (m *stubModel) Credits() []dictation.Credit { return nil }
func (m *stubModel) Transcribe(context.Context, dictation.Audio, dictation.Options) (string, error) {
	return "", nil
}

type stubVoice struct{ warms int }

func (v *stubVoice) Warm() { v.warms++ }
func (v *stubVoice) Speak(context.Context, string, speech.Options) (speech.Audio, error) {
	return speech.Audio{}, nil
}

func TestASavedSpeechModelReachesTheRealServicesThroughTheRoute(t *testing.T) {
	var svc *serversettings.Service
	var dictationSvc *dictation.Service
	made := map[string]*stubModel{}
	voice := &stubVoice{}
	s := newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		key, err := serverkey.Load(o.BackupDataDir)
		if err != nil {
			t.Fatal(err)
		}
		o.Auth.Key = key
		host, err := config.Load(nil, func(string) string { return "" }, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if svc, err = serversettings.New(sqlDB, key, host, serversettings.Options{}); err != nil {
			t.Fatal(err)
		}
		dictationSvc = dictation.New(dictation.Config{DB: sqlDB, Key: key, NewLocal: func(model string) (dictation.Local, error) {
			made[model] = &stubModel{model: model, saw: func() string {
				var saved sql.NullString
				if err := sqlDB.QueryRow(`SELECT value FROM server_settings WHERE name = 'dictation_local'`).Scan(&saved); err != nil {
					return err.Error()
				}
				return saved.String
			}}
			return made[model], nil
		}})
		speechSvc := speech.New(speech.Config{DB: sqlDB, Key: key, NewLocal: func(string) (speech.Engine, error) { return voice, nil }})
		o.Dictation, o.Speech, o.ServerSettings = dictationSvc, speechSvc, svc
		o.AccountsReady = func(*auth.Service) {
			svc.BindLive(serversettings.Consumers{Dictation: dictationSvc, Speech: speechSvc})
		}
	})
	status := func(path string) map[string]any {
		_, body := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/%s", s.one, path), nil)
		return body
	}
	listed := func(name string) map[string]any { return settingNamed(t, status("server-settings"), name) }

	if got := status("dictation"); got["local"] != nil {
		t.Fatalf("before any choice: %v", got["local"])
	}
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("dictation_local", "whistle", "speech_local", "supertonic")); code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	if local, _ := status("dictation")["local"].(map[string]any); local["model"] != "whistle" || local["state"] != "ready" {
		t.Fatalf("dictation after the save: %v", local)
	}
	if made["whistle"].warms != 1 || voice.warms != 1 {
		t.Fatalf("the saved choices started %d and %d downloads", made["whistle"].warms, voice.warms)
	}
	if code, _ := s.patchSettings(s.alice.cookie, s.one, changes("workspace_creation", "off")); code != http.StatusOK {
		t.Fatal(code)
	}
	if code, _ := s.patchSettings(s.alice.cookie, s.one, changes("dictation_local", "whistle")); code != http.StatusOK {
		t.Fatal(code)
	}
	if made["whistle"].warms != 1 || voice.warms != 1 {
		t.Fatalf("an unrelated save or the same choice started another download: %d, %d", made["whistle"].warms, voice.warms)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one),
		withPassword(changes("provider_egress_workspace", "public", "dictation_local", "parakeet-v3"))); code != http.StatusOK {
		t.Fatalf("a batch with a guarded setting: %d %v", code, body)
	}
	if made["parakeet-v3"] == nil || made["parakeet-v3"].warms != 1 || made["whistle"].warms != 1 {
		t.Fatalf("a model saved with a guarded setting started %v downloads", made["parakeet-v3"])
	}
	if got := made["parakeet-v3"].savedWhen; len(got) != 1 || got[0] != "parakeet-v3" {
		t.Fatalf("the download of a guarded save started when the committed row said %q", got)
	}
	if got := made["whistle"].savedWhen; len(got) != 1 || got[0] != "whistle" {
		t.Fatalf("the download of a save started when the committed row said %q", got)
	}
	models, _ := listed("dictation_local")["models"].([]any)
	if len(models) != 2 || models[0].(map[string]any)["model"] != "parakeet-v3" || models[1].(map[string]any)["model"] != "whistle" {
		t.Fatalf("models = %v", models)
	}
	if code, _ := s.patchSettings(s.alice.cookie, s.one, changes("dictation_local", "off")); code != http.StatusOK {
		t.Fatal(code)
	}
	if got := status("dictation"); got["local"] != nil {
		t.Fatalf("after off: %v", got["local"])
	}
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("dictation_local", "whisper-xl")); code != http.StatusBadRequest || body["code"] != "server_setting_invalid" {
		t.Fatalf("an unknown model: %d %v", code, body)
	}
}

func TestRetryOnlyTheConfiguredFailedModel(t *testing.T) {
	var svc *serversettings.Service
	made := map[string]*stubModel{}
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		key, err := serverkey.Load(o.BackupDataDir)
		if err != nil {
			t.Fatal(err)
		}
		o.Auth.Key = key
		host, err := config.Load(nil, func(string) string { return "" }, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		svc, err = serversettings.New(db, key, host, serversettings.Options{})
		if err != nil {
			t.Fatal(err)
		}
		d := dictation.New(dictation.Config{DB: db, Key: key, NewLocal: func(model string) (dictation.Local, error) {
			m := &stubModel{model: model, state: dictation.LocalFailed}
			made[model] = m
			return m, nil
		}})
		o.Dictation, o.ServerSettings = d, svc
		o.AccountsReady = func(*auth.Service) { svc.BindLive(serversettings.Consumers{Dictation: d}) }
	})
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("dictation_local", "whistle")); code != http.StatusOK {
		t.Fatalf("save: %d %v", code, body)
	}
	post := func(cookie string, ws int64, setting, model string) int {
		code, _ := s.browser(cookie, http.MethodPost, settingsPath(ws)+"/model-retry", map[string]any{"setting": setting, "model": model})
		return code
	}
	if code := post(s.alice.cookie, s.one, "dictation_local", "parakeet-v3"); code != http.StatusConflict {
		t.Fatalf("wrong model: %d", code)
	}
	if code := post(s.bob.cookie, s.one, "dictation_local", "whistle"); code != http.StatusForbidden {
		t.Fatalf("non-operator: %d", code)
	}
	if code := post(s.alice.cookie, s.one, "dictation_local", "whistle"); code != http.StatusOK {
		t.Fatalf("retry: %d", code)
	}
	if made["whistle"].warms != 2 {
		t.Fatalf("warms: %d", made["whistle"].warms)
	}
	made["whistle"].state = dictation.LocalReady
	if code := post(s.alice.cookie, s.one, "dictation_local", "whistle"); code != http.StatusConflict {
		t.Fatalf("ready: %d", code)
	}
	if made["whistle"].warms != 2 {
		t.Fatal("ready model was warmed")
	}
}
