package conversations

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func (l linkEnv) inputsTo(conv Conversation) int {
	l.t.Helper()
	l.rt.mu.Lock()
	defer l.rt.mu.Unlock()
	return len(l.rt.inputs[conv.agentIDForTest(l.t, l.env)])
}

func (l linkEnv) post(c *client, conv Conversation, body map[string]any) *httpResult {
	l.t.Helper()
	rec := c.do(http.MethodPost, path(l.ws, fmt.Sprintf("/%d/messages", conv.ID)), body)
	return &httpResult{code: rec.Code, body: rec.Body.String()}
}

type httpResult struct {
	code int
	body string
}

func TestASendIsRefusedWhenTheConversationIsArchivedWhileALinkIsRead(t *testing.T) {
	l, owner := newLinkEnv(t)
	earlier := l.withTranscript(owner, "Earlier", "a line of the earlier one")
	current := owner.create(l.ws, nil)
	source := earlier.agentIDForTest(t, l.env)
	l.rt.mu.Lock()
	l.rt.onMessages = func(conv int64) {
		if conv != source {
			return
		}
		if rec := owner.do(http.MethodPatch, path(l.ws, fmt.Sprintf("/%d", current.ID)), map[string]any{"archived": true}); rec.Code != http.StatusOK {
			t.Errorf("archiving = %d %s", rec.Code, rec.Body.String())
		}
	}
	l.rt.mu.Unlock()

	res := l.post(owner, current, map[string]any{"content": "from " + l.link(earlier.ID)})

	if res.code != http.StatusConflict || !strings.Contains(res.body, "conversation_archived") {
		t.Fatalf("the send = %d %s, want 409 conversation_archived", res.code, res.body)
	}
	if n := l.inputsTo(current); n != 0 {
		t.Fatalf("the agent runtime got %d messages for a conversation archived before the send", n)
	}
}

func TestASendIsRefusedWhenTheSenderLosesAccessWhileLinksAreRead(t *testing.T) {
	l, owner := newLinkEnv(t)
	first := l.withTranscript(owner, "First", "first source line")
	second := l.withTranscript(owner, "Second", "second source line")
	current := owner.create(l.ws, nil)
	secondAgent := second.agentIDForTest(t, l.env)
	l.rt.mu.Lock()
	l.rt.onMessages = func(conv int64) {
		if conv != secondAgent {
			return
		}
		if _, err := l.db.Exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, owner.id); err != nil {
			t.Error(err)
		}
	}
	l.rt.mu.Unlock()

	res := l.post(owner, current, map[string]any{"content": l.link(first.ID) + " " + l.link(second.ID)})

	if res.code != http.StatusNotFound {
		t.Fatalf("the send = %d %s, want 404 for a sender who lost access", res.code, res.body)
	}
	if n := l.inputsTo(current); n != 0 {
		t.Fatalf("the agent runtime got %d messages from a sender who lost access during the read", n)
	}
}

func TestAForeignURLCarryingAConversationPathAttachesNothing(t *testing.T) {
	for _, origin := range []string{"https://taskto.example", ""} {
		t.Run("public URL "+origin, func(t *testing.T) {
			l, owner := newLinkEnv(t)
			l.svc.SetPublicURL(origin)
			earlier := l.withTranscript(owner, "Earlier", "line that must not attach")
			current := owner.create(l.ws, nil)

			for _, typed := range []string{
				fmt.Sprintf("see https://other.example/?next=(%s)", l.link(earlier.ID)),
				fmt.Sprintf("see https://other.example/x?u=%s", l.link(earlier.ID)),
			} {
				reply := l.send(owner, current, typed)
				if in := l.lastInput(current); strings.Contains(in.Content, "must not attach") || len(entryOf(t, in).Attached) != 0 || len(reply.Skipped) != 0 {
					t.Fatalf("%q attached a conversation: %q, skipped %+v", typed, in.Content, reply.Skipped)
				}
			}
		})
	}
}

func TestAnOversizedFinalLineIsCutAtACharacterAndMarkedNeverKeptAsWhole(t *testing.T) {
	l, owner := newLinkEnv(t)
	long := strings.Repeat("😀", 10000)
	earlier := l.withTranscript(owner, "Earlier", "an earlier short line", long)
	current := owner.create(l.ws, nil)

	l.send(owner, current, "from "+l.link(earlier.ID))

	in := l.lastInput(current)
	_, kept, _ := strings.Cut(in.Content, "as the person attached it:\n")
	if len(kept) > maxLinkedBytes || !strings.HasSuffix(kept, lineCutMarker) {
		t.Fatalf("the attachment is %d bytes and ends %q, want at most %d and the cut marked", len(kept), kept[max(0, len(kept)-30):], maxLinkedBytes)
	}
	body := strings.TrimSuffix(kept, lineCutMarker)
	if !utf8.ValidString(body) || strings.Trim(body, "😀") != "" || len(body) == 0 {
		t.Fatalf("the cut is not whole characters of the line: %q", body[max(0, len(body)-20):])
	}
	if strings.Contains(kept, "an earlier short line") {
		t.Fatalf("an earlier line was kept beside a final line that did not fit: %q", kept[:40])
	}
}

func TestARetriedSubmissionReportsTheSkipsOfTheFirstOne(t *testing.T) {
	l, owner := newLinkEnv(t)
	earlier := l.withTranscript(owner, "Earlier", "a line of the earlier one")
	current := owner.create(l.ws, nil)
	body := map[string]any{"content": "from " + l.link(earlier.ID), "request_id": "send-1"}
	l.rt.mu.Lock()
	l.rt.messagesErr = errors.New("the runtime is down")
	l.rt.mu.Unlock()

	first := decode[SendReply](t, owner.expect(http.StatusAccepted, http.MethodPost, path(l.ws, fmt.Sprintf("/%d/messages", current.ID)), body))
	l.rt.mu.Lock()
	l.rt.messagesErr = nil
	l.rt.mu.Unlock()
	again := decode[SendReply](t, owner.expect(http.StatusAccepted, http.MethodPost, path(l.ws, fmt.Sprintf("/%d/messages", current.ID)), body))

	if fmt.Sprint(first.Skipped) != fmt.Sprint([]LinkSkip{{earlier.ID, "unavailable"}}) {
		t.Fatalf("the first reply skipped %+v, want unavailable", first.Skipped)
	}
	if again.SubmissionID != first.SubmissionID || fmt.Sprint(again.Skipped) != fmt.Sprint(first.Skipped) {
		t.Fatalf("the retry answered %+v, want the first answer %+v", again, first)
	}
	if n := l.inputsTo(current); n != 1 {
		t.Fatalf("the agent runtime got %d messages, want 1", n)
	}
}

func TestARetryUnderAnotherRequestIDOrConversationIsNotTheFirstAnswer(t *testing.T) {
	l, owner := newLinkEnv(t)
	earlier := l.withTranscript(owner, "Earlier", "a line of the earlier one")
	current := owner.create(l.ws, nil)
	other := owner.create(l.ws, nil)
	content := "from " + l.link(earlier.ID)
	l.rt.mu.Lock()
	l.rt.messagesErr = errors.New("the runtime is down")
	l.rt.mu.Unlock()
	owner.expect(http.StatusAccepted, http.MethodPost, path(l.ws, fmt.Sprintf("/%d/messages", current.ID)), map[string]any{"content": content, "request_id": "send-1"})
	l.rt.mu.Lock()
	l.rt.messagesErr = nil
	l.rt.mu.Unlock()

	for name, c := range map[string]struct {
		conv Conversation
		id   string
	}{"another request": {current, "send-2"}, "another conversation": {other, "send-1"}} {
		reply := decode[SendReply](t, owner.expect(http.StatusAccepted, http.MethodPost, path(l.ws, fmt.Sprintf("/%d/messages", c.conv.ID)), map[string]any{"content": content, "request_id": c.id}))
		if len(reply.Skipped) != 0 {
			t.Fatalf("%s answered %+v, want a fresh answer with nothing skipped", name, reply)
		}
	}
}

func TestTwoSendsWithTheSameRequestIDAreAnsweredOneAfterTheOther(t *testing.T) {
	l, owner := newLinkEnv(t)
	earlier := l.withTranscript(owner, "Earlier", "a line of the earlier one")
	current := owner.create(l.ws, nil)
	source := earlier.agentIDForTest(t, l.env)
	body := map[string]any{"content": "from " + l.link(earlier.ID), "request_id": "send-1"}
	var reads atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	l.rt.mu.Lock()
	l.rt.onMessages = func(conv int64) {
		if conv == source && reads.Add(1) == 1 {
			close(started)
			<-release
		}
	}
	l.rt.mu.Unlock()
	retrying := *owner

	firstDone, secondDone := make(chan *httpResult, 1), make(chan *httpResult, 1)
	go func() { firstDone <- l.post(owner, current, body) }()
	<-started
	go func() { secondDone <- l.post(&retrying, current, body) }()
	time.Sleep(200 * time.Millisecond)
	close(release)
	first, second := <-firstDone, <-secondDone

	if first.code != http.StatusAccepted || *first != *second {
		t.Fatalf("the sends answered %+v and %+v, want the same 202 twice", first, second)
	}
	if n := reads.Load(); n != 1 {
		t.Fatalf("the linked conversation was read %d times, want once: the retry must wait for the first send and take its answer", n)
	}
	if n := l.inputsTo(current); n != 1 {
		t.Fatalf("the agent runtime got %d messages, want 1", n)
	}
}
