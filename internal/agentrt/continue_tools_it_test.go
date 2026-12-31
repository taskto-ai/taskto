package agentrt

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAContinueSetsTheToolsAndTheNotesOfTheChatAgain(t *testing.T) {
	dir, err := os.MkdirTemp("", "tt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "tools.sock")
	var notes, proposals atomic.Int64
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/memory":
			notes.Add(1)
		case "/tools/propose_memory":
			proposals.Add(1)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"text": ""})
	})}
	go func() { _ = server.Serve(l) }()
	t.Cleanup(func() { _ = server.Close() })
	s := startSidecar(t, append(twoScriptModels(t), "TASKTO_AGENT_TOOLS_SOCKET="+socket)...)
	tools := func(memory bool, hidden ...string) ContinueOption {
		return func(b *ContinueBody) { b.DeniedClasses, b.HiddenTools, b.Memory = []string{}, hidden, &memory }
	}
	for name, c := range map[string]struct {
		before Input
		then   ContinueOption
		offers bool
	}{
		"from offered to hidden": {Input{Memory: new(true)}, tools(false, "propose_memory"), false},
		"from hidden to offered": {Input{HiddenTools: []string{"propose_memory"}, Memory: new(false)}, tools(true), true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := ctxFor(t)
			conv, err := s.client.CreateConversation(ctx)
			if err != nil {
				t.Fatal(err)
			}
			c.before.Content, c.before.Capability, c.before.DeniedClasses = "fail:script", "ttc1.41.mac", []string{}
			wait := func(sub int64, err error) {
				t.Helper()
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if _, err := s.client.Wait(ctx, sub); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
			wait(s.client.Submit(ctx, conv, c.before))
			notes.Store(0)
			proposals.Store(0)
			sub, _, err := s.client.Continue(ctx, conv, freshAttempt(), revisionOf(t, s.client, conv), backupModel, lastEntryID(t, s.client, conv), c.then)
			wait(sub, err)
			if (notes.Load() > 0) != c.offers {
				t.Errorf("%s: the notes were asked for %d times", name, notes.Load())
			}
			wait(s.client.Submit(ctx, conv, Input{Content: `tool:propose_memory {"text":"Prefers tables"}`}))
			if (proposals.Load() > 0) != c.offers {
				t.Errorf("%s: the tool ran %d times", name, proposals.Load())
			}
		})
	}
	ctx := ctxFor(t)
	conv, err := s.client.CreateConversation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for name, opt := range map[string]ContinueOption{
		"an unknown tool":        tools(false, "no_such_tool"),
		"hidden without classes": func(b *ContinueBody) { b.HiddenTools = []string{"propose_memory"} },
		"an unknown class":       func(b *ContinueBody) { b.DeniedClasses = []string{"magic"} },
	} {
		if _, _, err := s.client.Continue(ctx, conv, freshAttempt(), revisionOf(t, s.client, conv), backupModel, 1, opt); err == nil || !strings.Contains(err.Error(), "400") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
