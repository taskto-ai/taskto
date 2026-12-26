package serversettings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/localmodel"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/retention"
)

func (w *world) production(cfg config.Config) *Service {
	w.t.Helper()
	s, err := New(w.db, w.key, cfg, Options{Now: func() time.Time { return time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC) }})
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

func wantReason(t *testing.T, err error, reason Reason) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Kind != KindInvalid || e.Reason != reason {
		t.Fatalf("error = %v, want %s", err, reason)
	}
}

func TestASubscriberHearsOfACommittedChangeInOrderAndNeverOfARefusedOne(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	var heard []string
	var rowsWhenHeard []int
	s.Subscribe(func(cfg config.Config) {
		heard = append(heard, cfg.WorkspaceCreationMode())
		rowsWhenHeard = append(rowsWhenHeard, w.rows())
	})
	ctx := context.Background()
	for _, mode := range []string{"anyone", "off", "admins"} {
		if err := s.Update(ctx, w.op, []Change{Set("workspace_creation", mode)}); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(heard, []string{"anyone", "off", "admins"}) {
		t.Fatalf("heard %v", heard)
	}
	if slices.Contains(rowsWhenHeard, 0) {
		t.Fatalf("a subscriber was called before the row was committed: %v", rowsWhenHeard)
	}
	before := len(heard)
	if err := s.Update(ctx, w.member, []Change{Set("workspace_creation", "off")}); !errors.Is(err, ErrNotOperator) {
		t.Fatalf("a member's change: %v", err)
	}
	wantReason(t, s.Update(ctx, w.op, []Change{Set("workspace_creation", "nobody")}), ReasonRejected)
	w.exec(`CREATE TRIGGER no_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'audit down'); END`)
	if err := s.Update(ctx, w.op, []Change{Set("workspace_creation", "anyone")}); err == nil {
		t.Fatal("a write whose audit event failed succeeded")
	}
	if len(heard) != before {
		t.Fatalf("a subscriber heard of a change that was refused or rolled back: %v", heard)
	}
}

func TestEverySettingSwitchedOnSaysWhetherItWaitsForARestart(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	if _, err := s.Overlay(ctx); err != nil {
		t.Fatal(err)
	}
	saves := []Change{
		Set("workspace_creation", "anyone"), Set("push_contact", "mailto:ops@example.org"), Set("kb_max_file_size", "3GiB"),
		Set("kb_large_file_size", "60MiB"), Set("kb_max_repo_size", "2GiB"), Set("kb_max_unversioned_size", "30GiB"),
		Set("storage_quota_workspace", "100GiB"), Set("storage_quota_user", "10GiB"), Set("search_vector_cache", "2GiB"),
		Set("dictation_local", "whistle"), Set("speech_local", "supertonic"),
	}
	if err := s.Update(ctx, w.op, saves); err != nil {
		t.Fatal(err)
	}
	for _, c := range saves {
		got := find(t, s, c.Name)
		wantRestart := c.Name == "search_vector_cache"
		if !got.Editable || got.Source != SourceScreen || got.RestartRequired != wantRestart || got.PendingRestart != wantRestart {
			t.Errorf("%s: %+v, want restart_required and pending_restart = %v", c.Name, got, wantRestart)
		}
	}
}

func TestTheLargeFileSizeCanOnlyBeRaisedFromTheScreen(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	if err := s.Update(ctx, w.op, []Change{Set("kb_large_file_size", "100MiB")}); err != nil {
		t.Fatal(err)
	}
	refused := []struct {
		name  string
		batch []Change
	}{
		{"a lower size", []Change{Set("kb_large_file_size", "10MiB")}},
		{"clearing to a lower default", []Change{Clear("kb_large_file_size")}},
		{"a maximum under the size", []Change{Set("kb_max_file_size", "20MiB")}},
		{"both in one batch", []Change{Set("kb_large_file_size", "10MiB"), Set("kb_max_file_size", "1GiB")}},
	}
	rows, events := w.rows(), w.events()
	for _, c := range refused {
		wantReason(t, s.Update(ctx, w.op, c.batch), ReasonShortensHistory)
		if w.rows() != rows || w.events() != events {
			t.Fatalf("%s: a refused change wrote a row or an event", c.name)
		}
	}
	accepted := []struct {
		name  string
		batch []Change
	}{
		{"the same size", []Change{Set("kb_large_file_size", "100MiB")}},
		{"a higher size", []Change{Set("kb_large_file_size", "200MiB")}},
		{"a lower maximum above the size", []Change{Set("kb_max_file_size", "500MiB")}},
		{"a lower maximum and a higher size", []Change{Set("kb_large_file_size", "300MiB"), Set("kb_max_file_size", "400MiB")}},
	}
	for _, c := range accepted {
		if err := s.Update(ctx, w.op, c.batch); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
}

func TestASizeFromTheScreenHasACeilingAndAHostValueDoesNot(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	for _, name := range append(slices.Clone(sizeSettings), "search_vector_cache") {
		rows := w.rows()
		wantReason(t, s.Update(ctx, w.op, []Change{Set(name, "1025TiB")}), ReasonRejected)
		wantReason(t, s.Update(ctx, w.op, []Change{Set(name, "1048577GiB")}), ReasonTooBig)
		wantReason(t, s.Update(ctx, w.op, []Change{Set(name, "9223372036854775807")}), ReasonTooBig)
		if w.rows() != rows {
			t.Fatalf("%s: a refused size left a row", name)
		}
		if err := s.Update(ctx, w.op, []Change{Set(name, "1048576GiB")}); err != nil {
			t.Fatalf("%s: exactly the ceiling: %v", name, err)
		}
	}
	pinned := w.production(host(t, []string{"-kb-max-repo-size", "9223372036854775807"}, nil))
	if got := find(t, pinned, "kb_max_repo_size"); got.Source != SourceHost || got.Editable {
		t.Fatalf("a host's own value: %+v", got)
	}
}

func TestAPinnedKnowledgeLimitIsShownAsTheServerWillUseIt(t *testing.T) {
	w := newWorld(t)
	flags := []string{"-kb-max-file-size", "9223372036854775807", "-kb-large-file-size", "9223372036854775807",
		"-kb-max-repo-size", "9223372036854775807", "-kb-max-unversioned-size", "9223372036854775807"}
	s := w.production(host(t, flags, nil))
	ceiling := config.FormatSize(knowledge.MaxLimit)
	for _, name := range []string{"kb_max_file_size", "kb_large_file_size", "kb_max_repo_size", "kb_max_unversioned_size"} {
		if got := find(t, s, name); got.Value != ceiling {
			t.Fatalf("%s shows %q, the store uses %q", name, got.Value, ceiling)
		}
	}
}

func TestACanceledSaveEndsWhileAnEarlierSaveIsStillBeingAnnounced(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	inFirst, releaseFirst := make(chan struct{}), make(chan struct{})
	calls := 0
	s.Subscribe(func(config.Config) {
		calls++
		if calls == 1 {
			close(inFirst)
			<-releaseFirst
		}
	})
	first := make(chan error, 1)
	go func() { first <- s.Update(context.Background(), w.op, []Change{Set("workspace_creation", "anyone")}) }()
	<-inFirst
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	second := make(chan error, 1)
	go func() { second <- s.Update(ctx, w.op, []Change{Set("workspace_creation", "off")}) }()
	select {
	case err := <-second:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a canceled save ended with %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("a canceled save was still waiting behind an earlier one")
	}
	close(releaseFirst)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}

func TestEverySettingSwitchedOnIsPinnedByTheHostWhateverTheSource(t *testing.T) {
	flags := map[string][2]string{
		"workspace_creation": {"-workspace-creation", "off"}, "push_contact": {"-push-contact", "mailto:host@example.org"},
		"kb_max_file_size": {"-kb-max-file-size", "5GiB"}, "kb_large_file_size": {"-kb-large-file-size", "40MiB"},
		"kb_max_repo_size": {"-kb-max-repo-size", "3GiB"}, "kb_max_unversioned_size": {"-kb-max-unversioned-size", "40GiB"},
		"storage_quota_workspace": {"-storage-quota-workspace", "9GiB"}, "storage_quota_user": {"-storage-quota-user", "2GiB"},
		"search_vector_cache": {"-search-vector-cache", "off"}, "dictation_local": {"-dictation-local", "whistle"},
		"speech_local": {"-speech-local", "supertonic"}, "account_deletion_days": {"-account-deletion-days", "30"},
		"audit_retention": {"-audit-retention", "30"}, "session_lifetime": {"-session-lifetime", "120"},
		"session_idle_timeout": {"-session-idle-timeout", "30"}, "access_token_max_days": {"-access-token-max-days", "30"},
		"app_deleted_retention": {"-app-deleted-retention", "30"},
		"max_concurrent_turns":  {"-max-concurrent-turns", "30"}, "max_open_streams": {"-max-open-streams", "30"},
		"search_max_documents": {"-search-max-documents", "30"},
		"public_url":           {"-public-url", "https://taskto.example.org"}, "smtp_port": {"-smtp-port", "2525"},
		"smtp_security": {"-smtp-security", "tls"}, "smtp_from": {"-smtp-from", "taskto@example.org"},
		"record_max_kib": {"-record-max-kib", "128"}, "record_page_size": {"-record-page-size", "50"},
		"space_deletion_days": {"-space-deletion-days", "10"}, "cli_files_max_files": {"-cli-files-max-files", "100"},
		"cli_files_max_bytes": {"-cli-files-max-bytes", "64MiB"}, "cli_files_max_file": {"-cli-files-max-file", "8MiB"},
		"cli_files_per_person": {"-cli-files-per-person", "2"}, "cli_files_seconds": {"-cli-files-seconds", "60"},
		"smtp_egress": {"-smtp-egress", "public"}, "smtp_host": {"-smtp-host", "mail.example.org"}, "smtp_username": {"-smtp-username", "taskto"},
	}
	for name, flag := range flags {
		w := newWorld(t)
		args := flag[:]
		if strings.HasPrefix(name, "smtp_") {
			if name != "smtp_host" {
				args = append(args, "-smtp-host", "mail.example.org")
			}
			if name == "smtp_username" {
				file := filepath.Join(t.TempDir(), "smtp-password")
				if err := os.WriteFile(file, []byte("fake-smtp-password\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "-smtp-password-file", file)
			}
			if name != "smtp_from" {
				args = append(args, "-smtp-from", "taskto@example.org")
			}
		}
		s := w.production(host(t, args, nil))
		if got := find(t, s, name); got.Editable || got.Source != SourceHost {
			t.Errorf("%s pinned by a flag: %+v", name, got)
		}
		wantKind(t, s.Update(context.Background(), w.op, []Change{Set(name, flag[1])}), KindPinned)
		if w.rows() != 0 {
			t.Errorf("%s: a pinned setting was written", name)
		}
	}
	for _, d := range Registry() {
		if _, ok := flags[d.Name]; d.Editable && !d.Guarded && !ok && d.Name != "smtp_password" {
			t.Errorf("%s is switched on and has no pinning case", d.Name)
		}
	}
}

type fakeConsumers struct {
	knowledge []knowledge.Options
	quota     []quota.Limits
	contact   []string
	creation  []string
	grace     []time.Duration
}

func (f *fakeConsumers) SetLimits(o knowledge.Options) { f.knowledge = append(f.knowledge, o) }
func (f *fakeConsumers) SetContact(c string)           { f.contact = append(f.contact, c) }
func (f *fakeConsumers) SetWorkspaceCreation(m string) { f.creation = append(f.creation, m) }
func (f *fakeConsumers) SetAccountDeletionGrace(d time.Duration) {
	f.grace = append(f.grace, d)
}

func (f *fakeConsumers) SetAccountDeletionGraceReader(retention.GraceReader) {}

type quotaSink struct{ f *fakeConsumers }

func (q quotaSink) SetLimits(l quota.Limits) { q.f.quota = append(q.f.quota, l) }

func TestBindLiveHandsEachConsumerTheValueItNeeds(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	f := &fakeConsumers{}
	s.BindLive(Consumers{Knowledge: f, Quota: quotaSink{f}, Notifications: f, Accounts: f, Grace: f})
	ctx := context.Background()
	err := s.Update(ctx, w.op, []Change{
		Set("workspace_creation", "off"), Set("push_contact", "mailto:ops@example.org"), Set("kb_max_file_size", "3GiB"),
		Set("kb_large_file_size", "60MiB"), Set("kb_max_repo_size", "2GiB"), Set("kb_max_unversioned_size", "30GiB"),
		Set("storage_quota_workspace", "100GiB"), Set("storage_quota_user", "10GiB"),
	})
	if err != nil {
		t.Fatal(err)
	}
	wantKB := knowledge.Options{MaxFileSize: 3 << 30, LargeFileSize: 60 << 20, MaxRepoSize: 2 << 30, MaxUnversionedSize: 30 << 30}
	if len(f.knowledge) != 1 || f.knowledge[0] != wantKB {
		t.Fatalf("knowledge: %+v", f.knowledge)
	}
	if len(f.quota) != 1 || f.quota[0] != (quota.Limits{Workspace: 100 << 30, User: 10 << 30}) {
		t.Fatalf("quota: %+v", f.quota)
	}
	if !slices.Equal(f.creation, []string{"off"}) || !slices.Equal(f.contact, []string{"mailto:ops@example.org"}) {
		t.Fatalf("creation %v contact %v", f.creation, f.contact)
	}
	if err := s.Update(ctx, w.op, []Change{Clear("push_contact"), Clear("storage_quota_user"), Clear("workspace_creation")}); err != nil {
		t.Fatal(err)
	}
	if last := f.contact[len(f.contact)-1]; last != "" {
		t.Fatalf("a cleared contact reached the consumer as %q, which it reads as its default", last)
	}
	if last := f.quota[len(f.quota)-1]; last.User != 0 || last.Workspace != 100<<30 {
		t.Fatalf("a cleared quota: %+v", last)
	}
	if last := f.creation[len(f.creation)-1]; last != "admins" {
		t.Fatalf("a cleared mode: %q", last)
	}
	if err := s.Update(ctx, w.op, []Change{Set("account_deletion_days", "30")}); err != nil {
		t.Fatal(err)
	}
	if last := f.grace[len(f.grace)-1]; last != 30*day {
		t.Fatalf("a saved grace reached the consumer as %v", last)
	}
	w.lowered(s, Clear("account_deletion_days"))
	if last := f.grace[len(f.grace)-1]; last != 14*day {
		t.Fatalf("a cleared grace reached the consumer as %v, want the default of 14 days", last)
	}
}

func TestSubscribersHearOfSavesInTheOrderTheyCommitted(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	inFirst, releaseFirst := make(chan struct{}), make(chan struct{})
	var heard []string
	calls := 0
	s.Subscribe(func(cfg config.Config) {
		calls++
		if calls == 1 {
			close(inFirst)
			<-releaseFirst
		}
		heard = append(heard, cfg.WorkspaceCreationMode())
	})
	ctx := context.Background()
	first := make(chan error, 1)
	go func() { first <- s.Update(ctx, w.op, []Change{Set("workspace_creation", "anyone")}) }()
	<-inFirst
	second := make(chan error, 1)
	go func() { second <- s.Update(ctx, w.op, []Change{Set("workspace_creation", "off")}) }()
	select {
	case err := <-second:
		t.Fatalf("a second save finished while the first one's subscribers were still being told (%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(releaseFirst)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(heard, []string{"anyone", "off"}) {
		t.Fatalf("subscribers heard %v", heard)
	}
}

type fakeSelector struct {
	chosen []string
	models []localmodel.Info
	warms  int
}

func (f *fakeSelector) WarmLocal() { f.warms++ }

func (f *fakeSelector) SetLocal(model string)          { f.chosen = append(f.chosen, model) }
func (f *fakeSelector) LocalModels() []localmodel.Info { return f.models }

func TestASavedSpeechModelReachesItsEngineAndAClearedOneTheDefault(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	dictation, speech := &fakeSelector{}, &fakeSelector{}
	s.BindLive(Consumers{Dictation: dictation, Speech: speech})
	ctx := context.Background()
	if err := s.Update(ctx, w.op, []Change{Set("dictation_local", "whistle"), Set("speech_local", "supertonic")}); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, w.op, []Change{Set("workspace_creation", "anyone")}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(dictation.chosen, []string{"whistle", "whistle"}) || !slices.Equal(speech.chosen, []string{"supertonic", "supertonic"}) {
		t.Fatalf("dictation %v speech %v", dictation.chosen, speech.chosen)
	}
	if err := s.Update(ctx, w.op, []Change{Clear("dictation_local"), Clear("speech_local")}); err != nil {
		t.Fatal(err)
	}
	if last := dictation.chosen[len(dictation.chosen)-1]; last != "parakeet-v3" {
		t.Fatalf("a cleared dictation model reached the engine as %q", last)
	}
	if last := speech.chosen[len(speech.chosen)-1]; last != "off" {
		t.Fatalf("a cleared voice reached the engine as %q", last)
	}
	if err := s.Update(ctx, w.op, []Change{Set("dictation_local", "off")}); err != nil {
		t.Fatal(err)
	}
	if last := dictation.chosen[len(dictation.chosen)-1]; last != "off" {
		t.Fatalf("off reached the engine as %q", last)
	}
}

func TestAnUnknownSpeechModelOrAPinnedOneNeverReachesAnEngine(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, []string{"-speech-local", "off"}, nil))
	dictation, speech := &fakeSelector{}, &fakeSelector{}
	s.BindLive(Consumers{Dictation: dictation, Speech: speech})
	ctx := context.Background()
	rows, events := w.rows(), w.events()
	wantReason(t, s.Update(ctx, w.op, []Change{Set("dictation_local", "parakeet-v4")}), ReasonRejected)
	wantReason(t, s.Update(ctx, w.op, []Change{Set("dictation_local", "")}), ReasonRejected)
	wantKind(t, s.Update(ctx, w.op, []Change{Set("speech_local", "supertonic")}), KindPinned)
	if err := s.Update(ctx, w.member, []Change{Set("dictation_local", "off")}); !errors.Is(err, ErrNotOperator) {
		t.Fatalf("a member's change: %v", err)
	}
	if w.rows() != rows || w.events() != events || len(dictation.chosen) != 0 || len(speech.chosen) != 0 {
		t.Fatalf("a refused change wrote or reached an engine: %d rows, %d events, %v %v", w.rows(), w.events(), dictation.chosen, speech.chosen)
	}
}

func TestTheListSaysEachSpeechModelsSizeAndStateAndNoOtherSettingDoes(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	info := []localmodel.Info{{Model: "whistle", SizeBytes: 16919407, State: "not_downloaded"}, {Model: "parakeet-v3", SizeBytes: 697, State: "ready"}}
	voice := []localmodel.Info{{Model: "supertonic", SizeBytes: 4242, State: "downloading", Progress: 0.5}}
	s.BindLive(Consumers{Dictation: &fakeSelector{models: info}, Speech: &fakeSelector{models: voice}})
	list, err := s.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list.Settings {
		switch item.Name {
		case "dictation_local":
			if !reflect.DeepEqual(item.Models, info) {
				t.Fatalf("models = %+v", item.Models)
			}
		case "speech_local":
			if !reflect.DeepEqual(item.Models, voice) {
				t.Fatalf("voice models = %+v", item.Models)
			}
		default:
			if item.Models != nil {
				t.Fatalf("%s lists models", item.Name)
			}
		}
	}
}

func TestOnlyAChoiceTheScreenSavedIsResumedAtStart(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s := w.production(host(t, nil, nil))
	dictation, speech := &fakeSelector{}, &fakeSelector{}
	consumers := Consumers{Dictation: dictation, Speech: speech}
	s.ResumeSaved(ctx, consumers)
	if dictation.warms != 0 || speech.warms != 0 {
		t.Fatal("a default choice was resumed")
	}
	if err := s.Update(ctx, w.op, []Change{Set("dictation_local", "whistle")}); err != nil {
		t.Fatal(err)
	}
	s.ResumeSaved(ctx, consumers)
	if dictation.warms != 1 || speech.warms != 0 {
		t.Fatalf("a saved choice: %d and %d resumed", dictation.warms, speech.warms)
	}
	if err := s.Update(ctx, w.op, []Change{Clear("dictation_local")}); err != nil {
		t.Fatal(err)
	}
	s.ResumeSaved(ctx, consumers)
	if dictation.warms != 1 {
		t.Fatal("a cleared choice was resumed")
	}
	if err := s.Update(ctx, w.op, []Change{Set("dictation_local", "whistle")}); err != nil {
		t.Fatal(err)
	}
	pinned := w.production(host(t, []string{"-dictation-local", "parakeet-v3"}, nil))
	pinned.ResumeSaved(ctx, consumers)
	if dictation.warms != 1 {
		t.Fatal("a value the host pins, with a saved row under it, was resumed")
	}
	s.ResumeSaved(ctx, Consumers{})
}

func TestASavedVoiceIsResumedAtStartAndADefaultOneIsNot(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s := w.production(host(t, nil, nil))
	dictation, speech := &fakeSelector{}, &fakeSelector{}
	consumers := Consumers{Dictation: dictation, Speech: speech}
	s.ResumeSaved(ctx, consumers)
	if speech.warms != 0 {
		t.Fatal("a default voice was resumed")
	}
	if err := s.Update(ctx, w.op, []Change{Set("speech_local", "supertonic")}); err != nil {
		t.Fatal(err)
	}
	s.ResumeSaved(ctx, consumers)
	if speech.warms != 1 || dictation.warms != 0 {
		t.Fatalf("a saved voice: %d voice and %d dictation resumed", speech.warms, dictation.warms)
	}
}

func TestACommittedGuardedSaveReachesTheEnginesWhenTheRequestIsGone(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	dictation, speech := &fakeSelector{}, &fakeSelector{}
	s.BindLive(Consumers{Dictation: dictation, Speech: speech})
	request, cancel := context.WithCancel(context.Background())
	tx, err := w.db.BeginTx(request, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	_, finish, err := s.ApplyProven(request, tx, w.op, []Change{Set("dictation_local", "whistle")}, Proof{Request: viaProxy()})
	if err != nil {
		t.Fatal(err)
	}
	if len(dictation.chosen) != 0 || dictation.warms != 0 {
		t.Fatalf("before the commit the engine was told %v with %d downloads", dictation.chosen, dictation.warms)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	cancel()
	finish()
	if len(dictation.chosen) == 0 || dictation.chosen[len(dictation.chosen)-1] != "whistle" || dictation.warms != 1 {
		t.Fatalf("the committed choice reached the engine as %v with %d downloads", dictation.chosen, dictation.warms)
	}
}

func TestOnlyASaveOfAChoiceStartsItsDownload(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	dictation, speech := &fakeSelector{}, &fakeSelector{}
	s.BindLive(Consumers{Dictation: dictation, Speech: speech})
	ctx := context.Background()
	warms := func() [2]int { return [2]int{dictation.warms, speech.warms} }
	steps := []struct {
		name  string
		batch []Change
		want  [2]int
	}{
		{"an unrelated save", []Change{Set("workspace_creation", "anyone")}, [2]int{0, 0}},
		{"the default model saved for the first time", []Change{Set("dictation_local", "parakeet-v3")}, [2]int{1, 0}},
		{"the same value saved again", []Change{Set("dictation_local", "parakeet-v3")}, [2]int{1, 0}},
		{"an unrelated save with a choice saved", []Change{Set("workspace_creation", "off")}, [2]int{1, 0}},
		{"another model", []Change{Set("dictation_local", "whistle"), Set("speech_local", "supertonic")}, [2]int{2, 1}},
		{"a cleared choice", []Change{Clear("dictation_local"), Clear("speech_local")}, [2]int{2, 1}},
	}
	for _, step := range steps {
		if err := s.Update(ctx, w.op, step.batch); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got := warms(); got != step.want {
			t.Fatalf("%s: downloads started %v, want %v", step.name, got, step.want)
		}
	}
	wantReason(t, s.Update(ctx, w.op, []Change{Set("dictation_local", "nope")}), ReasonRejected)
	if got := warms(); got != steps[len(steps)-1].want {
		t.Fatalf("a refused save started a download: %v", got)
	}
}
