package conversations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

const fileText = "quarterly forecast kept in the cloud drive"

var fileTools = []string{"read_file", "search_files"}

func fileResult(id int, tool string) map[string]any {
	return map[string]any{"id": id, "kind": "pi.tool-result", "model": []any{
		map[string]any{"role": "toolResult", "toolCallId": "f1", "toolName": tool, "isError": false,
			"content": []any{textPart(fileText)}, "details": map[string]any{"preview": fileText}},
	}}
}

func entryLine(v map[string]any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestAViewerNeverReceivesWhatAFileSourceToolReturned(t *testing.T) {
	for _, tool := range fileTools {
		t.Run(tool, func(t *testing.T) {
			reads := readAsViewer(t, func(id int) map[string]any { return fileResult(id, tool) })
			reads.each(func(where, body string) {
				if strings.Contains(body, fileText) {
					t.Fatalf("the viewer's %s carries the file's text: %s", where, body)
				}
				if !strings.Contains(body, `"id"`) {
					t.Fatalf("the viewer's %s lost the entry itself: %s", where, body)
				}
			})
		})
	}
}

func TestAViewerKeepsTheResultsOfOtherTools(t *testing.T) {
	reads := readAsViewer(t, func(id int) map[string]any {
		entry := fileResult(id, "search")
		return entry
	})
	reads.each(func(where, body string) {
		if !strings.Contains(body, fileText) {
			t.Fatalf("the viewer's %s lost another tool's result: %s", where, body)
		}
	})
}

func TestAViewerNeverReceivesTheLiveOutputOfAFileSourceTool(t *testing.T) {
	e, srv, owner, ws, conv := newStreamEnv(t)
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, conv.ID, reader)
	e.svc.heartbeat = time.Hour
	e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }

	live := map[string]any{"pi.live": map[string]any{"tools": []any{liveSlot("read_file", "r1"), liveSlot("pause_safe", "p1")}}}
	snapshot := line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{}, "docs": live}})
	secret := appendOutput(0, fileText)
	progress := appendOutput(1, "waited 200ms\n")

	mine := owner.openEvents(srv, ws, conv.ID)
	theirs := reader.openEvents(srv, ws, conv.ID)
	ownerWatch, readerWatch := e.rt.watch(t, 0), e.rt.watch(t, 1)
	for _, l := range []string{snapshot, secret, progress} {
		ownerWatch.send(t, l)
		readerWatch.send(t, l)
		ownerGot, readerGot := mine.next().data, theirs.next().data
		if ownerGot != l {
			t.Fatalf("the owner's stream changed %s into %s", l, ownerGot)
		}
		if strings.Contains(readerGot, fileText) {
			t.Fatalf("the viewer's stream carries the file's text: %s", readerGot)
		}
		if l == progress && readerGot != l {
			t.Fatalf("the viewer lost another tool's progress: sent %s, got %s", l, readerGot)
		}
	}
}

func TestAConversationThatReadAFileSourceCannotBeShared(t *testing.T) {
	for _, tool := range fileTools {
		t.Run(tool, func(t *testing.T) {
			c := newCitationEnv(t)
			reader := c.invite(c.owner, c.ws, "reader@example.com")
			current := c.owner.create(c.ws, nil)
			c.transcript(current, entryLine(fileResult(1, tool)))

			c.refuseShare(current, reader)
			if n := c.memberCount(current); n != 0 {
				t.Fatalf("%d people were added to a conversation that read a file source", n)
			}
			available := decode[ShareAvailability](t, c.owner.expect(http.StatusOK, http.MethodGet, path(c.ws, fmt.Sprintf("/%d/share-availability", current.ID)), nil))
			if !available.PrivateAttachments {
				t.Fatal("the share dialog isn't told the conversation holds a file source's content")
			}
		})
	}
}

func TestAConversationThatOnlyListedFileSourcesCanBeShared(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)
	c.transcript(current, entryLine(fileResult(1, "list_file_sources")), entryLine(fileResult(2, "search")))

	c.owner.expect(http.StatusOK, http.MethodPut, path(c.ws, fmt.Sprintf("/%d/members/%d", current.ID, reader.id)), map[string]any{"role": "viewer"})
}

func TestAConversationThatReadAFileSourceCannotBePublishedOrCopied(t *testing.T) {
	for _, tool := range fileTools {
		t.Run(tool, func(t *testing.T) {
			c := newCitationEnv(t)
			current := c.owner.create(c.ws, nil)
			c.transcript(current,
				`{"id":1,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":"what does the forecast say"}]}`,
				entryLine(fileResult(2, tool)),
				`{"id":3,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"the forecast is up"}]}]}`)

			p, err := c.svc.PublicSource(t.Context(), c.ws, c.owner.id, current.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := c.svc.PublicText(t.Context(), p); err == nil {
				t.Fatalf("a conversation that read a file source was published: %+v", got)
			} else if !strings.Contains(err.Error(), "private") {
				t.Fatalf("publish refused for another reason: %v", err)
			}

			reader := c.invite(c.owner, c.ws, "reader@example.com")
			c.addViewer(current, reader)
			reader.expectCode(http.StatusConflict, "conversation_private_attachments", http.MethodPost, path(c.ws, fmt.Sprintf("/%d/copy", current.ID)), struct{}{})
		})
	}
}
