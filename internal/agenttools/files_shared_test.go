package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/integrations"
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

var browserPageCalls = map[string]map[string]any{
	"browser_tabs":     {},
	"browser_open":     {"url": "https://example.com"},
	"browser_navigate": {"tab": "T1", "url": "https://example.com"},
	"browser_snapshot": {"tab": "T1"},
	"browser_click":    {"tab": "T1", "ref": "e1"},
	"browser_type":     {"tab": "T1", "ref": "e1", "text": "hello"},
	"browser_press":    {"tab": "T1", "key": "Enter"},
	"browser_help":     {"tab": "T1", "reason": "login", "message": "sign in"},
}

func withBrowser(args map[string]any, kind string) map[string]any {
	out := map[string]any{"browser": kind}
	maps.Copy(out, args)
	return out
}

func TestEveryPersonalBrowserToolThatReturnsAPageStaysOffInAConversationAnyoneElseCanRead(t *testing.T) {
	for name, args := range browserPageCalls {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			rec := &browserRecorder{}
			w.tools.o.Browser = rec

			w.share(w.aliceConv, w.bob, "viewer")
			variants := []map[string]any{args}
			if name != "browser_help" {
				variants = append(variants, withBrowser(args, "personal"))
			}
			for _, personal := range variants {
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
			if name != "browser_help" {
				w.ok(w.aliceConv, name, withBrowser(args, "testing"))
				if len(rec.calls) != 1 || w.ownerOnlyContent(w.aliceConv) {
					t.Fatalf("the testing browser was refused or marked the conversation: %v", rec.calls)
				}
			}
		})
	}
}

func TestEveryPersonalBrowserToolThatReturnsAPageMarksTheConversation(t *testing.T) {
	for name, args := range browserPageCalls {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.tools.o.Browser = &browserRecorder{}
			w.ok(w.aliceConv, name, args)
			if !w.ownerOnlyContent(w.aliceConv) {
				t.Fatal("the conversation isn't marked")
			}
		})
	}
}

func TestTheTestingBrowserNeverMarksTheConversation(t *testing.T) {
	for name, args := range browserPageCalls {
		if name == "browser_help" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.tools.o.Browser = &browserRecorder{}
			w.ok(w.aliceConv, name, withBrowser(args, "testing"))
			if w.ownerOnlyContent(w.aliceConv) {
				t.Fatal("the testing browser marked the conversation")
			}
		})
	}
}

func TestClosingATabReturnsNoPageAndNeedsNoMark(t *testing.T) {
	w := newWorld(t)
	rec := &browserRecorder{}
	w.tools.o.Browser = rec
	w.share(w.aliceConv, w.bob, "viewer")
	w.ok(w.aliceConv, "browser_close", map[string]any{"tab": "T1"})
	if len(rec.calls) != 1 || w.ownerOnlyContent(w.aliceConv) {
		t.Fatalf("closing a tab: calls %v, marked %v", rec.calls, w.ownerOnlyContent(w.aliceConv))
	}
}

type bigBrowser struct{}

func (bigBrowser) Call(context.Context, int64, int64, int64, string, json.RawMessage) (any, error) {
	return map[string]any{"tabs": strings.Repeat("title ", 20<<10)}, nil
}

type bigFiles struct{ fileToolsProbe }

func (*bigFiles) SearchFiles(context.Context, int64, int64, int64, string, string) (integrations.FileList, error) {
	items := make([]integrations.FileItem, 4000)
	for i := range items {
		items[i] = integrations.FileItem{ID: strings.Repeat("i", 40), Name: strings.Repeat("n", 40)}
	}
	return integrations.FileList{Items: items}, nil
}

func TestAnOversizeResultLeavesNoMark(t *testing.T) {
	cases := map[string]struct {
		setup func(*world)
		tool  string
		args  map[string]any
	}{
		"a personal tab list": {func(w *world) { w.tools.o.Browser = bigBrowser{} }, "browser_tabs", map[string]any{}},
		"a file search":       {func(w *world) { w.tools.o.FileService = &bigFiles{} }, "search_files", map[string]any{"integration": 7, "query": "plan"}},
	}
	for name, tc := range cases {
		t.Run(name+" through the sidecar's route", func(t *testing.T) {
			w := newWorld(t)
			tc.setup(w)
			if code, out := w.call(w.aliceConv, tc.tool, tc.args); code != http.StatusRequestEntityTooLarge {
				t.Fatalf("an oversize result = %d %v, want 413", code, out)
			}
			if w.ownerOnlyContent(w.aliceConv) {
				t.Fatal("a result that was refused marked the conversation")
			}
			w.share(w.aliceConv, w.bob, "viewer")
		})
		t.Run(name+" through MCP", func(t *testing.T) {
			w := newWorld(t)
			tc.setup(w)
			raw, err := json.Marshal(tc.args)
			if err != nil {
				t.Fatal(err)
			}
			var refused *Refusal
			if _, err := w.tools.Call(t.Context(), Caller{Workspace: w.one, User: w.alice, Conversation: w.aliceConv}, tc.tool, raw); !errors.As(err, &refused) || refused.Status != http.StatusRequestEntityTooLarge {
				t.Fatalf("an oversize result = %v, want 413", err)
			}
			if w.ownerOnlyContent(w.aliceConv) {
				t.Fatal("a result that was refused marked the conversation")
			}
			w.share(w.aliceConv, w.bob, "viewer")
		})
	}
}

type sharingBrowser struct {
	browserRecorder
	share func()
}

func (b *sharingBrowser) Call(ctx context.Context, workspace, user, conversation int64, name string, args json.RawMessage) (any, error) {
	b.share()
	return b.browserRecorder.Call(ctx, workspace, user, conversation, name, args)
}

func TestAPersonalBrowserResultIsDroppedWhenTheConversationIsSharedWhileItRuns(t *testing.T) {
	for name, args := range browserPageCalls {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.tools.o.Browser = &sharingBrowser{share: func() { w.share(w.aliceConv, w.bob, "viewer") }}
			code, out := w.call(w.aliceConv, name, args)
			if code != http.StatusForbidden || out["code"] != "conversation_browser_private" || out["ok"] != nil {
				t.Fatalf("%s that finished after the share = %d %v, want 403 conversation_browser_private and no result", name, code, out)
			}
			if w.ownerOnlyContent(w.aliceConv) {
				t.Fatal("a result that was dropped marked the conversation")
			}
		})
	}
}

type sharingSourcesProbe struct {
	fileToolsProbe
	share func()
}

func (p *sharingSourcesProbe) FileSources(ctx context.Context, workspace, user int64) ([]integrations.FileSource, error) {
	p.share()
	return p.fileToolsProbe.FileSources(ctx, workspace, user)
}

func TestAListOfSourcesIsDroppedWhenTheConversationIsSharedWhileItRuns(t *testing.T) {
	w := newWorld(t)
	w.tools.o.FileService = &sharingSourcesProbe{share: func() { w.share(w.aliceConv, w.bob, "viewer") }}
	code, out := w.call(w.aliceConv, "list_file_sources", map[string]any{})
	if code != http.StatusForbidden || out["code"] != "conversation_file_sources_private" || out["sources"] != nil {
		t.Fatalf("a list that finished after the share = %d %v, want 403 conversation_file_sources_private and no sources", code, out)
	}
}

func TestAMarkIsRefusedForAConversationThatIsNoLongerActiveAndForAnotherUser(t *testing.T) {
	for name, change := range map[string]string{
		"archived": `UPDATE conversations SET archived_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`,
		"trashed":  `UPDATE conversations SET trashed_at = 1 WHERE id = ?`,
		"held":     `UPDATE conversations SET tools_held = 1 WHERE id = ?`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			ok, err := conversations.MarkOwnerOnly(t.Context(), w.db, conversations.Principal{Conversation: w.aliceConv, Workspace: w.one, User: w.alice})
			if err != nil || !ok {
				t.Fatalf("marking an active conversation = %v, %v", ok, err)
			}
			w.exec(`UPDATE conversations SET owner_only_content = 0 WHERE id = ?`, w.aliceConv)
			w.exec(change, w.aliceConv)
			if ok, err := conversations.MarkOwnerOnly(t.Context(), w.db, conversations.Principal{Conversation: w.aliceConv, Workspace: w.one, User: w.alice}); err != nil || ok {
				t.Fatalf("marking a %s conversation = %v, %v", name, ok, err)
			}
			if ok, err := conversations.MarkOwnerOnly(t.Context(), w.db, conversations.Principal{Conversation: w.aliceConv, Workspace: w.one, User: w.bob}); err != nil || ok {
				t.Fatalf("marking for another user = %v, %v", ok, err)
			}
		})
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
