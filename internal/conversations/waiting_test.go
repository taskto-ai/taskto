package conversations

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/waiting"
)

func (e *env) waitsFor(kind string, workspace, user int64, asking ...int64) waiting.List {
	e.t.Helper()
	for _, source := range e.svc.WaitingSources(func(context.Context, int64) ([]int64, error) { return asking, nil }) {
		if source.Kind != kind {
			continue
		}
		got, err := source.Read(e.t.Context(), workspace, user)
		if err != nil {
			e.t.Fatal(err)
		}
		return got
	}
	e.t.Fatalf("no source for %s", kind)
	return waiting.List{}
}

func (e *turnEnv) browsers() waiting.List {
	e.t.Helper()
	return e.waitsFor(waiting.KindBrowser, e.ws, e.owner.id)
}

func TestAHandOverWaitsUntilItsOwnerWritesAgain(t *testing.T) {
	e := newTurnEnv(t)
	sub := e.send(e.owner)
	e.handOver()
	e.end(turnDone, time.Second, sub)
	e.look()
	got := e.browsers()
	if len(got.Items) != 1 || got.Items[0].Target != waiting.Chat(e.c.ID) || got.Items[0].Since == nil || got.Items[0].Until != nil {
		t.Fatalf("handed over: %+v", got)
	}

	e.clock.advance(time.Minute)
	e.turns.runsErr = errors.New("down")
	e.send(e.owner)
	if got := e.browsers(); len(got.Items) != 0 || len(got.Unread) != 1 || *got.Unread[0].Target != waiting.Chat(e.c.ID) {
		t.Fatalf("written to while the runtime can't be asked: %+v", got)
	}
	e.turns.runsErr = nil
	if e.waiting() != 1 {
		t.Fatal("the record is closed already, so this shows nothing")
	}
	if got := e.browsers(); len(got.Items)+len(got.Unread) != 0 {
		t.Fatalf("answered, before the server looked again: %+v", got)
	}
	e.look()
	if got := e.browsers(); e.waiting() != 0 || len(got.Items)+len(got.Unread) != 0 {
		t.Fatalf("answered: %+v", got)
	}
}

func TestAHandOverStillWaitsAfterASendThatWasRefused(t *testing.T) {
	e := newTurnEnv(t)
	sub := e.send(e.owner)
	e.handOver()
	e.end(turnDone, time.Second, sub)
	e.look()
	e.clock.advance(time.Minute)
	if err := e.svc.watchRuns(t.Context(), e.db, e.c.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.browsers(); len(got.Items) != 1 || len(got.Unread) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestAChildsQuestionWaitsInItsParentWithTheTimeItWasAsked(t *testing.T) {
	f := newChildEnv(t)
	before := time.Now().Add(-time.Second)
	id, _ := f.askedQuestion()
	got := f.waitsFor(waiting.KindChildQuestion, f.p.Workspace, f.owner.id)
	if len(got.Items) != 1 || got.Items[0].Target != waiting.Chat(f.p.Conversation) || got.Items[0].Count != 1 || got.Items[0].Since == nil || got.Items[0].Since.Before(before) {
		t.Fatalf("got %+v", got)
	}
	f.owner.expect(204, "POST", f.endpoint("children/answer"), ChildAction{ID: id, Round: 1, Text: "Blue"})
	if got := f.waitsFor(waiting.KindChildQuestion, f.p.Workspace, f.owner.id); len(got.Items) != 0 {
		t.Fatalf("answered: %+v", got)
	}
}

func TestAPermissionOfARunningChildWaitsInItsParent(t *testing.T) {
	f := newCodingEnv(t)
	chat := f.childChat(f.runningCodingChild(f.choose())).ID
	f.svc.SetCLIQuestions(&askedQuestions{waits: map[int64]int{chat: 1, f.p.Conversation: 2}})
	got := f.waitsFor(waiting.KindPermission, f.p.Workspace, f.owner.id, chat, f.p.Conversation)
	if len(got.Items) != 1 || got.Items[0].Target != waiting.Chat(f.p.Conversation) || got.Items[0].Count != 3 {
		t.Fatalf("got %+v", got)
	}
}

func TestASuggestionWaitsForTheOwnerWithTheTimeItWasMade(t *testing.T) {
	l := newLiveEnv(t)
	before := time.Now().Add(-time.Second)
	url := l.suggest("a private idea")
	l.suggest("another")
	got := l.waitsFor(waiting.KindSuggestion, l.ws, l.owner.id)
	if len(got.Items) != 1 || got.Items[0].Count != 2 || got.Items[0].Since == nil || got.Items[0].Since.Before(before) {
		t.Fatalf("got %+v", got)
	}
	if got := l.waitsFor(waiting.KindSuggestion, l.ws, l.reader.id); len(got.Items) != 0 {
		t.Fatalf("its author was told %+v", got)
	}
	if _, err := l.db.Exec("UPDATE conversation_suggestions SET created_at = NULL WHERE id = (SELECT min(id) FROM conversation_suggestions)"); err != nil {
		t.Fatal(err)
	}
	if got := l.waitsFor(waiting.KindSuggestion, l.ws, l.owner.id); len(got.Items) != 1 || got.Items[0].Since != nil {
		t.Fatalf("one from before the upgrade: %+v", got)
	}
	l.owner.expect(204, "DELETE", url, nil)
	if got := l.waitsFor(waiting.KindSuggestion, l.ws, l.owner.id); len(got.Items) != 1 || got.Items[0].Count != 1 {
		t.Fatalf("after one was dismissed: %+v", got)
	}
}
