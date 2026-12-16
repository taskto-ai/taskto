package conversations

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
)

func listedIDs(t *testing.T, c *client, ws int64, query string) []int64 {
	t.Helper()
	got := []int64{}
	for id := range itemsOf(t, c, ws, query) {
		got = append(got, id)
	}
	slices.Sort(got)
	return got
}

func TestAnEmptyConversationIsNotListedButStillOpens(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	var bare []int64
	for range 5 {
		bare = append(bare, owner.createBare(ws, nil).ID)
	}

	if got := listedIDs(t, owner, ws, ""); len(got) != 0 {
		t.Fatalf("empty conversations are listed: %v", got)
	}
	if got := e.recent(ws, owner.id, 10); len(got) != 0 {
		t.Fatalf("empty conversations are recent: %v", got)
	}
	for _, id := range bare {
		owner.expect(http.StatusOK, http.MethodGet, path(ws, fmt.Sprintf("/%d", id)), nil)
		if n := e.countRows(`SELECT COUNT(*) FROM conversations WHERE id = ?`, id); n != 1 {
			t.Fatalf("conversation %d was removed", id)
		}
	}
}

func TestAConversationAppearsAtOnceWhenAMessageIsSent(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	quiet := owner.createBare(ws, nil)
	spoken := owner.createBare(ws, nil)

	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", spoken.ID)), map[string]any{"content": "hi"})

	if got := listedIDs(t, owner, ws, ""); !slices.Equal(got, []int64{spoken.ID}) {
		t.Fatalf("list = %v, want only %d (not %d)", got, spoken.ID, quiet.ID)
	}
	if got := e.recent(ws, owner.id, 10); !slices.Equal(got, []int64{spoken.ID}) {
		t.Fatalf("recent = %v, want only %d", got, spoken.ID)
	}
}

func TestAFirstTurnInFlightIsListed(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.createBare(ws, nil)
	var during []int64
	e.rt.onSubmit = func() { during = listedIDs(t, owner, ws, "") }

	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", conv.ID)), map[string]any{"content": "hi"})

	if !slices.Equal(during, []int64{conv.ID}) {
		t.Fatalf("while its first turn was being sent the list held %v, want %d", during, conv.ID)
	}
}

func TestAnEmptyConversationWithATitleOrPeopleOrInTheArchiveIsListed(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	named := owner.createBare(ws, map[string]any{"title": "Plans"})
	shared := owner.createBare(ws, nil)
	archived := owner.createBare(ws, nil)
	bare := owner.createBare(ws, nil)
	owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/members/%d", shared.ID, reader.id)), map[string]any{"role": "viewer"})
	owner.expect(http.StatusOK, http.MethodPatch, path(ws, fmt.Sprintf("/%d", archived.ID)), map[string]any{"archived": true})

	want := []int64{named.ID, shared.ID}
	slices.Sort(want)
	if got := listedIDs(t, owner, ws, ""); !slices.Equal(got, want) {
		t.Fatalf("the owner's list = %v, want %v (not %d)", got, want, bare.ID)
	}
	if got := listedIDs(t, owner, ws, "?archived=true"); !slices.Equal(got, []int64{archived.ID}) {
		t.Fatalf("the archive = %v, want %d", got, archived.ID)
	}
	if got := listedIDs(t, reader, ws, "?shared=true"); !slices.Equal(got, []int64{shared.ID}) {
		t.Fatalf("the reader's shared list = %v, want %d", got, shared.ID)
	}
}

func TestAStartedTurnMakesItsConversationListed(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	id := e.seed(ws, owner.id, "", day(1), false)
	if got := e.recent(ws, owner.id, 10); len(got) != 0 {
		t.Fatalf("a seeded empty conversation is recent: %v", got)
	}
	if err := e.svc.recordSubmission(context.Background(), id, recentAgent, 7, true); err != nil {
		t.Fatal(err)
	}
	if got := e.recent(ws, owner.id, 10); !slices.Equal(got, []int64{id}) {
		t.Fatalf("after its turn was recorded recent = %v, want %d", got, id)
	}
}

func TestAFirstNoteMakesItsConversationListed(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.createBare(ws, nil)
	var during []int64
	e.rt.onNote = func() { during = listedIDs(t, owner, ws, "") }

	owner.expect(http.StatusAccepted, http.MethodPost, notesPath(ws, conv.ID), map[string]any{"content": "checked", "request_id": "n-1"})

	if !slices.Equal(during, []int64{conv.ID}) {
		t.Fatalf("while its first note was being stored the list held %v, want %d", during, conv.ID)
	}
}

func TestAStartedConversationIsListedWhileItsPromptIsBeingSent(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	var during []int64
	e.rt.onSubmit = func() { during = e.recent(ws, owner.id, 10) }

	started, err := e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "app", Key: "app-effect:1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(during, []int64{started.Conversation.ID}) {
		t.Fatalf("while its prompt was being sent recent = %v, want %d", during, started.Conversation.ID)
	}
}
