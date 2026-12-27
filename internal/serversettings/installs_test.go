package serversettings

import (
	"context"
	"io"
	"testing"

	"taskto.ai/taskto/internal/config"
)

func (w *world) installed(cfg config.Config, states map[string]Install) *Service {
	w.t.Helper()
	s, err := New(w.db, w.key, cfg, Options{Installs: Installs{
		Agent: func() bool { return states["agent"] == InstallReady },
		Worker: func(_ context.Context, name string) Install {
			if state, ok := states[name]; ok {
				return state
			}
			return InstallUnsupported
		},
	}})
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

func saveInstalled(t *testing.T, w *world, s *Service, changes ...Change) error {
	t.Helper()
	ctx := context.Background()
	proof := Proof{Installs: s.changedInstalls(ctx, changes)}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	_, finish, err := s.ApplyProven(ctx, tx, w.op, changes, proof)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	finish()
	return nil
}

func containerHost(t *testing.T) config.Config {
	t.Helper()
	cfg := host(t, nil, map[string]string{"TASKTO_CLI_WORKER_SOCKET": "/run/taskto-cli/worker.sock"})
	if err := cfg.ResolveCLIWorkers(func() string { return "local" }); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestAWorkerThatIsNotRunningCannotBeTurnedOnAndNothingIsSaved(t *testing.T) {
	w := newWorld(t)
	for _, state := range []Install{InstallMissing, InstallUnsupported} {
		s := w.installed(containerHost(t), map[string]Install{"cli_workers": state, "terminals": state})
		wantNamedReason(t, saveInstalled(t, w, s, Set("cli_workers", "container")), "cli_workers", ReasonNotInstalled)
	}
	blocked := w.installed(containerHost(t), map[string]Install{"cli_workers": InstallProxyBlocked})
	wantNamedReason(t, saveInstalled(t, w, blocked, Set("cli_workers", "container")), "cli_workers", ReasonProxyBlocked)
	s := w.installed(containerHost(t), map[string]Install{"cli_workers": InstallReady, "terminals": InstallMissing})
	wantNamedReason(t, saveInstalled(t, w, s, Set("cli_workers", "container"), Set("terminals", "true")), "terminals", ReasonNotInstalled)
	if w.rows() != 0 || w.events() != 0 {
		t.Fatalf("a refused change left %d rows and %d events", w.rows(), w.events())
	}
}

func TestTheWorkersAreTurnedOnAndOffWithThePasswordOnly(t *testing.T) {
	w := newWorld(t)
	cfg := containerHost(t)
	s := w.installed(cfg, map[string]Install{"cli_workers": InstallReady, "terminals": InstallReady})
	if got := find(t, s, "cli_workers"); got.Value != "off" || got.Default == nil || *got.Default != "off" || !got.Editable {
		t.Fatalf("before: %+v", got)
	}
	wantKind(t, s.Update(context.Background(), w.op, []Change{Set("cli_workers", "container")}), KindProof)
	wantNamedReason(t, saveInstalled(t, w, s, Set("terminals", "true")), "terminals", ReasonNeedsContainer)
	if err := saveInstalled(t, w, s, Set("cli_workers", "container"), Set("terminals", "true"), Set("browser", "true")); err != nil {
		t.Fatal(err)
	}
	if w.events() != 3 {
		t.Fatalf("audit events = %d, want 3", w.events())
	}
	started, err := w.installed(cfg, nil).Overlay(context.Background())
	if err != nil || started.CLIWorkers != "container" || !started.Terminals {
		t.Fatalf("the next start, with the workers down: %q, %v, %v", started.CLIWorkers, started.Terminals, err)
	}
	wantNamedReason(t, saveInstalled(t, w, s, Set("cli_workers", "off")), "cli_workers", ReasonDeskTerminalsOn)
	wantNamedReason(t, saveInstalled(t, w, s, Clear("cli_workers"), Clear("terminals")), "cli_workers", ReasonBrowserOn)
	if err := saveInstalled(t, w, s, Clear("cli_workers"), Clear("terminals"), Clear("browser")); err != nil {
		t.Fatal(err)
	}
}

func TestTheScreenNeverRunsCodingAgentsOnTheServerItself(t *testing.T) {
	w := newWorld(t)
	s := w.installed(containerHost(t), map[string]Install{"cli_workers": InstallReady})
	for _, mode := range []string{"local", "local-unsafe"} {
		wantNamedReason(t, saveInstalled(t, w, s, Set("cli_workers", mode)), "cli_workers", ReasonRejected)
		w.exec(`INSERT OR REPLACE INTO server_settings (name, value, updated_at) VALUES ('cli_workers', ?, '2026-12-05T10:00:00Z')`, mode)
		cfg, err := s.Overlay(context.Background())
		if err != nil || cfg.CLIWorkers != "off" {
			t.Fatalf("a stored %s: workers %q, %v", mode, cfg.CLIWorkers, err)
		}
		if got := find(t, s, "cli_workers"); !got.SavedIgnored {
			t.Fatalf("a stored %s isn't shown as ignored: %+v", mode, got)
		}
	}
}

func TestTheBuiltInAgentIsTurnedOnOnlyWhereItCanRunSafely(t *testing.T) {
	w := newWorld(t)
	off := host(t, []string{"-cli-workers", "off"}, nil)
	unable := w.installed(off, nil)
	wantNamedReason(t, saveInstalled(t, w, unable, Set("agent", "true")), "agent", ReasonAgentUnavailable)
	able := w.installed(off, map[string]Install{"agent": InstallReady})
	if err := saveInstalled(t, w, able, Set("agent", "true")); err != nil {
		t.Fatal(err)
	}
	if cfg, err := able.Overlay(context.Background()); err != nil || !cfg.Agent {
		t.Fatalf("where it can run: %v, %v", cfg.Agent, err)
	}
	if cfg, err := unable.Overlay(context.Background()); err != nil || cfg.Agent {
		t.Fatalf("where it can't run any more: %v, %v", cfg.Agent, err)
	}
	for _, spelling := range []string{"1", "t", "TRUE", "True"} {
		wantNamedReason(t, saveInstalled(t, w, unable, Set("agent", spelling)), "agent", ReasonAgentUnavailable)
		w.exec(`INSERT OR REPLACE INTO server_settings (name, value, updated_at) VALUES ('agent', ?, '2026-12-05T10:00:00Z')`, spelling)
		if cfg, err := unable.Overlay(context.Background()); err != nil || cfg.Agent {
			t.Fatalf("a stored %q where it can't run: %v, %v", spelling, cfg.Agent, err)
		}
	}
}

func TestTheImagesAgentIsADefaultThatTheScreenCanTurnOff(t *testing.T) {
	w := newWorld(t)
	cfg := host(t, []string{"-cli-workers", "off"}, map[string]string{config.AgentDefaultEnv: "true"})
	s := w.installed(cfg, map[string]Install{"agent": InstallReady})
	if got := find(t, s, "agent"); got.Value != "true" || got.Source != SourceDefault || *got.Default != "true" {
		t.Fatalf("before: %+v", got)
	}
	if err := saveInstalled(t, w, s, Set("agent", "false")); err != nil {
		t.Fatal(err)
	}
	if next, err := s.Overlay(context.Background()); err != nil || next.Agent {
		t.Fatalf("the next start: %v, %v", next.Agent, err)
	}
	pinned := host(t, []string{"-cli-workers", "off"}, map[string]string{config.AgentDefaultEnv: "true", "TASKTO_AGENT": "false"})
	if got := find(t, w.installed(pinned, nil), "agent"); got.Value != "false" || got.Source != SourceHost {
		t.Fatalf("a host's own choice: %+v", got)
	}
	if _, err := config.Load(nil, func(name string) string { return map[string]string{config.AgentDefaultEnv: "maybe"}[name] }, io.Discard); err == nil {
		t.Fatal("a default that is neither true nor false was accepted")
	}
}

func TestTheListGivesTheDefaultWhateverTheValueIs(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, []string{"-record-page-size", "7", "-data-dir", "/srv/taskto"}, nil))
	for name, want := range map[string]string{"record_page_size": "100", "kb_max_file_size": "2GiB", "storage_quota_user": "",
		"speech_cache": "/srv/taskto/cache/speech", "data_dir": config.Default().DataDir} {
		if got := find(t, s, name); got.Default == nil || *got.Default != want {
			t.Errorf("%s: default %v, want %q", name, got.Default, want)
		}
	}
	if got := find(t, s, "smtp_password"); got.Default != nil {
		t.Errorf("a secret has a default: %q", *got.Default)
	}
}

func TestWithoutAWorkerSocketTheWorkersAreTheHostsChoice(t *testing.T) {
	w := newWorld(t)
	cfg := host(t, nil, nil)
	if err := cfg.ResolveCLIWorkers(func() string { return "local" }); err != nil {
		t.Fatal(err)
	}
	s := w.installed(cfg, nil)
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('cli_workers', 'off', '2026-12-05T10:00:00Z')`)
	for _, change := range []Change{Clear("cli_workers"), Set("cli_workers", "off"), Set("cli_workers", "local")} {
		wantKind(t, saveInstalled(t, w, s, change), KindNotEditable)
	}
	if got := find(t, s, "cli_workers"); got.Editable || got.Value != "off" {
		t.Fatalf("the row: %+v", got)
	}
	if next, err := s.Overlay(context.Background()); err != nil || next.CLIWorkers != "off" {
		t.Fatalf("a stored off isn't kept: %q, %v", next.CLIWorkers, err)
	}
}

func TestTurningTheWorkersOnIsRefusedWhenTheirProxyWouldTakeTheServersAddress(t *testing.T) {
	w := newWorld(t)
	cfg := host(t, []string{"-addr", "127.0.0.1:8080"}, map[string]string{"TASKTO_CLI_WORKER_SOCKET": "/run/taskto-cli/worker.sock",
		"TASKTO_CLI_PROXY_LISTEN": "0.0.0.0:8080", "TASKTO_CLI_PROXY_URL": "http://taskto:8080"})
	if err := cfg.ResolveCLIWorkers(func() string { return "local" }); err != nil {
		t.Fatal(err)
	}
	s := w.installed(cfg, map[string]Install{"cli_workers": InstallReady})
	if err := saveInstalled(t, w, s, Set("cli_workers", "container")); err == nil || w.rows() != 0 {
		t.Fatalf("saved a choice the server can't start with: %v, %d rows", err, w.rows())
	}
}

func TestSavedWorkerSwitchesOfAHostThatLostItsWorkerSocketLeaveTheOtherSettingsAlone(t *testing.T) {
	w := newWorld(t)
	cfg := host(t, nil, nil)
	if err := cfg.ResolveCLIWorkers(func() string { return "off" }); err != nil {
		t.Fatal(err)
	}
	s := w.installed(cfg, nil)
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('cli_workers', 'container', '2026-12-05T10:00:00Z'),
		('terminals', 'true', '2026-12-05T10:00:00Z'), ('record_page_size', '51', '2026-12-05T10:00:00Z')`)
	next, err := s.Overlay(context.Background())
	if err != nil || next.CLIWorkers != "off" || next.Terminals || next.RecordPageSize != 51 {
		t.Fatalf("workers %q, terminals %v, page size %d, %v", next.CLIWorkers, next.Terminals, next.RecordPageSize, err)
	}
	if err := s.Update(context.Background(), w.op, []Change{Set("record_page_size", "52")}); err != nil {
		t.Fatalf("another setting can't be saved: %v", err)
	}
	wantNamedReason(t, saveInstalled(t, w, s, Set("browser", "true")), "browser", ReasonNeedsCLIWorkers)
	w.exec(`DELETE FROM server_settings WHERE name = 'terminals'`)
	wantNamedReason(t, saveInstalled(t, w, s, Set("terminals", "true")), "terminals", ReasonNeedsContainer)
}
