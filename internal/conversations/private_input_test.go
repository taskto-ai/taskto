package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

func (c citationEnv) recordPrivate(conv Conversation) {
	c.t.Helper()
	in := c.lastInput(conv)
	c.transcript(conv, fmt.Sprintf(`{"id":1,"kind":"taskto.input","data":%s}`, in.Entry.Data))
}

func TestAMessageMarkedPrivateStopsTheConversationFromBeingShared(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)

	if res := c.linkEnv.post(c.owner, current, map[string]any{"content": "the output of a check", "private": true}); res.code != http.StatusAccepted {
		t.Fatalf("the send = %d %s", res.code, res.body)
	}
	c.recordPrivate(current)
	c.refuseShare(current, reader)
	available := decode[ShareAvailability](t, c.owner.expect(http.StatusOK, http.MethodGet, path(c.ws, fmt.Sprintf("/%d/share-availability", current.ID)), nil))
	if !available.PrivateAttachments {
		t.Fatal("the share dialog isn't told the conversation holds private input")
	}

	plain := c.owner.create(c.ws, nil)
	if res := c.linkEnv.post(c.owner, plain, map[string]any{"content": "an ordinary message"}); res.code != http.StatusAccepted {
		t.Fatalf("the send = %d %s", res.code, res.body)
	}
	c.recordPrivate(plain)
	c.owner.expect(http.StatusOK, http.MethodPut, path(c.ws, fmt.Sprintf("/%d/members/%d", plain.ID, reader.id)), map[string]any{"role": "viewer"})
}

func TestAMessageMarkedPrivateIsRefusedWhereOthersAlreadyRead(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)
	c.addViewer(current, reader)

	res := c.linkEnv.post(c.owner, current, map[string]any{"content": "the output of a check", "private": true})
	c.expectCode(res, http.StatusConflict, "conversation_files_shared")
	if n := c.inputsTo(current); n != 0 {
		t.Fatalf("the agent got %d messages for a refused private message", n)
	}
}

func TestAStartedPrivatePromptStopsTheConversationFromBeingSharedOrCopied(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	started, err := c.svc.Start(context.Background(), Start{
		Workspace: c.ws, User: c.owner.id, Prompt: "look at the news", Private: true,
		Origin: Origin{Kind: "routine", Key: "routine-run:7", RoutineID: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	in := c.lastInput(started.Conversation)
	if in.Entry == nil || in.Entry.Kind != "taskto.input" {
		t.Fatalf("the prompt carries no input entry: %+v", in.Entry)
	}
	var data inputData
	if err := json.Unmarshal(in.Entry.Data, &data); err != nil || !data.Private || !data.ByServer {
		t.Fatalf("the entry = %s, %v", in.Entry.Data, err)
	}
	c.transcript(started.Conversation, fmt.Sprintf(`{"id":1,"kind":"taskto.input","data":%s}`, in.Entry.Data))
	c.refuseShare(started.Conversation, reader)

	plain, err := c.startRoutine("routine-run:8", "look at the news")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.lastInput(plain.Conversation); got.Entry != nil {
		t.Fatalf("an ordinary prompt carries an entry: %+v", got.Entry)
	}
}
