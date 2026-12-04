//go:build unix

package cliworker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

func newFixtureWorker(t *testing.T) (*Worker, cliowner.Account) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte(openCodeFixture), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{
		Layout: Layout{Root: t.TempDir()}, UnsafePrivileged: os.Geteuid() == 0,
		TurnTimeout: 5 * time.Second, StopGrace: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.cfg.Bins = map[CLI]string{openCode: bin}
	a := AccountForTest(1)
	if err := w.Reconcile(t.Context(), Census{Boot: a.Boot, Installation: a.Installation, Before: time.Now(), Owners: map[int64]string{a.User: a.Identity}}); err != nil {
		t.Fatal(err)
	}
	return w, a
}

func TestAskSettingsDenyExecuteAndAllowAllDoesNot(t *testing.T) {
	var ask, allow openCodeSettings
	if err := json.Unmarshal([]byte(openCodeSettingsFor(Ask)), &ask); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(openCodeSettingsFor(AllowAll)), &allow); err != nil {
		t.Fatal(err)
	}
	deny := openCodeRule{Action: "execute", Resource: "*", Effect: "deny"}
	last := func(rules []openCodeRule) openCodeRule { return rules[len(rules)-1] }
	if last(ask.Permissions) != deny || len(ask.Agents) != len(openCodeAgents) {
		t.Fatalf("top level: %+v", ask)
	}
	for name, a := range ask.Agents {
		if last(a.Permissions) != deny {
			t.Errorf("agent %s does not deny execute: %+v", name, a.Permissions)
		}
	}
	for _, rules := range append([][]openCodeRule{allow.Permissions}, func() [][]openCodeRule {
		var out [][]openCodeRule
		for _, a := range allow.Agents {
			out = append(out, a.Permissions)
		}
		return out
	}()...) {
		for _, r := range rules {
			if r.Effect == "deny" {
				t.Fatalf("an allow_all turn has a deny rule: %+v", rules)
			}
		}
	}
}

func TestOpenCodeAvailabilityFollowsItsBinary(t *testing.T) {
	w, _ := newFixtureWorker(t)
	if !w.Available(openCode) {
		t.Fatal("OpenCode is unavailable with its binary")
	}
	rec := httptest.NewRecorder()
	w.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/available", nil))
	var listed map[CLI]bool
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil || !listed[openCode] {
		t.Fatalf("the worker's list: %s, %v", rec.Body.String(), err)
	}
	delete(w.cfg.Bins, openCode)
	rec = httptest.NewRecorder()
	w.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/available", nil))
	listed = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil || listed[openCode] || w.Available(openCode) {
		t.Fatalf("without the binary: %s, %v", rec.Body.String(), err)
	}
}

func TestATurnSpecForOpenCodeNamesNoNewSessionAndNoSharedSlot(t *testing.T) {
	a := AccountForTest(1)
	base := TurnSpec{ID: "t", User: a.User, Identity: a.Identity, Boot: a.Boot, Installation: a.Installation, CLI: openCode, Conversation: 1, Prompt: "hi", Permissions: Ask}
	cases := []struct {
		name   string
		change func(*TurnSpec)
		ok     bool
	}{
		{"a new turn with no session", func(*TurnSpec) {}, true},
		{"a new turn that names a session", func(s *TurnSpec) { s.Session = "ses_x" }, false},
		{"a resumed turn", func(s *TurnSpec) { s.Session, s.Resume = "ses_x", true }, true},
		{"a resumed turn with no session", func(s *TurnSpec) { s.Resume = true }, false},
		{"a shared slot", func(s *TurnSpec) {
			s.Slot, s.Proxy = "s5", &Proxy{URL: "http://127.0.0.1:9", Token: strings.Repeat("a", 16)}
		}, false},
		{"a numbered slot", func(s *TurnSpec) { s.Slot = "2" }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := base
			tc.change(&spec)
			if err := spec.check(); (err == nil) != tc.ok {
				t.Fatalf("check = %v, want ok=%v", err, tc.ok)
			}
		})
	}
	if CLI("opencode").Valid() {
		t.Fatal("OpenCode is a valid account CLI")
	}
}

func postTurn(t *testing.T, w *Worker, a cliowner.Account, spec TurnSpec) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/turns", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Taskto-Identity", a.Identity)
	req.Header.Set("X-Taskto-Boot", a.Boot)
	req.Header.Set("X-Taskto-Installation", a.Installation)
	rec := httptest.NewRecorder()
	w.Handler().ServeHTTP(rec, req)
	return rec
}

func TestTheWorkersTurnRouteStartsAnOpenCodeTurnAndRefusesASharedSlot(t *testing.T) {
	w, a := newFixtureWorker(t)
	spec := TurnSpec{ID: "routed", User: a.User, Identity: a.Identity, Boot: a.Boot, Installation: a.Installation, CLI: openCode, Conversation: 7, Prompt: "first", Permissions: Ask}
	if rec := postTurn(t, w, a, spec); rec.Code != http.StatusOK {
		t.Fatalf("an OpenCode turn: %d %s", rec.Code, rec.Body.String())
	}
	turn, ok := w.TurnOf(a, "routed")
	if !ok {
		t.Fatal("the turn is not on the worker")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	if ask := waitOpenCodeEvent(t, ctx, turn, EventPermission); ask.Permission == nil {
		t.Fatalf("the turn asked nothing: %+v", ask)
	}
	w.StopTurnOf(a, "routed")
	waitOpenCodeEvent(t, ctx, turn, EventDone)

	spec.ID, spec.Slot = "shared", "s5"
	if rec := postTurn(t, w, a, spec); rec.Code != http.StatusBadRequest {
		t.Fatalf("a shared slot: %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := w.TurnOf(a, "shared"); ok {
		t.Fatal("a turn on a shared OpenCode slot started")
	}
}

func TestTwoConversationsOfOneOpenCodeSlotRunOneAtATime(t *testing.T) {
	w, a := newFixtureWorker(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	spec := TurnSpec{ID: "one", User: a.User, Identity: a.Identity, Boot: a.Boot, Installation: a.Installation, CLI: openCode, Conversation: 7, Prompt: "first", Permissions: Ask}
	first, _, err := w.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	ask := waitOpenCodeEvent(t, ctx, first, EventPermission)
	spec.ID, spec.Conversation = "two", 8
	second, _, err := w.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitOpenCodeEvent(t, ctx, second, EventNotice)
	if pending := w.Permissions(a, 8); len(pending) != 0 {
		t.Fatalf("the second conversation's turn ran beside the first on one slot: %+v", pending)
	}
	if err := w.Answer(a, 7, ask.Permission.ID, true); err != nil {
		t.Fatal(err)
	}
	waitOpenCodeEvent(t, ctx, first, EventDone)
	waitOpenCodeEvent(t, ctx, second, EventPermission)
	w.StopTurnOf(a, "two")
	waitOpenCodeEvent(t, ctx, second, EventDone)
}
