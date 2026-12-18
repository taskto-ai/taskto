package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/conversations"
)

func (w *world) ownerOnlyContent(conv int64) bool {
	w.t.Helper()
	return w.insert(`SELECT owner_only_content FROM conversations WHERE id = ?`, conv) == 1
}

func TestFileToolsStayOffInAConversationAnyoneElseCanRead(t *testing.T) {
	w := newWorld(t)
	probe := &fileToolsProbe{}
	w.tools.o.FileService = probe
	calls := map[string]map[string]any{
		"list_file_sources": {},
		"search_files":      {"integration": 7, "query": "plan"},
		"read_file":         {"ref": "drive:7:abc"},
	}

	w.share(w.aliceConv, w.bob, "viewer")
	for name, args := range calls {
		code, out := w.call(w.aliceConv, name, args)
		if code != http.StatusForbidden || out["code"] != "conversation_file_sources_private" {
			t.Errorf("%s in a conversation shared to read = %d %v, want 403 conversation_file_sources_private", name, code, out)
		}
	}
	if probe.workspace != 0 || probe.user != 0 || probe.readID != "" {
		t.Fatalf("the file source was reached for a conversation others read: %+v", probe)
	}
	if w.ownerOnlyContent(w.aliceConv) {
		t.Fatal("a refused call marked the conversation")
	}

	w.exec(`DELETE FROM conversation_members WHERE conversation_id = ?`, w.aliceConv)
	for name, args := range calls {
		w.ok(w.aliceConv, name, args)
	}
}

func TestFileToolsKeepTheirOwnerWhenNobodyElseReadsTheConversation(t *testing.T) {
	w := newWorld(t)
	probe := &fileToolsProbe{}
	w.tools.o.FileService = probe

	w.ok(w.bobConv, "read_file", map[string]any{"ref": "drive:7:abc"})
	if probe.user != w.bob || probe.workspace != w.one {
		t.Fatalf("the read went through %+v, want the conversation's own owner", probe)
	}
}

type sharingFileProbe struct {
	fileToolsProbe
	share func()
}

func (p *sharingFileProbe) ReadFile(ctx context.Context, workspace, integration, user int64, id string) (string, error) {
	p.share()
	return p.fileToolsProbe.ReadFile(ctx, workspace, integration, user, id)
}

func TestAFileReadIsDroppedWhenTheConversationIsSharedWhileItRuns(t *testing.T) {
	w := newWorld(t)
	w.tools.o.FileService = &sharingFileProbe{share: func() { w.share(w.aliceConv, w.bob, "viewer") }}

	code, out := w.call(w.aliceConv, "read_file", map[string]any{"ref": "drive:7:abc"})
	if code != http.StatusForbidden || out["code"] != "conversation_file_sources_private" || out["content"] != nil {
		t.Fatalf("a read that finished after the share = %d %v, want 403 conversation_file_sources_private and no content", code, out)
	}
	if w.ownerOnlyContent(w.aliceConv) {
		t.Fatal("a read that was dropped marked the conversation")
	}
}

func TestASuccessfulFileReadMarksTheConversationOverEveryTransport(t *testing.T) {
	for name, args := range map[string]map[string]any{
		"read_file":    {"ref": "drive:7:abc"},
		"search_files": {"integration": 7, "query": "plan"},
	} {
		t.Run(name+" through the sidecar's route", func(t *testing.T) {
			w := newWorld(t)
			w.tools.o.FileService = &fileToolsProbe{}
			w.ok(w.aliceConv, name, args)
			if !w.ownerOnlyContent(w.aliceConv) {
				t.Fatal("the conversation isn't marked")
			}
		})
		t.Run(name+" through MCP", func(t *testing.T) {
			w := newWorld(t)
			w.tools.o.FileService = &fileToolsProbe{}
			raw, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.tools.Call(t.Context(), Caller{Workspace: w.one, User: w.alice, Conversation: w.aliceConv}, name, raw); err != nil {
				t.Fatal(err)
			}
			if !w.ownerOnlyContent(w.aliceConv) {
				t.Fatal("the conversation isn't marked")
			}
		})
	}
}

func TestAListOfFileSourcesLeavesNoMarker(t *testing.T) {
	w := newWorld(t)
	w.tools.o.FileService = &fileToolsProbe{}
	w.ok(w.aliceConv, "list_file_sources", map[string]any{})
	if w.ownerOnlyContent(w.aliceConv) {
		t.Fatal("a list of sources marked the conversation")
	}
}

func TestAMarkedConversationCannotGainAReader(t *testing.T) {
	w := newWorld(t)
	w.tools.o.FileService = &fileToolsProbe{}
	w.ok(w.aliceConv, "read_file", map[string]any{"ref": "drive:7:abc"})
	if _, err := w.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, w.aliceConv, w.bob, w.alice); err == nil {
		t.Fatal("a marked conversation was shared")
	}
}

func TestPersonalBrowserReadsStayOffInAConversationAnyoneElseCanRead(t *testing.T) {
	for _, name := range []string{"browser_tabs", "browser_snapshot"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			rec := &browserRecorder{}
			w.tools.o.Browser = rec
			args := map[string]any{"tab": "T1"}

			w.share(w.aliceConv, w.bob, "viewer")
			for _, personal := range []map[string]any{args, {"tab": "T1", "browser": "personal"}} {
				code, out := w.call(w.aliceConv, name, personal)
				if code != http.StatusForbidden || out["code"] != "conversation_browser_private" {
					t.Fatalf("%s %v = %d %v, want 403 conversation_browser_private", name, personal, code, out)
				}
			}
			if len(rec.calls) != 0 {
				t.Fatalf("the personal browser was reached: %v", rec.calls)
			}
			if w.ownerOnlyContent(w.aliceConv) {
				t.Fatal("a refused call marked the conversation")
			}
			w.ok(w.aliceConv, name, map[string]any{"tab": "T1", "browser": "testing"})
			if len(rec.calls) != 1 || w.ownerOnlyContent(w.aliceConv) {
				t.Fatalf("the testing browser was refused or marked the conversation: %v", rec.calls)
			}
		})
	}
}

func TestAPersonalBrowserReadMarksTheConversation(t *testing.T) {
	for _, name := range []string{"browser_tabs", "browser_snapshot"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.tools.o.Browser = &browserRecorder{}
			w.ok(w.aliceConv, name, map[string]any{"tab": "T1"})
			if !w.ownerOnlyContent(w.aliceConv) {
				t.Fatal("the conversation isn't marked")
			}
		})
	}
}

func TestBrowserActionsThatReadNothingNeedNoMarker(t *testing.T) {
	w := newWorld(t)
	w.tools.o.Browser = &browserRecorder{}
	w.share(w.aliceConv, w.bob, "viewer")
	w.ok(w.aliceConv, "browser_open", map[string]any{"url": "https://example.com"})
	if w.ownerOnlyContent(w.aliceConv) {
		t.Fatal("an action that returns no page marked the conversation")
	}
}

func TestAFileToolOverMCPWaitsForAChangeOfWhoReadsTheConversation(t *testing.T) {
	w := newWorld(t)
	probe := &fileToolsProbe{}
	w.tools.o.FileService = probe
	w.tools.o.Gate = conversations.NewGate()
	release, err := w.tools.o.Gate.Change(t.Context(), w.aliceConv)
	if err != nil {
		t.Fatal(err)
	}
	waiting, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	caller := Caller{Workspace: w.one, User: w.alice, Conversation: w.aliceConv}
	args := json.RawMessage(`{"ref":"drive:7:abc"}`)

	var refused *Refusal
	if _, err := w.tools.Call(waiting, caller, "read_file", args); !errors.As(err, &refused) || refused.Status != http.StatusServiceUnavailable {
		t.Fatalf("a read while the conversation's readers change = %v, want 503", err)
	}
	if probe.user != 0 || w.ownerOnlyContent(w.aliceConv) {
		t.Fatalf("the file source was reached during the change: %+v", probe)
	}
	release()
	if _, err := w.tools.Call(t.Context(), caller, "read_file", args); err != nil {
		t.Fatal(err)
	}
}
