package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSendForOwnerSendsAsTheOwnerOnceAndRefusesEveryoneElse(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com")
	conv := owner.create(ws, nil)
	var submitted atomic.Int32
	e.rt.mu.Lock()
	e.rt.onSubmit = func() { submitted.Add(1) }
	e.rt.mu.Unlock()
	ctx := context.Background()

	if err := e.svc.SendForOwner(ctx, owner.id, ws, conv.ID, "hello", "node-wait:1", nil); err != nil {
		t.Fatalf("the owner's message: %v", err)
	}
	if err := e.svc.SendForOwner(ctx, owner.id, ws, conv.ID, "hello", "node-wait:1", nil); err != nil {
		t.Fatalf("the same message again: %v", err)
	}
	var refused *SendFailure
	if err := e.svc.SendForOwner(ctx, other.id, ws, conv.ID, "hello", "node-wait:2", nil); !errors.As(err, &refused) || refused.Status != http.StatusNotFound {
		t.Fatalf("another person's send = %v, want a 404", err)
	}
	if err := e.svc.SendForOwner(ctx, owner.id, ws+100, conv.ID, "hello", "node-wait:3", nil); !errors.As(err, &refused) || refused.Status != http.StatusNotFound {
		t.Fatalf("a workspace the owner isn't in = %v, want a 404", err)
	}
	if _, err := e.db.Exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, owner.id); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SendForOwner(ctx, owner.id, ws, conv.ID, "hello", "node-wait:4", nil); !errors.As(err, &refused) || refused.Status != http.StatusNotFound {
		t.Fatalf("a disabled owner = %v, want a 404", err)
	}
	if got := submitted.Load(); got < 1 || got > 2 {
		t.Fatalf("%d submissions reached the runtime for one message and its retry", got)
	}
}

func TestSendForOwnerAsksItsGuardRightBeforeTheMessageIsSentAndSendsNothingWhenItRefuses(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	var submitted atomic.Int32
	e.rt.mu.Lock()
	e.rt.onSubmit = func() { submitted.Add(1) }
	e.rt.mu.Unlock()
	stop := errors.New("the wait was canceled")
	var asked atomic.Int32
	err := e.svc.SendForOwner(context.Background(), owner.id, ws, conv.ID, "hello", "node-wait:1", func(context.Context, SendTarget) error {
		asked.Add(1)
		if submitted.Load() != 0 {
			t.Error("the guard ran after the message was sent")
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("a refused guard = %v, want its own error", err)
	}
	if asked.Load() != 1 || submitted.Load() != 0 {
		t.Fatalf("the guard was asked %d times and %d messages were sent", asked.Load(), submitted.Load())
	}
}

func TestTheWakeRequestIdsAreReservedForTheServerAtEveryClientInput(t *testing.T) {
	l := newLiveEnv(t)
	for _, id := range []string{"node-wait:1", "node-job:1"} {
		for _, sender := range []*client{l.owner, l.poster} {
			sender.expectCode(http.StatusBadRequest, "bad_request", http.MethodPost, l.one("/messages"),
				map[string]any{"content": "hello", "request_id": id, "when_busy": "follow_up"})
		}
		l.owner.expectCode(http.StatusBadRequest, "bad_request", http.MethodPost, l.one("/notes"),
			map[string]any{"content": "note", "request_id": id})
	}
	if len(l.inputs()) != 0 {
		t.Fatal("a reserved request id reached the runtime")
	}
	if err := l.svc.SendForOwner(context.Background(), l.owner.id, l.ws, l.conv.ID, "hello", "node-wait:1", nil); err != nil {
		t.Fatalf("the server's own send with its request id: %v", err)
	}
	if got := l.inputs(); len(got) != 1 || got[0].RequestID != "node-wait:1" {
		t.Fatalf("inputs = %+v", got)
	}
}

func TestOfflineMessageGivesTheTextOfTheLastMessageOnlyWhenItsReplyFailedOffline(t *testing.T) {
	r := newReplyEnv(t)
	agent := r.conv.agentIDForTest(t, r.e)
	failure := func(id int64, stop, message string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"id":%d,"kind":"pi.assistant","model":[{"role":"assistant","content":[],"stopReason":%q,"errorMessage":%q}]}`, id, stop, message))
	}
	user := json.RawMessage(`{"id":6,"kind":"pi.user","model":[{"role":"user","content":[{"type":"text","text":"Plan the week"}]}]}`)
	ask := func(entry int64) (string, error) {
		return r.e.svc.OfflineMessage(context.Background(), r.owner.id, r.ws, r.conv.ID, entry)
	}
	set := func(entries ...json.RawMessage) {
		r.e.rt.mu.Lock()
		r.e.rt.rawEntries[agent] = append(r.e.rt.rawEntries[agent][:4:4], entries...)
		r.e.rt.mu.Unlock()
	}
	set(user, failure(7, "error", NodeOfflineMessage))
	if got, err := ask(7); err != nil || got != "Plan the week" {
		t.Fatalf("an offline failure = %q, %v", got, err)
	}
	for _, data := range []string{`"suggested_by":2,"suggestion":4`, `"plain":true`} {
		set(json.RawMessage(`{"id":6,"kind":"taskto.input","data":{"v":1,"author":1,`+data+`},"model":[{"role":"user","content":"@[C](agent:cli-claude/m-1) go"}]}`), failure(7, "error", NodeOfflineMessage))
		if got, err := ask(7); !errors.Is(err, ErrNotOfflineFailure) {
			t.Fatalf("a message whose text is plain waits to be sent again as the owner's: %q, %v", got, err)
		}
	}
	set(user, failure(7, "error", NodeOfflineMessage))
	if _, err := ask(5); !errors.Is(err, ErrNotOfflineFailure) {
		t.Fatalf("an entry that is not the last = %v", err)
	}
	set(user, failure(7, "error", "rate limit"))
	if _, err := ask(7); !errors.Is(err, ErrNotOfflineFailure) {
		t.Fatalf("another failure = %v", err)
	}
	set(user, failure(7, "stop", ""))
	if _, err := ask(7); !errors.Is(err, ErrNotOfflineFailure) {
		t.Fatalf("a reply that succeeded = %v", err)
	}
	set(user, failure(7, "error", NodeOfflineMessage))
	for name, who := range map[string]*client{"a reader": r.reader, "an outsider": r.outsider} {
		if _, err := r.e.svc.OfflineMessage(context.Background(), who.id, r.ws, r.conv.ID, 7); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s = %v", name, err)
		}
	}
	if _, err := r.e.svc.OfflineMessage(context.Background(), r.owner.id, r.ws+1, r.conv.ID, 7); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another workspace = %v", err)
	}
}

func TestAPlainSendForTheOwnerNeverExpandsALinkInTheMessage(t *testing.T) {
	l, owner := newLinkEnv(t)
	earlier := l.withTranscript(owner, "private plans", "the secret plan")
	current := owner.create(l.ws, nil)
	text := "the job printed " + l.link(earlier.ID)
	ctx := context.Background()

	if err := l.svc.SendPlainForOwner(ctx, owner.id, l.ws, current.ID, text, "node-job:1", nil); err != nil {
		t.Fatal(err)
	}
	in := l.lastInput(current)
	if in.Content != text || len(entryOf(t, in).Attached) != 0 || strings.Contains(string(in.Entry.Data), "the secret plan") {
		t.Fatalf("a plain message got %q with %s", in.Content, in.Entry.Data)
	}

	if err := l.svc.SendForOwner(ctx, owner.id, l.ws, current.ID, text, "node-wait:2", nil); err != nil {
		t.Fatal(err)
	}
	if in := l.lastInput(current); !strings.Contains(in.Content, "the secret plan") {
		t.Fatalf("an ordinary message does not expand its link any more: %q", in.Content)
	}
}

func TestAPlainSendForTheOwnerMakesNoMentionTakeEffect(t *testing.T) {
	l := newLiveEnv(t)
	l.grant(l.poster, "viewer")
	l.setRuntimeModel("other")
	l.cliChoice()
	text := fmt.Sprintf("@[Claude](agent:cli-claude/m-1) read @plan.md with @[P](user:%d)", l.poster.id)
	notified := func() int {
		return l.count("SELECT (SELECT count(*) FROM notifications WHERE kind = 'conversation_mention') + (SELECT count(*) FROM conversation_mention_bindings)")
	}
	model := func() string { return l.rt.models[l.conv.agentIDForTest(t, l.env)].Provider }
	if err := l.svc.SendPlainForOwner(t.Context(), l.owner.id, l.ws, l.conv.ID, text, "node-job:1", nil); err != nil {
		t.Fatal(err)
	}
	sent := l.inputs()
	if len(sent) != 1 || sent[0].Content != text || !strings.Contains(string(sent[0].Entry.Data), `"plain":true`) {
		t.Fatalf("sent %+v", sent)
	}
	if model() != "other" || notified() != 0 {
		t.Fatalf("a mention took effect: model %q, notified %d", model(), notified())
	}
	if err := l.svc.SendForOwner(t.Context(), l.owner.id, l.ws, l.conv.ID, text, "node-wait:2", nil); err != nil {
		t.Fatal(err)
	}
	if model() != "cli-claude" || notified() == 0 {
		t.Fatalf("the owner's own waiting message lost its mentions: model %q, notified %d", model(), notified())
	}
}
