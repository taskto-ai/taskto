package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/db"
)

const ownerOnlyLine = "a line of a cloud file"

func (e *env) isOwnerOnly(id int64) bool {
	e.t.Helper()
	var marked bool
	if err := e.db.QueryRow(`SELECT owner_only_content FROM conversations WHERE id = ?`, id).Scan(&marked); err != nil {
		e.t.Fatal(err)
	}
	return marked
}

func (e *env) setOwnerOnly(id int64) {
	e.t.Helper()
	if _, err := e.db.Exec(`UPDATE conversations SET owner_only_content = 1 WHERE id = ?`, id); err != nil {
		e.t.Fatal(err)
	}
}

func (l linkEnv) refuseShare(owner, reader *client, conv Conversation) {
	l.t.Helper()
	owner.expectCode(http.StatusConflict, "conversation_private_attachments", http.MethodPut,
		path(l.ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id)), map[string]any{"role": "viewer"})
}

func (l linkEnv) shown(owner *client, conv Conversation) Conversation {
	l.t.Helper()
	return decode[Conversation](l.t, owner.expect(http.StatusOK, http.MethodGet, path(l.ws, fmt.Sprintf("/%d", conv.ID)), nil))
}

func (l linkEnv) leftOut(reply SendReply, source, current Conversation) {
	l.t.Helper()
	if fmt.Sprint(reply.Skipped) != fmt.Sprint([]LinkSkip{{source.ID, "unavailable"}}) || l.isOwnerOnly(current.ID) {
		l.t.Fatalf("reply = %+v, want the link left out as unavailable", reply)
	}
	in := l.lastInput(current)
	if strings.Contains(in.Content, ownerOnlyLine) || strings.Contains(in.Content, "Private talk") || len(entryOf(l.t, in).Attached) != 0 {
		l.t.Fatalf("owner-only text reached a conversation that others can read: %q", in.Content)
	}
}

func TestAConversationThatGetsOwnerOnlyTextThroughALinkCanNoLongerBeShared(t *testing.T) {
	for name, earlier := range map[string]int{"first message": 0, "later message": 1} {
		t.Run(name, func(t *testing.T) {
			l, owner := newLinkEnv(t)
			reader := l.invite(owner, l.ws, "reader@example.com")
			source := l.withTranscript(owner, "Private talk", ownerOnlyLine)
			l.setOwnerOnly(source.ID)
			current := owner.create(l.ws, nil)
			for range earlier {
				l.send(owner, current, "hello")
			}
			markedBefore := false
			l.rt.mu.Lock()
			l.rt.onSubmit = func() { markedBefore = l.isOwnerOnly(current.ID) }
			l.rt.mu.Unlock()

			reply := l.send(owner, current, "from "+l.link(source.ID))

			if !markedBefore {
				t.Fatal("the text was sent to the agent before the conversation was marked")
			}
			if len(reply.Skipped) != 0 || !strings.Contains(l.lastInput(current).Content, ownerOnlyLine) {
				t.Fatalf("reply = %+v, want the text attached", reply)
			}
			if !l.shown(owner, current).OwnerOnly {
				t.Fatal("the conversation doesn't tell its owner that it is owner-only")
			}
			l.refuseShare(owner, reader, current)
		})
	}
}

func TestALinkToAnOrdinaryConversationLeavesNoMark(t *testing.T) {
	l, owner := newLinkEnv(t)
	source := l.withTranscript(owner, "Earlier", "a plain line")
	current := owner.create(l.ws, nil)
	if reply := l.send(owner, current, l.link(source.ID)); len(reply.Skipped) != 0 || l.isOwnerOnly(current.ID) || l.shown(owner, current).OwnerOnly {
		t.Fatalf("reply = %+v, marked %v; want a plain link", reply, l.isOwnerOnly(current.ID))
	}
}

func TestTheMarkOfALinkedConversationIsReadAfterItsText(t *testing.T) {
	l, owner := newLinkEnv(t)
	source := l.withTranscript(owner, "Private talk", ownerOnlyLine)
	current := owner.create(l.ws, nil)
	agent := source.agentIDForTest(t, l.env)
	l.rt.mu.Lock()
	l.rt.onMessages = func(conv int64) {
		if conv == agent {
			l.setOwnerOnly(source.ID)
		}
	}
	l.rt.mu.Unlock()
	if reply := l.send(owner, current, l.link(source.ID)); !l.isOwnerOnly(current.ID) {
		t.Fatalf("reply = %+v; a mark made while the text was read was missed", reply)
	}
}

func TestALinkedConversationWhoseHistoryIsNotClassifiedIsClassifiedFirst(t *testing.T) {
	for name, tc := range map[string]struct {
		entries []string
		marked  bool
	}{
		"clean history":       {[]string{legacyQuestion(1), legacyReply(2, earlyAnswer)}, false},
		"a file was read":     {[]string{legacyQuestion(1), resultEntry(2, "f1", "read_file"), legacyReply(3, quotedPage)}, true},
		"it can't be settled": {nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			l, owner := newLinkEnv(t)
			source := l.withTranscript(owner, "Private talk", ownerOnlyLine)
			current := owner.create(l.ws, nil)
			if _, err := l.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, source.ID); err != nil {
				t.Fatal(err)
			}
			var raw []json.RawMessage
			for _, e := range tc.entries {
				raw = append(raw, json.RawMessage(e))
			}
			l.rt.mu.Lock()
			l.rt.rawEntries = map[int64][]json.RawMessage{source.agentIDForTest(t, l.env): raw}
			if tc.entries == nil {
				l.rt.onEntries = func() { l.rt.setErr(errors.New("entries unavailable")) }
			}
			l.rt.mu.Unlock()
			if tc.entries == nil {
				c, err := l.svc.reach(t.Context(), l.ws, owner.id, source.ID)
				if err != nil {
					t.Fatal(err)
				}
				if !l.svc.countsAsOwnerOnly(t.Context(), c) {
					t.Fatal("a history that can't be read counted as clean")
				}
				return
			}
			if reply := l.send(owner, current, l.link(source.ID)); l.isOwnerOnly(current.ID) != tc.marked || len(reply.Skipped) != 0 {
				t.Fatalf("reply = %+v, marked %v; want %v", reply, l.isOwnerOnly(current.ID), tc.marked)
			}
		})
	}
}

func TestAShareThatWinsKeepsOwnerOnlyTextOut(t *testing.T) {
	l, owner := newLinkEnv(t)
	reader := l.invite(owner, l.ws, "reader@example.com")
	source := l.withTranscript(owner, "Private talk", ownerOnlyLine)
	l.setOwnerOnly(source.ID)
	receive := func(conv Conversation) (Receipt, error) {
		return l.svc.ReceiveText(t.Context(), Principal{Conversation: conv.ID, Workspace: l.ws, User: owner.id}, source.ID)
	}

	shared := owner.create(l.ws, nil)
	owner.expect(http.StatusOK, http.MethodPut, path(l.ws, fmt.Sprintf("/%d/members/%d", shared.ID, reader.id)), map[string]any{"role": "viewer"})
	if got, err := receive(shared); err != nil || !got.Refused || got.OwnerOnly || l.isOwnerOnly(shared.ID) {
		t.Fatalf("a shared conversation received owner-only text: %+v, %v", got, err)
	}

	current := owner.create(l.ws, nil)
	if _, err := l.db.Exec(fmt.Sprintf(`CREATE TRIGGER a_share_came_first BEFORE UPDATE OF owner_only_content ON conversations WHEN NEW.id = %d
		BEGIN SELECT RAISE(IGNORE); END`, current.ID)); err != nil {
		t.Fatal(err)
	}
	refused := l.post(owner, current, map[string]any{"content": l.link(source.ID)})
	if refused.code != http.StatusConflict || !strings.Contains(refused.body, "conversation_busy") || strings.Contains(refused.body, ownerOnlyLine) || strings.Contains(refused.body, "Private talk") {
		t.Fatalf("a send whose conversation could not be marked = %d %s, want 409 conversation_busy with no text", refused.code, refused.body)
	}
	if n := l.inputsTo(current); n != 0 {
		t.Fatalf("the agent got %d messages of a refused send", n)
	}

	marked := owner.create(l.ws, nil)
	if got, err := receive(marked); err != nil || got.Refused || !got.OwnerOnly {
		t.Fatalf("receiving = %+v, %v", got, err)
	}
	l.refuseShare(owner, reader, marked)
}

func TestAConversationSharedWhileOwnerOnlyTextIsReadGetsNoneOfIt(t *testing.T) {
	l, owner := newLinkEnv(t)
	reader := l.invite(owner, l.ws, "reader@example.com")
	source := l.withTranscript(owner, "Private talk", ownerOnlyLine)
	l.setOwnerOnly(source.ID)
	current := owner.create(l.ws, nil)
	agent := source.agentIDForTest(t, l.env)
	l.rt.mu.Lock()
	l.rt.onMessages = func(conv int64) {
		if conv != agent {
			return
		}
		if _, err := l.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, current.ID, reader.id, owner.id); err != nil {
			t.Error(err)
		}
	}
	l.rt.mu.Unlock()
	l.leftOut(l.send(owner, current, l.link(source.ID)), source, current)
}

func (f *childEnv) childOf(job int64) Conversation {
	f.t.Helper()
	c := Conversation{WorkspaceID: f.p.Workspace}
	if err := f.db.QueryRow(`SELECT id FROM conversations WHERE origin = 'child:' || ?`, job).Scan(&c.ID); err != nil {
		f.t.Fatal(err)
	}
	return c
}

func TestAChildOfAnOwnerOnlyConversationIsMarkedWhenItIsCreated(t *testing.T) {
	for name, mark := range map[string]string{
		"marked":         `UPDATE conversations SET owner_only_content = 1 WHERE id = ?`,
		"not classified": `UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`,
		"ordinary":       "",
	} {
		t.Run(name, func(t *testing.T) {
			f := newChildEnv(t)
			reader := f.invite(f.owner, f.p.Workspace, "reader@example.com")
			f.delegate()
			a := f.open("a")
			if mark != "" {
				f.exec(mark, f.p.Conversation)
			}
			markedBefore := false
			f.rt.onSubmit = func() { markedBefore = f.isOwnerOnly(f.childOf(a).ID) }
			f.tick()
			child := f.childOf(a)
			if want := mark != ""; markedBefore != want || f.isOwnerOnly(child.ID) != want {
				t.Fatalf("the child is marked %v (before its prompt was sent: %v), want %v", f.isOwnerOnly(child.ID), markedBefore, want)
			}
			if mark == "" {
				return
			}
			f.finish(f.expect(a, "running"))
			f.tick()
			if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "adopt", ChildAction{ID: a, Round: 1}); err != nil {
				t.Fatal(err)
			}
			linkEnv{f.env, f.p.Workspace}.refuseShare(f.owner, reader, child)
		})
	}
}

func TestTextTheParentAgentSendsToAChildCarriesTheMark(t *testing.T) {
	for _, op := range []string{"send", "rename", "answer"} {
		t.Run(op, func(t *testing.T) {
			f := newChildEnv(t)
			var a int64
			if op == "answer" {
				a, _ = f.askedQuestion()
			} else {
				f.delegate()
				a = f.open("a")
				f.tick()
				f.finish(f.expect(a, "running"))
				f.tick()
			}
			child := f.childOf(a)
			f.setOwnerOnly(f.p.Conversation)
			if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, op, ChildAction{ID: a, Round: 1, Text: "Blue"}); err != nil {
				t.Fatal(err)
			}
			if !f.isOwnerOnly(child.ID) {
				t.Fatal("the child got the parent's text without its mark")
			}
		})
	}
}

func TestAnAnswerTheOwnerTypesToAChildCarriesNoMark(t *testing.T) {
	f := newChildEnv(t)
	a, _ := f.askedQuestion()
	f.setOwnerOnly(f.p.Conversation)
	f.owner.expect(204, "POST", f.endpoint("children/answer"), ChildAction{ID: a, Round: 1, Text: "Blue"})
	if f.isOwnerOnly(f.childOf(a).ID) {
		t.Fatal("the owner's own words marked the child")
	}
}

func TestAParentIsMarkedBeforeItReceivesAnOwnerOnlyChildsAnswer(t *testing.T) {
	f := newChildEnv(t)
	reader := f.invite(f.owner, f.p.Workspace, "reader@example.com")
	f.delegate()
	a, b := f.open("a"), f.open("b")
	f.tick()
	f.setOwnerOnly(f.childOf(b).ID)
	read := func(id int64) Family {
		t.Helper()
		family, err := f.svc.Children(t.Context(), f.p, []int64{id})
		if err != nil {
			t.Fatal(err)
		}
		return family
	}

	if err := f.svc.ReceiveChildren(t.Context(), f.p, read(a)); err != nil || f.isOwnerOnly(f.p.Conversation) {
		t.Fatalf("an ordinary child marked its parent, %v", err)
	}
	if err := f.svc.ReceiveChildren(t.Context(), f.p, read(b)); err != nil || f.isOwnerOnly(f.p.Conversation) {
		t.Fatalf("a child with no answer yet marked its parent, %v", err)
	}
	f.exec(`UPDATE conversation_children SET reply = 'the figure' WHERE id = ?`, b)
	if err := f.svc.ReceiveChildren(t.Context(), f.p, read(b)); err != nil || !f.isOwnerOnly(f.p.Conversation) {
		t.Fatalf("the parent has no mark, %v", err)
	}
	f.exec(`UPDATE conversations SET owner_only_content = 0 WHERE id = ?`, f.p.Conversation)
	family := read(b)
	f.exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, f.p.Conversation, reader.id, f.owner.id)
	if err := f.svc.ReceiveChildren(t.Context(), f.p, family); !errors.Is(err, ErrShared) {
		t.Fatalf("a parent shared by then = %v, want ErrShared", err)
	}
}

type refusingGate struct{}

func (refusingGate) Reserve(context.Context, budgets.Turn) (*budgets.Reservation, error) {
	return nil, &budgets.ExceededError{Cap: "1", Currency: "USD", Resets: "2026-02-01"}
}

func TestASendRefusedBeforeItsTextIsSentLeavesNoMark(t *testing.T) {
	l, owner := newLinkEnv(t)
	source := l.withTranscript(owner, "Private talk", ownerOnlyLine)
	l.setOwnerOnly(source.ID)
	current := owner.create(l.ws, nil)
	l.svc.SetBudgets(refusingGate{})
	owner.expectCode(http.StatusForbidden, "budget_exceeded", http.MethodPost, path(l.ws, fmt.Sprintf("/%d/messages", current.ID)), map[string]any{"content": l.link(source.ID)})
	if l.isOwnerOnly(current.ID) {
		t.Fatal("a send the spending cap refused left a mark")
	}
}

func TestAMarkOfASendThatFailsAtTheAgentIsShownToTheOwnerOnly(t *testing.T) {
	l, owner := newLinkEnv(t)
	source := l.withTranscript(owner, "Private talk", ownerOnlyLine)
	l.setOwnerOnly(source.ID)
	current := owner.create(l.ws, nil)
	l.rt.mu.Lock()
	l.rt.submitErr = errors.New("the agent runtime is gone")
	l.rt.mu.Unlock()
	if res := l.post(owner, current, map[string]any{"content": l.link(source.ID)}); res.code < 500 {
		t.Fatalf("the send = %d %s, want a failure", res.code, res.body)
	}
	if !l.shown(owner, current).OwnerOnly {
		t.Fatal("the owner isn't told that the conversation is owner-only after a failed send")
	}

	shared := owner.create(l.ws, nil)
	reader := l.invite(owner, l.ws, "reader@example.com")
	l.shareWith(owner, l.ws, shared.ID, reader)
	l.setOwnerOnly(shared.ID)
	if !l.shown(owner, shared).OwnerOnly || l.shown(reader, shared).OwnerOnly {
		t.Fatal("the mark must be shown to the owner and to nobody else")
	}
}

func TestAChildSharedWithOthersIsReportedAndDoesNotFailTheRest(t *testing.T) {
	f := newChildEnv(t)
	reader := f.invite(f.owner, f.p.Workspace, "reader@example.com")
	f.delegate()
	a, b := f.open("a"), f.open("b")
	f.tick()
	f.exec(`UPDATE conversation_children SET state = 'done', reply = 'an answer' WHERE id IN (?, ?)`, a, b)
	f.exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, f.childOf(b).ID, reader.id, f.owner.id)
	family, err := f.svc.Children(t.Context(), f.p, []int64{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if got := family.Children; len(got) != 2 || got[0].State != "done" || got[0].Reply != "an answer" || got[1].ID != b || got[1].State != "shared" || got[1].Reply != "" {
		t.Fatalf("children = %+v, want the first answer and the second as shared, with no reply", got)
	}
}

func TestTheMarkSentToAChildIsAsDurableAsAnyOther(t *testing.T) {
	f := newChildEnv(t)
	a, _ := f.askedQuestion()
	f.setOwnerOnly(f.p.Conversation)
	var file string
	if err := f.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&file); err != nil {
		t.Fatal(err)
	}
	hooks := &db.Hooks{}
	hooked, err := db.OpenHooked(t.Context(), file, hooks)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hooked.Close() })
	var mu sync.Mutex
	var seen []string
	hooks.Observe(func(query string) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, strings.Join(strings.Fields(query), " "))
	})
	f.svc.db = hooked
	err = f.svc.ActOnChild(t.Context(), f.p, f.sub, "answer", ChildAction{ID: a, Round: 1, Text: "Blue"})
	f.svc.db = f.db
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	full := slices.Index(seen, "PRAGMA synchronous = FULL")
	update := slices.IndexFunc(seen, func(q string) bool { return strings.HasPrefix(q, "UPDATE conversations SET owner_only_content = 1") })
	normal := slices.Index(seen, "PRAGMA synchronous = NORMAL")
	if full < 0 || update < full || normal < update {
		t.Fatalf("statements = %q, want FULL, then the mark, then NORMAL", seen)
	}
}

func TestAReadersStreamNeverCarriesWhatTheAgentReadInOtherConversations(t *testing.T) {
	for _, tool := range []string{"read_child_conversation", "wait_conversations", "search_conversations"} {
		t.Run(tool+" while it runs", func(t *testing.T) { viewerNeverReceivesLiveOutput(t, tool) })
		t.Run(tool+" when it has ended", func(t *testing.T) {
			e, srv, owner, ws, conv := newStreamEnv(t)
			reader := e.invite(owner, ws, "reader@example.com")
			e.shareWith(owner, ws, conv.ID, reader)
			mine, theirs := owner.openEvents(srv, ws, conv.ID), reader.openEvents(srv, ws, conv.ID)
			ended := line(map[string]any{"type": "value", "value": map[string]any{"docs": map[string]any{}, "entries": []any{
				map[string]any{"id": 1, "kind": "pi.assistant", "model": []any{map[string]any{"role": "assistant", "content": []any{
					map[string]any{"type": "toolCall", "id": "c1", "name": tool, "arguments": map[string]any{}}}}}},
				map[string]any{"id": 2, "kind": "pi.tool-result", "model": []any{map[string]any{"role": "toolResult", "toolCallId": "c1",
					"toolName": tool, "isError": false, "content": []any{textPart(fileText)}}}},
			}}})
			e.rt.watch(t, 0).send(t, ended)
			e.rt.watch(t, 1).send(t, ended)
			if got := mine.next().data; !strings.Contains(got, fileText) {
				t.Fatalf("the owner's stream lost the answer: %s", got)
			}
			if got := theirs.next().data; strings.Contains(got, fileText) {
				t.Fatalf("the reader's stream carries the answer: %s", got)
			}
		})
	}
}

func TestAWithheldAnswerIsInNoEventOfAStream(t *testing.T) {
	const secret = "the figure in the cloud file"
	f := newChildEnv(t)
	srv := httptest.NewServer(f.h)
	t.Cleanup(srv.Close)
	reader := f.invite(f.owner, f.p.Workspace, "reader@example.com")
	f.delegate()
	a := f.open("a")
	f.tick()
	f.setOwnerOnly(f.childOf(a).ID)
	f.exec(`UPDATE conversation_children SET state = 'done', reply = ? WHERE id = ?`, secret, a)
	f.shareWith(f.owner, f.p.Workspace, f.p.Conversation, reader)

	streams := []*eventStream{f.owner.openEvents(srv, f.p.Workspace, f.p.Conversation), reader.openEvents(srv, f.p.Workspace, f.p.Conversation)}
	watches := []*fakeWatch{f.rt.watch(t, 0), f.rt.watch(t, 1)}
	family, err := f.svc.Children(t.Context(), f.p, []int64{a})
	if !errors.Is(err, ErrShared) || strings.Contains(fmt.Sprintf("%+v %v", family, err), secret) {
		t.Fatalf("a shared parent read %+v, %v", family, err)
	}
	refusal := line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{
		map[string]any{"id": 1, "kind": "pi.tool-result", "model": []any{map[string]any{"role": "toolResult", "toolCallId": "c1",
			"toolName": "read_child_conversation", "isError": true, "content": []any{textPart(err.Error())}}}},
	}}})
	for i, s := range streams {
		watches[i].send(t, refusal)
		watches[i].send(t, interruptedLine)
		for range 2 {
			if got := s.next().data; strings.Contains(got, secret) {
				t.Fatalf("stream %d carries the withheld answer: %s", i, got)
			}
		}
		if ev, err := s.read(); err == nil {
			t.Fatalf("stream %d sent another event: %+v", i, ev)
		}
	}
}
