package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

type replyEnv struct {
	e                       *env
	owner, reader, outsider *client
	ws                      int64
	conv                    Conversation
}

func newReplyEnv(t *testing.T) replyEnv {
	t.Helper()
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	outsider := e.invite(owner, ws, "outsider@example.com")
	conv := owner.create(ws, nil)
	owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id)), map[string]any{"role": "viewer"})
	agent := conv.agentIDForTest(t, e)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: {
		json.RawMessage(`{"id":1,"kind":"pi.user","model":[{"role":"user","content":[{"type":"text","text":"a private question"}]}]}`),
		json.RawMessage(`{"id":2,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"text","text":"Part one. "},{"type":"toolCall","name":"x"},{"type":"text","text":"Part two."}]},{"role":"toolResult","content":[{"type":"text","text":"secret tool output"}]}]}`),
		json.RawMessage(`{"id":3,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"text","text":"Second reply"}]}]}`),
		json.RawMessage(`{"id":5,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"toolCall","name":"x"}]}]}`),
	}}
	return replyEnv{e: e, owner: owner, reader: reader, outsider: outsider, ws: ws, conv: conv}
}

func (r replyEnv) text(user *client, entry int64, index int) (string, error) {
	return r.e.svc.ReplyText(context.Background(), r.ws, user.id, r.conv.ID, entry, index)
}

func TestReplyTextGivesTheAgentsWordsToTheOwnerAndToAReader(t *testing.T) {
	r := newReplyEnv(t)
	for _, who := range []*client{r.owner, r.reader} {
		if got, err := r.text(who, 2, 0); err != nil || got != "Part one. Part two." {
			t.Fatalf("entry 2 for user %d = %q, %v", who.id, got, err)
		}
		if got, err := r.text(who, 3, 0); err != nil || got != "Second reply" {
			t.Fatalf("entry 3 for user %d = %q, %v", who.id, got, err)
		}
	}
}

func TestReplyTextRefusesAnyoneWhoCannotReadTheConversation(t *testing.T) {
	r := newReplyEnv(t)
	if _, err := r.text(r.outsider, 2, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a member it isn't shared with: err = %v", err)
	}
	if _, err := r.e.svc.ReplyText(context.Background(), r.ws+1, r.owner.id, r.conv.ID, 2, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another workspace: err = %v", err)
	}
	if _, err := r.e.svc.ReplyText(context.Background(), r.ws, r.owner.id, r.conv.ID+100, 2, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another conversation: err = %v", err)
	}
	if _, err := r.e.db.Exec(`DELETE FROM conversation_members WHERE conversation_id = ? AND user_id = ?`, r.conv.ID, r.reader.id); err != nil {
		t.Fatal(err)
	}
	if _, err := r.text(r.reader, 2, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a reader whose share ended: err = %v", err)
	}
}

func TestReplyTextGivesOnlyAssistantTextAndNothingElse(t *testing.T) {
	r := newReplyEnv(t)
	for name, at := range map[string][2]int64{
		"a user message":      {1, 0},
		"a tool result":       {2, 1},
		"past the entry":      {2, 2},
		"a tool call only":    {5, 0},
		"an entry that isn't": {4, 0},
		"an entry before":     {0, 0},
	} {
		if got, err := r.text(r.owner, at[0], int(at[1])); !errors.Is(err, ErrNoReply) || got != "" {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestReplyTextGivesNothingWhenAccessEndsWhileItReads(t *testing.T) {
	r := newReplyEnv(t)
	r.e.rt.onEntries = func() {
		_, _ = r.e.db.Exec(`DELETE FROM conversation_members WHERE conversation_id = ? AND user_id = ?`, r.conv.ID, r.reader.id)
	}
	if got, err := r.text(r.reader, 2, 0); !errors.Is(err, ErrNotFound) || got != "" {
		t.Fatalf("text = %q, err = %v", got, err)
	}
}

func TestReplyTextSaysWhenTheAgentRuntimeIsOff(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	e.svc.agent = nil
	if _, err := e.svc.ReplyText(context.Background(), ws, owner.id, conv.ID, 1, 0); !errors.Is(err, ErrNoTranscript) {
		t.Fatalf("err = %v", err)
	}
}
