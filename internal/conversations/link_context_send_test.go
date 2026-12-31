package conversations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

func (l linkEnv) inputsTo(conv Conversation) int {
	l.t.Helper()
	l.rt.mu.Lock()
	defer l.rt.mu.Unlock()
	return len(l.rt.inputs[conv.agentIDForTest(l.t, l.env)])
}

func (l linkEnv) post(c *client, conv Conversation, body map[string]any) *linkResult {
	l.t.Helper()
	rec := c.do(http.MethodPost, path(l.ws, fmt.Sprintf("/%d/messages", conv.ID)), body)
	return &linkResult{code: rec.Code, body: rec.Body.String()}
}

type linkResult struct {
	code int
	body string
}

func TestSharingCannotCommitDuringLinkedTextAdmission(t *testing.T) {
	l, owner := newLinkEnv(t)
	reader := l.invite(owner, l.ws, "reader@example.com")
	earlier := l.withTranscript(owner, "Earlier", "private context")
	current := owner.create(l.ws, nil)
	member := path(l.ws, fmt.Sprintf("/%d/members/%d", current.ID, reader.id))
	called := false
	l.rt.mu.Lock()
	l.rt.onSubmit = func() {
		called = true
		l.admitsBriefly()
		owner.expectCode(http.StatusConflict, "conversation_busy", http.MethodPut, member, map[string]any{"role": "viewer"})
	}
	l.rt.mu.Unlock()

	l.post(owner, current, map[string]any{"content": l.link(earlier.ID)})
	if !called {
		t.Fatal("the linked send did not reach runtime admission")
	}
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
				fmt.Sprintf("see ftp://other.example/?next=https://taskto.example%s", l.link(earlier.ID)),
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

func TestARetryReportsTheSkipsThatAreTrueWhenItIsAnswered(t *testing.T) {
	l, owner := newLinkEnv(t)
	earlier := l.withTranscript(owner, "Earlier", "a line of the earlier one")
	current := owner.create(l.ws, nil)
	body := map[string]any{"content": "from " + l.link(earlier.ID), "request_id": "send-1"}
	url := path(l.ws, fmt.Sprintf("/%d/messages", current.ID))

	first := decode[SendReply](t, owner.expect(http.StatusAccepted, http.MethodPost, url, body))
	l.rt.mu.Lock()
	l.rt.messagesErr = errors.New("the runtime is down")
	l.rt.mu.Unlock()
	again := decode[SendReply](t, owner.expect(http.StatusAccepted, http.MethodPost, url, body))

	if len(first.Skipped) != 0 {
		t.Fatalf("the first reply skipped %+v, want nothing", first.Skipped)
	}
	if again.SubmissionID != first.SubmissionID || fmt.Sprint(again.Skipped) != fmt.Sprint([]LinkSkip{{earlier.ID, "unavailable"}}) {
		t.Fatalf("the retry answered %+v, want the first submission and the skips true now (unavailable)", again)
	}
	if n := l.inputsTo(current); n != 1 {
		t.Fatalf("the agent runtime got %d messages, want 1", n)
	}
}

func TestARetryNeedsTheAgentRuntimeLikeAnySend(t *testing.T) {
	l, owner := newLinkEnv(t)
	earlier := l.withTranscript(owner, "Earlier", "a line of the earlier one")
	current := owner.create(l.ws, nil)
	body := map[string]any{"content": "from " + l.link(earlier.ID), "request_id": "send-1"}
	url := path(l.ws, fmt.Sprintf("/%d/messages", current.ID))
	first := decode[SendReply](t, owner.expect(http.StatusAccepted, http.MethodPost, url, body))

	l.svc.agent = func(context.Context) (Runtime, error) { return nil, errors.New("not ready") }
	down := owner.do(http.MethodPost, url, body)
	l.svc.agent = func(context.Context) (Runtime, error) { return l.rt, nil }
	up := decode[SendReply](t, owner.expect(http.StatusAccepted, http.MethodPost, url, body))

	if down.Code != http.StatusServiceUnavailable || !strings.Contains(down.Body.String(), "agent_not_ready") {
		t.Fatalf("a retry while the runtime was down = %d %s, want 503 agent_not_ready as for any send", down.Code, down.Body.String())
	}
	if up.SubmissionID != first.SubmissionID {
		t.Fatalf("the retry after it came back answered %+v, want the first submission %d", up, first.SubmissionID)
	}
}

func TestARetryIsRefusedWhenTheConversationIsArchivedWhileItsLinksAreRead(t *testing.T) {
	l, owner := newLinkEnv(t)
	earlier := l.withTranscript(owner, "Earlier", "a line of the earlier one")
	current := owner.create(l.ws, nil)
	body := map[string]any{"content": "from " + l.link(earlier.ID), "request_id": "send-1"}
	owner.expect(http.StatusAccepted, http.MethodPost, path(l.ws, fmt.Sprintf("/%d/messages", current.ID)), body)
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

	res := l.post(owner, current, body)

	if res.code != http.StatusConflict || !strings.Contains(res.body, "conversation_archived") {
		t.Fatalf("the retry = %d %s, want 409 conversation_archived", res.code, res.body)
	}
}

func TestAStaleSendCannotAnswerARequestInAReplacementConversation(t *testing.T) {
	l, owner := newLinkEnv(t)
	member := l.invite(owner, l.ws, "member@example.com")
	earlier := l.withTranscript(owner, "Earlier", "a line of the earlier one")
	leaving := member.create(l.ws, nil)
	l.allowReusedConversationIDs()
	body := map[string]any{"content": "from " + l.link(earlier.ID), "request_id": "send-1"}
	var replacement Conversation
	l.rt.mu.Lock()
	l.rt.onSubmit = func() {
		l.rt.mu.Lock()
		l.rt.onSubmit = nil
		l.rt.mu.Unlock()
		if _, err := DeleteOwned(context.Background(), l.db, member.id); err != nil {
			t.Error(err)
		}
		replacement = owner.create(l.ws, nil)
	}
	l.rt.mu.Unlock()

	l.post(member, leaving, body)
	if replacement.ID != leaving.ID {
		t.Fatalf("the replacement conversation got ID %d, want the reused %d", replacement.ID, leaving.ID)
	}
	reply := decode[SendReply](t, owner.expect(http.StatusAccepted, http.MethodPost, path(l.ws, fmt.Sprintf("/%d/messages", replacement.ID)), map[string]any{"content": "a plain message", "request_id": "send-1"}))

	if len(reply.Skipped) != 0 {
		t.Fatalf("the replacement's send answered %+v: it got the skips of another person's send", reply)
	}
	if n := l.inputsTo(replacement); n != 1 {
		t.Fatalf("the replacement's runtime got %d messages, want 1: its send was taken for a retry", n)
	}
}
