package conversations

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

const fileText = "quarterly forecast kept in the cloud drive"

var fileTools = []string{"read_file", "search_files"}

var ownerOnlyTools = []string{"read_file", "search_files", "browser_tabs", "browser_open", "browser_navigate",
	"browser_snapshot", "browser_click", "browser_type", "browser_press", "browser_help",
	"search_mail", "read_mail", "list_calendar_events"}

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
	for _, tool := range ownerOnlyTools {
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
		return fileResult(id, "app_guide")
	})
	reads.each(func(where, body string) {
		if !strings.Contains(body, fileText) {
			t.Fatalf("the viewer's %s lost another tool's result: %s", where, body)
		}
	})
}

func TestAViewerNeverReceivesTheLiveOutputOfAFileSourceTool(t *testing.T) {
	for _, tool := range ownerOnlyTools {
		t.Run(tool, func(t *testing.T) { viewerNeverReceivesLiveOutput(t, tool) })
	}
}

func viewerNeverReceivesLiveOutput(t *testing.T, tool string) {
	e, srv, owner, ws, conv := newStreamEnv(t)
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, conv.ID, reader)
	e.svc.heartbeat = time.Hour
	e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }

	live := map[string]any{"pi.live": map[string]any{"tools": []any{liveSlot(tool, "r1"), liveSlot("pause_safe", "p1")}}}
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

			c.refusePublication(current)

			reader := c.invite(c.owner, c.ws, "reader@example.com")
			c.addViewer(current, reader)
			reader.expectCode(http.StatusConflict, "conversation_private_attachments", http.MethodPost, path(c.ws, fmt.Sprintf("/%d/copy", current.ID)), struct{}{})
		})
	}
}

func (c citationEnv) refusePublication(conv Conversation) {
	c.t.Helper()
	p, err := c.svc.PublicSource(c.t.Context(), c.ws, c.owner.id, conv.ID)
	if err != nil {
		c.t.Fatal(err)
	}
	got, err := c.svc.PublicText(c.t.Context(), p)
	var refused *apierr.Error
	if !errors.As(err, &refused) || refused.Status != http.StatusConflict || refused.Code != apierr.CodeConversationPrivateAttachments {
		c.t.Fatalf("publishing a conversation that holds owner-only content = %+v, %v, want 409 conversation_private_attachments", got, err)
	}
}

func (c citationEnv) mark(conv Conversation) {
	c.t.Helper()
	if marked, err := MarkOwnerOnly(c.t.Context(), c.db, Principal{Conversation: conv.ID, Workspace: conv.WorkspaceID, User: c.owner.id}); err != nil || !marked {
		c.t.Fatalf("marking the conversation = %v, %v", marked, err)
	}
}

func refusedFileResult(id int, tool string) map[string]any {
	entry := fileResult(id, tool)
	result := entry["model"].([]any)[0].(map[string]any)
	result["isError"] = true
	result["content"] = []any{textPart("error: file sources are off in a conversation that anyone else can read")}
	delete(result, "details")
	return entry
}

func TestARefusedFileToolCallDoesNotBlockSharing(t *testing.T) {
	for _, tool := range fileTools {
		t.Run(tool, func(t *testing.T) {
			c := newCitationEnv(t)
			reader := c.invite(c.owner, c.ws, "reader@example.com")
			current := c.owner.create(c.ws, nil)
			c.transcript(current, entryLine(refusedFileResult(1, tool)))
			member := path(c.ws, fmt.Sprintf("/%d/members/%d", current.ID, reader.id))

			c.owner.expect(http.StatusOK, http.MethodPut, member, map[string]any{"role": "viewer"})
			c.owner.expect(http.StatusOK, http.MethodPut, member, map[string]any{"role": "participant"})
			c.owner.expect(http.StatusOK, http.MethodPut, member, map[string]any{"role": "viewer"})
			available := decode[ShareAvailability](t, c.owner.expect(http.StatusOK, http.MethodGet, path(c.ws, fmt.Sprintf("/%d/share-availability", current.ID)), nil))
			if available.PrivateAttachments {
				t.Fatal("a refused call is reported as private content")
			}
		})
	}
}

func TestARefusedFileToolCallDoesNotBlockPublishingOrCopying(t *testing.T) {
	c := newCitationEnv(t)
	current := c.owner.create(c.ws, nil)
	c.transcript(current,
		`{"id":1,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":"what does the forecast say"}]}`,
		entryLine(refusedFileResult(2, "read_file")),
		`{"id":3,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"I can't read it here"}]}]}`)

	p, err := c.svc.PublicSource(t.Context(), c.ws, c.owner.id, current.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.svc.PublicText(t.Context(), p); err != nil {
		t.Fatalf("a refused call blocked publishing: %v", err)
	}
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	c.addViewer(current, reader)
	reader.expect(http.StatusCreated, http.MethodPost, path(c.ws, fmt.Sprintf("/%d/copy", current.ID)), struct{}{})
}

func TestTheMarkOfAFileOrBrowserReadStopsSharingPublishingAndCopying(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)
	c.transcript(current)
	c.mark(current)

	c.refuseShare(current, reader)
	if n := c.memberCount(current); n != 0 {
		t.Fatalf("%d people were added to a marked conversation", n)
	}
	available := decode[ShareAvailability](t, c.owner.expect(http.StatusOK, http.MethodGet, path(c.ws, fmt.Sprintf("/%d/share-availability", current.ID)), nil))
	if !available.PrivateAttachments {
		t.Fatal("the share dialog isn't told the conversation is marked")
	}
	c.refusePublication(current)
}

func TestAMarkedConversationCannotBeCopiedByAReader(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)
	c.transcript(current, `{"id":1,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":"hello"}]}`)
	c.addViewer(current, reader)
	if _, err := c.db.Exec(`DROP TRIGGER conversation_members_refuse_owner_only_content`); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(`UPDATE conversations SET owner_only_content = 1 WHERE id = ?`, current.ID); err != nil {
		t.Fatal(err)
	}
	reader.expectCode(http.StatusConflict, "conversation_private_attachments", http.MethodPost, path(c.ws, fmt.Sprintf("/%d/copy", current.ID)), struct{}{})
}

func TestAShareWaitsForAToolCallInFlightAndIsRefusedOnceItMarked(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)
	c.transcript(current)
	member := path(c.ws, fmt.Sprintf("/%d/members/%d", current.ID, reader.id))

	release, err := c.svc.gate.Use(t.Context(), current.ID)
	if err != nil {
		t.Fatal(err)
	}
	c.svc.admitLimit = 30 * time.Millisecond
	c.owner.expectCode(http.StatusConflict, "conversation_busy", http.MethodPut, member, map[string]any{"role": "viewer"})
	if n := c.memberCount(current); n != 0 {
		t.Fatalf("a share went through while a tool call was in flight: %d members", n)
	}

	c.svc.admitLimit = 10 * time.Second
	var wg sync.WaitGroup
	wg.Add(1)
	var code int
	var body string
	go func() {
		defer wg.Done()
		rec := c.owner.do(http.MethodPut, member, map[string]any{"role": "viewer"})
		code, body = rec.Code, rec.Body.String()
	}()
	time.Sleep(100 * time.Millisecond)
	c.mark(current)
	release()
	wg.Wait()
	if code != http.StatusConflict || !strings.Contains(body, `"code":"conversation_private_attachments"`) {
		t.Fatalf("the share that waited = %d %s, want 409 conversation_private_attachments", code, body)
	}
	if n := c.memberCount(current); n != 0 {
		t.Fatalf("%d people were added to a conversation marked while the share waited", n)
	}
}

func TestAMarkCannotBeSetOnAConversationOthersAlreadyRead(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)
	c.addViewer(current, reader)
	if marked, err := MarkOwnerOnly(t.Context(), c.db, Principal{Conversation: current.ID, Workspace: current.WorkspaceID, User: c.owner.id}); err != nil || marked {
		t.Fatalf("marking a conversation with a reader = %v, %v", marked, err)
	}
}

func compactionEntry(id int) map[string]any {
	return map[string]any{"id": id, "kind": "pi.compaction",
		"model": []any{map[string]any{"role": "user", "content": "summary of the earlier work: " + fileText}},
		"data":  map[string]any{"summary": fileText}}
}

func TestAViewerNeverReceivesACompactionSummary(t *testing.T) {
	reads := readAsViewer(t, compactionEntry)
	reads.each(func(where, body string) {
		if strings.Contains(body, fileText) {
			t.Fatalf("the viewer's %s carries the compaction summary: %s", where, body)
		}
		if !strings.Contains(body, "pi.compaction") {
			t.Fatalf("the viewer's %s lost the compaction entry itself: %s", where, body)
		}
	})
}

func TestACompactionSummaryNeverReachesAReaderOfAConversationThatReadAFile(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)
	c.addViewer(current, reader)
	c.transcript(current,
		`{"id":1,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":"what does the forecast say"}]}`,
		entryLine(fileResult(2, "read_file")),
		entryLine(compactionEntry(3)),
		`{"id":4,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"the forecast is up"}]}]}`)

	messages := reader.expect(http.StatusOK, http.MethodGet, path(c.ws, fmt.Sprintf("/%d/messages", current.ID)), nil).Body.String()
	if strings.Contains(messages, fileText) || !strings.Contains(messages, "the forecast is up") {
		t.Fatalf("the reader's messages = %s", messages)
	}
	text, err := c.svc.SharedTranscript(t.Context(), c.ws, reader.id, current.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, fileText) || !strings.Contains(text, "the forecast is up") {
		t.Fatalf("the shared transcript = %q", text)
	}
	texts, err := searchableTexts(json.RawMessage(entryLine(compactionEntry(5))), 0)
	if err != nil || len(texts) != 0 {
		t.Fatalf("the shared search reads a compaction summary: %v, %v", texts, err)
	}
}

func TestTheShareTransactionRefusesAConversationMarkedAfterTheDialogLoaded(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)
	c.mark(current)
	loaded, err := c.svc.reach(t.Context(), c.ws, c.owner.id, current.ID)
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.svc.share(t.Context(), loaded, c.owner.id, reader.id, RoleViewer, false)
	if !errors.Is(err, errOwnerOnlyContent) {
		t.Fatalf("a share of a marked conversation = %v, want errOwnerOnlyContent", err)
	}
	if n := c.memberCount(current); n != 0 {
		t.Fatalf("%d people were added to a marked conversation", n)
	}
}
