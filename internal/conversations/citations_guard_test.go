package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func (c citationEnv) shareWith(reader *client, conv Conversation) <-chan *httptest.ResponseRecorder {
	return c.owner.sendCancelled(context.Background(), http.MethodPut,
		path(c.ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id)), map[string]any{"role": "viewer"})
}

func (c citationEnv) memberCount(conv Conversation) int {
	c.t.Helper()
	var n int
	if err := c.db.QueryRow(`SELECT COUNT(*) FROM conversation_members WHERE conversation_id = ?`, conv.ID).Scan(&n); err != nil {
		c.t.Fatal(err)
	}
	return n
}

func (c citationEnv) addViewer(conv Conversation, reader *client) {
	c.t.Helper()
	if _, err := c.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`,
		conv.ID, reader.id, c.owner.id); err != nil {
		c.t.Fatal(err)
	}
}

func (c citationEnv) noteEntry(id int64, text string) string {
	line, err := json.Marshal(text)
	if err != nil {
		c.t.Fatal(err)
	}
	return fmt.Sprintf(`{"id":%d,"kind":"taskto.note","data":{"v":1,"author":%d,"text":%s}}`, id, c.owner.id, line)
}

func responseCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the body %q is not JSON: %v", rec.Body.String(), err)
	}
	return body.Code
}

func awaitRecord(t *testing.T, done <-chan *httptest.ResponseRecorder, wait time.Duration) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case rec := <-done:
		return rec
	case <-time.After(wait):
		t.Fatal("the request did not finish")
		return nil
	}
}

func TestAFailedClassificationRefusesInsteadOfLettingACitationThrough(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	text := "see " + c.doc(privateSpace, "plan.md")

	shared := c.owner.create(c.ws, nil)
	c.addViewer(shared, reader)
	c.failing.Store(true)
	if res := c.post(c.owner, shared, text); res.code != http.StatusInternalServerError {
		t.Fatalf("a send whose citation could not be classified = %d %s, want 500", res.code, res.body)
	}
	if n := c.inputsTo(shared); n != 0 {
		t.Fatalf("the agent got %d messages for a send that could not be classified", n)
	}
	c.owner.expect(http.StatusInternalServerError, http.MethodPost, notesPath(c.ws, shared.ID), map[string]any{"content": text})
	c.rt.mu.Lock()
	notes := len(c.rt.notes[shared.agentIDForTest(t, c.env)])
	c.rt.mu.Unlock()
	if notes != 0 {
		t.Fatalf("the shared conversation got %d notes that could not be classified", notes)
	}
	c.owner.expect(http.StatusInternalServerError, http.MethodPatch, path(c.ws, fmt.Sprintf("/%d", shared.ID)), map[string]any{"title": text})

	alone := c.owner.create(c.ws, nil)
	c.transcript(alone, c.noteEntry(1, text))
	if rec := awaitRecord(t, c.shareWith(reader, alone), 5*time.Second); rec.Code == http.StatusOK {
		t.Fatalf("a share whose transcript could not be classified = %d %s", rec.Code, rec.Body)
	}
	if n := c.memberCount(alone); n != 0 {
		t.Fatalf("the conversation was shared with %d people though its citations could not be classified", n)
	}

	if _, err := c.startRoutine("routine-run:1", text); !errors.Is(err, errLookup) {
		t.Fatalf("a start whose citation could not be classified = %v, want the lookup's error", err)
	}

	c.failing.Store(false)
	if res := c.post(c.owner, shared, text); res.code != http.StatusConflict {
		t.Fatalf("the same send once the lookup works = %d %s, want the refusal", res.code, res.body)
	}
}

func TestAFailedLookupIsNotRememberedForTheRestOfTheScan(t *testing.T) {
	c := newCitationEnv(t)
	scan := c.svc.newCitationScan(c.ws)
	text := "see " + c.doc(privateSpace, "plan.md")

	c.failing.Store(true)
	if _, err := scan.cites(context.Background(), c.owner.id, text); !errors.Is(err, errLookup) {
		t.Fatalf("the failing lookup = %v, want its error", err)
	}
	c.failing.Store(false)
	cited, err := scan.cites(context.Background(), c.owner.id, text)
	if err != nil || !cited {
		t.Fatalf("the lookup after the failure = %v, %v, want a private citation", cited, err)
	}
}

func TestAPrivateLinkAtALineEndIsCitedWhateverFollowsIt(t *testing.T) {
	c := newCitationEnv(t)
	item := "41%3Aplan.md"
	for _, text := range []string{
		fmt.Sprintf("read /w/%d/knowledge/41\nplan and more", c.ws),
		fmt.Sprintf("read /w/%d/knowledge/41\r\nplan and more", c.ws),
		fmt.Sprintf("read https://app.example/w/%d/knowledge/%s\nnotes follow", c.ws, item),
		fmt.Sprintf("read /w/%d/knowledge/4\n1", c.ws),
		fmt.Sprintf("read [x](/w/%d/knowledge/41\nplan)", c.ws),
	} {
		if !c.cites(text) {
			t.Errorf("%q is not recognised as a private citation", text)
		}
	}
	if c.cites(fmt.Sprintf("read /w/%d/knowledge/52\nplan and more", c.ws)) {
		t.Error("a line break turned a shared space into a private citation")
	}
}

func (c citationEnv) stallEntries(want int) []stallEntry {
	c.t.Helper()
	c.rt.mu.Lock()
	defer c.rt.mu.Unlock()
	if len(c.rt.stalls) != want {
		c.t.Fatalf("the runtime stalled %d calls, want %d", len(c.rt.stalls), want)
	}
	return append([]stallEntry(nil), c.rt.stalls...)
}

func (c citationEnv) awaitEntry() {
	c.t.Helper()
	select {
	case <-c.rt.entered:
	case <-time.After(5 * time.Second):
		c.t.Fatal("the call never reached the runtime")
	}
}

func (c citationEnv) requireAdmissionDeadline(entry stallEntry) {
	c.t.Helper()
	if !entry.has {
		c.t.Fatal("the runtime call carried no deadline")
	}
	if bound := entry.deadline.Sub(entry.at); bound <= 0 || bound > c.svc.admitLimit {
		c.t.Fatalf("the runtime call's deadline is %v after it began, want within the %v admission limit", bound, c.svc.admitLimit)
	}
}

func (c citationEnv) outlastMargin() {
	time.Sleep(2 * c.svc.admitMargin)
}

func (c citationEnv) landAtDeadline(write func()) {
	c.rt.mu.Lock()
	defer c.rt.mu.Unlock()
	c.rt.entered = make(chan struct{}, 1)
	c.rt.landAtDeadline = write
}

func TestANoteWhoseCallerLeftKeepsTheSharingGateUntilItsWriteIsKnown(t *testing.T) {
	c := newCitationEnv(t)
	c.svc.admitLimit, c.svc.admitMargin = 500*time.Millisecond, 50*time.Millisecond
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	alone := c.owner.create(c.ws, nil)
	note := "context: " + c.doc(privateSpace, "plan.md")
	c.rt.mu.Lock()
	c.rt.stallNote = true
	c.rt.mu.Unlock()
	c.landAtDeadline(func() { c.transcript(alone, c.noteEntry(1, note)) })

	ctx, leave := context.WithCancel(context.Background())
	noted := c.owner.sendCancelled(ctx, http.MethodPost, notesPath(c.ws, alone.ID), map[string]any{"content": note})
	c.awaitEntry()
	leave()
	c.outlastMargin()
	shared := c.shareWith(reader, alone)

	rec := awaitRecord(t, shared, 5*time.Second)
	if rec.Code != http.StatusConflict || responseCode(t, rec) != "conversation_private_attachments" {
		t.Fatalf("a share started after the note's caller left = %d %s, want the refusal that sees the note", rec.Code, rec.Body)
	}
	awaitRecord(t, noted, 5*time.Second)
	if n := c.memberCount(alone); n != 0 {
		t.Fatalf("the conversation was shared with %d people past its note", n)
	}
	c.requireAdmissionDeadline(c.stallEntries(1)[0])
}

func TestAStartWhoseCallerLeftKeepsTheSharingGateUntilItsWriteIsKnown(t *testing.T) {
	c := newCitationEnv(t)
	c.svc.admitLimit, c.svc.admitMargin = 500*time.Millisecond, 50*time.Millisecond
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	prompt := "summarize " + c.doc(privateSpace, "plan.md")
	line, err := json.Marshal(prompt)
	if err != nil {
		t.Fatal(err)
	}
	c.rt.mu.Lock()
	c.rt.stallSend = true
	c.rt.mu.Unlock()
	c.landAtDeadline(func() {
		var agent int64
		if err := c.db.QueryRow(`SELECT agent_id FROM conversations WHERE origin = 'routine-run:1'`).Scan(&agent); err != nil {
			return
		}
		c.rt.mu.Lock()
		defer c.rt.mu.Unlock()
		if c.rt.rawEntries == nil {
			c.rt.rawEntries = map[int64][]json.RawMessage{}
		}
		c.rt.rawEntries[agent] = []json.RawMessage{json.RawMessage(fmt.Sprintf(`{"id":1,"kind":"pi.user","model":[{"role":"user","content":%s}]}`, line))}
	})

	ctx, leave := context.WithCancel(context.Background())
	started := make(chan error, 1)
	go func() {
		_, err := c.svc.Start(ctx, Start{Workspace: c.ws, User: c.owner.id, Prompt: prompt, Origin: Origin{Kind: "routine", Key: "routine-run:1", RoutineID: 2}})
		started <- err
	}()
	c.awaitEntry()
	var conv Conversation
	conv.ID = c.conversationOfOrigin("routine-run:1")
	leave()
	c.outlastMargin()
	rec := awaitRecord(t, c.shareWith(reader, conv), 5*time.Second)
	if rec.Code != http.StatusConflict || responseCode(t, rec) != "conversation_private_attachments" {
		t.Fatalf("a share started after the start's caller left = %d %s, want the refusal that sees the prompt", rec.Code, rec.Body)
	}
	select {
	case err := <-started:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the abandoned start ended with %v, want the cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the start never ended")
	}
	c.requireAdmissionDeadline(c.stallEntries(1)[0])
}

func (c citationEnv) loaded(conv Conversation) Conversation {
	c.t.Helper()
	loaded, err := c.svc.reach(context.Background(), c.ws, c.owner.id, conv.ID)
	if err != nil {
		c.t.Fatal(err)
	}
	return loaded
}

func (c citationEnv) conversationOfOrigin(key string) int64 {
	c.t.Helper()
	var id int64
	if err := c.db.QueryRow(`SELECT id FROM conversations WHERE origin = ?`, key).Scan(&id); err != nil {
		c.t.Fatal(err)
	}
	return id
}

func TestANoteTakesTheSharingGateOnlyOnce(t *testing.T) {
	c := newCitationEnv(t)
	c.svc.admitLimit = 2 * time.Second
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	alone := c.owner.create(c.ws, nil)
	var once sync.Once
	var shared <-chan *httptest.ResponseRecorder
	c.svc.SetPrivateSpaceCheck(func(_ context.Context, workspace, user, space int64) (bool, error) {
		once.Do(func() {
			shared = c.shareWith(reader, alone)
			time.Sleep(200 * time.Millisecond)
		})
		return workspace == c.ws && user == c.owner.id && space == privateSpace, nil
	})

	began := time.Now()
	noted := c.owner.sendCancelled(context.Background(), http.MethodPost, notesPath(c.ws, alone.ID),
		map[string]any{"content": "context: " + c.doc(privateSpace, "plan.md")})
	rec := awaitRecord(t, noted, 10*time.Second)
	if rec.Code != http.StatusAccepted || time.Since(began) > time.Second {
		t.Fatalf("a note with a share queued behind it = %d %s after %v, want 202 at once", rec.Code, rec.Body, time.Since(began))
	}
	if rec := awaitRecord(t, shared, 10*time.Second); rec.Code == http.StatusConflict && responseCode(t, rec) == "conversation_busy" {
		t.Fatal("the queued share timed out behind a note that waited for it")
	}
}

func TestATitleCannotCarryAPrivateCitationIntoAConversationOthersRead(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	title := "plan " + c.doc(privateSpace, "plan.md")

	shared := c.owner.create(c.ws, nil)
	c.addViewer(shared, reader)
	c.owner.expectCode(http.StatusConflict, "conversation_files_shared", http.MethodPatch, path(c.ws, fmt.Sprintf("/%d", shared.ID)), map[string]any{"title": title})
	c.owner.expect(http.StatusOK, http.MethodPatch, path(c.ws, fmt.Sprintf("/%d", shared.ID)), map[string]any{"title": "plain " + c.doc(52, "plan.md")})

	alone := c.owner.create(c.ws, nil)
	c.owner.expect(http.StatusOK, http.MethodPatch, path(c.ws, fmt.Sprintf("/%d", alone.ID)), map[string]any{"title": title})
	c.refuseShare(alone, reader)
	available := decode[ShareAvailability](t, c.owner.expect(http.StatusOK, http.MethodGet, path(c.ws, fmt.Sprintf("/%d/share-availability", alone.ID)), nil))
	if !available.PrivateAttachments {
		t.Fatal("the share dialog isn't told the title holds a private citation")
	}
}

func TestTheShareScanLooksEachSpaceUpOnceHoweverLongTheTranscript(t *testing.T) {
	c := newCitationEnv(t)
	conv := c.owner.create(c.ws, nil)
	entries := make([]string, 3000)
	for i := range entries {
		entries[i] = fmt.Sprintf(`{"id":%d,"kind":"pi.user","model":[{"role":"user","content":"see [x](/w/%d/knowledge/%d)"}]}`, i+1, c.ws, i%12+1)
	}
	c.transcript(conv, entries...)
	c.lookups.Store(0)

	cited, err := c.svc.hasPrivateAttachments(context.Background(), c.rt, c.loaded(conv), c.svc.heldForOthers)
	if err != nil || cited {
		t.Fatalf("the scan = %v, %v, want no private citation", cited, err)
	}
	if n := c.lookups.Load(); n != 12 {
		t.Fatalf("the scan looked spaces up %d times for 12 distinct spaces", n)
	}
}

func TestTheShareScanStopsWhenItsContextEnds(t *testing.T) {
	c := newCitationEnv(t)
	conv := c.owner.create(c.ws, nil)
	entries := make([]string, 100)
	for i := range entries {
		entries[i] = fmt.Sprintf(`{"id":%d,"kind":"pi.user","model":[{"role":"user","content":"see [x](/w/%d/knowledge/%d)"}]}`, i+1, c.ws, i+100)
	}
	c.transcript(conv, entries...)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var lookups atomic.Int64
	c.svc.SetPrivateSpaceCheck(func(context.Context, int64, int64, int64) (bool, error) {
		if lookups.Add(1) == 5 {
			cancel()
		}
		return false, nil
	})

	if _, err := c.svc.hasPrivateAttachments(ctx, c.rt, c.loaded(conv), c.svc.heldForOthers); !errors.Is(err, context.Canceled) {
		t.Fatalf("the scan = %v, want the cancellation", err)
	}
	if n := lookups.Load(); n != 5 {
		t.Fatalf("the scan went on to %d lookups after its context ended", n)
	}
}
