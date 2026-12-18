package agenttools

import (
	"context"
	"net/http"
	"testing"
)

func TestFileToolsStayOffInAConversationAnyoneElseCanRead(t *testing.T) {
	w := newWorld(t)
	probe := &fileToolsProbe{}
	w.tools.o.FileService = probe
	calls := map[string]map[string]any{
		"list_file_sources": {},
		"search_files":      {"integration": 7, "query": "plan"},
		"read_file":         {"ref": "drive:7:abc"},
	}

	for name, args := range calls {
		w.ok(w.aliceConv, name, args)
	}
	probe.workspace, probe.user, probe.readID = 0, 0, ""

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
}
