package conversations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
)

type failingReads struct {
	Runtime
	errs map[int64]error
}

func (r failingReads) Entries(ctx context.Context, conversation, before int64, limit int) (json.RawMessage, error) {
	if err := r.errs[conversation]; err != nil {
		return nil, err
	}
	return r.Runtime.Entries(ctx, conversation, before, limit)
}

var errInternalRuntime = &agentrt.StatusError{Code: http.StatusInternalServerError, Message: "internal error"}

func (c citationEnv) failReads(err error, conversations ...Conversation) {
	c.t.Helper()
	errs := map[int64]error{}
	for _, conv := range conversations {
		errs[conv.agentIDForTest(c.t, c.env)] = err
	}
	c.svc.agent = func(context.Context) (Runtime, error) { return failingReads{c.rt, errs}, nil }
}

func (c citationEnv) exec(query string, args ...any) {
	c.t.Helper()
	if _, err := c.db.Exec(query, args...); err != nil {
		c.t.Fatal(err)
	}
}

func (c citationEnv) bind(conv Conversation) {
	c.t.Helper()
	c.exec(`INSERT INTO skill_folders (conversation_id, space_id, generation, folder) VALUES (?, 7, 1, 'work')`, conv.ID)
}

func (c citationEnv) makeBusy(conversations ...Conversation) {
	c.t.Helper()
	busy := map[int64]bool{}
	for _, conv := range conversations {
		busy[conv.agentIDForTest(c.t, c.env)] = true
	}
	c.rt.mu.Lock()
	c.rt.busy = busy
	c.rt.mu.Unlock()
}

func (c citationEnv) stillPending(conv Conversation) {
	c.t.Helper()
	if pending, marked, err := c.svc.legacyState(c.t.Context(), conv.ID); err != nil || !pending || marked {
		c.t.Fatalf("conversation %d is pending %v, marked %v, %v; want still pending", conv.ID, pending, marked, err)
	}
}

func (c citationEnv) receiverOf(conv Conversation) Principal {
	return Principal{Conversation: conv.ID, Workspace: c.ws, User: c.owner.id}
}

func (c citationEnv) publicTextCode(conv Conversation) apierr.Code {
	c.t.Helper()
	p, err := c.svc.PublicSource(c.t.Context(), c.ws, c.owner.id, conv.ID)
	if err != nil {
		c.t.Fatal(err)
	}
	_, err = c.svc.PublicText(c.t.Context(), p)
	var refused *apierr.Error
	if err != nil && !errors.As(err, &refused) {
		c.t.Fatal(err)
	}
	if refused == nil {
		return ""
	}
	return refused.Code
}

func TestTextOfAConversationBoundToASkillFolderIsFollowed(t *testing.T) {
	c := newCitationEnv(t)
	bound, receiver := c.owner.create(c.ws, nil), c.owner.create(c.ws, nil)
	c.bind(bound)
	if got, err := c.svc.ReceiveText(t.Context(), c.receiverOf(receiver), bound.ID); err != nil || !got.OwnerOnly || !c.isOwnerOnly(receiver.ID) {
		t.Fatalf("receiving its text = %+v, %v, receiver marked %v", got, err, c.isOwnerOnly(receiver.ID))
	}
	if code := c.publicTextCode(bound); code != apierr.CodeConversationPrivateAttachments {
		t.Fatalf("publishing it = %q", code)
	}
	tx, err := c.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := c.receiverOf(bound).CheckPublishable(t.Context(), tx); err == nil {
		t.Fatal("a snapshot of it can be saved")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	older := c.older(searchResult(1, bound.ID))
	c.sweep()
	c.settled(older, true)
}

func TestAChildOfAConversationBoundToASkillFolderIsMarked(t *testing.T) {
	f := newChildEnv(t)
	f.exec(`INSERT INTO skill_folders (conversation_id, space_id, generation, folder) VALUES (?, 7, 1, 'work')`, f.p.Conversation)
	f.delegate()
	a := f.open("a")
	f.tick()
	if !f.isOwnerOnly(f.childOf(a).ID) {
		t.Fatal("the child has no mark")
	}
}

func TestAReceiverIsNotMarkedForASourceThatIsOnlyBusy(t *testing.T) {
	for name, tc := range map[string]struct {
		entry  string
		marked bool
	}{
		"ordinary": {legacyQuestion(1), false},
		"private":  {resultEntry(1, "f1", "read_file"), true},
	} {
		t.Run(name, func(t *testing.T) {
			l, owner := newLinkEnv(t)
			source := l.withTranscript(owner, "Private talk", ownerOnlyLine)
			linked, searching := owner.create(l.ws, nil), owner.create(l.ws, nil)
			if _, err := l.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, source.ID); err != nil {
				t.Fatal(err)
			}
			agent := source.agentIDForTest(t, l.env)
			l.rt.mu.Lock()
			l.rt.rawEntries = map[int64][]json.RawMessage{agent: {json.RawMessage(tc.entry)}}
			l.rt.busy = map[int64]bool{agent: true}
			l.rt.mu.Unlock()
			got, err := l.svc.ReceiveText(t.Context(), Principal{Conversation: searching.ID, Workspace: l.ws, User: owner.id}, source.ID)
			if err != nil || got.OwnerOnly != tc.marked || len(got.Unsettled) != 0 || l.isOwnerOnly(searching.ID) != tc.marked {
				t.Fatalf("a search hit on it = %+v, %v; want marked %v", got, err, tc.marked)
			}
			if reply := l.send(owner, linked, l.link(source.ID)); len(reply.Skipped) != 0 || l.isOwnerOnly(linked.ID) != tc.marked {
				t.Fatalf("a link to it = %+v, marked %v; want %v", reply, l.isOwnerOnly(linked.ID), tc.marked)
			}
		})
	}
}

func TestTextOfASourceThatCannotBeJudgedIsLeftOutWithNoMark(t *testing.T) {
	c := newCitationEnv(t)
	unsettled, private := c.older(legacyQuestion(1)), c.owner.create(c.ws, nil)
	c.setOwnerOnly(private.ID)
	c.failReads(errInternalRuntime, unsettled)
	receiver := c.owner.create(c.ws, nil)
	got, err := c.svc.ReceiveText(t.Context(), c.receiverOf(receiver), unsettled.ID)
	if err != nil || got.OwnerOnly || got.Refused || len(got.Unsettled) != 1 || got.Unsettled[0] != unsettled.ID || c.isOwnerOnly(receiver.ID) {
		t.Fatalf("received = %+v, %v, marked %v", got, err, c.isOwnerOnly(receiver.ID))
	}
	if got, err = c.svc.ReceiveText(t.Context(), c.receiverOf(receiver), unsettled.ID, private.ID); err != nil || !got.OwnerOnly || len(got.Unsettled) != 0 || !c.isOwnerOnly(receiver.ID) {
		t.Fatalf("with a private one too = %+v, %v", got, err)
	}
	if got, err = c.svc.ReceiveText(t.Context(), c.receiverOf(receiver), unsettled.ID); err != nil || len(got.Unsettled) != 0 || got.Refused {
		t.Fatalf("a receiver that is marked already = %+v, %v; want the text", got, err)
	}
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	c.addViewerToMarked(receiver, reader)
	if got, err = c.svc.ReceiveText(t.Context(), c.receiverOf(receiver), unsettled.ID); err != nil || len(got.Unsettled) != 1 {
		t.Fatalf("a marked receiver that others read = %+v, %v; want it left out", got, err)
	}
}

func (c citationEnv) addViewerToMarked(conv Conversation, reader *client) {
	c.t.Helper()
	c.exec(`UPDATE conversations SET owner_only_content = 0 WHERE id = ?`, conv.ID)
	c.addViewer(conv, reader)
	c.exec(`UPDATE conversations SET owner_only_content = 1 WHERE id = ?`, conv.ID)
}

func TestALinkToAConversationThatCannotBeJudgedIsLeftOut(t *testing.T) {
	l, owner := newLinkEnv(t)
	source := l.withTranscript(owner, "Private talk", ownerOnlyLine)
	current := owner.create(l.ws, nil)
	if _, err := l.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, source.ID); err != nil {
		t.Fatal(err)
	}
	l.svc.agent = func(context.Context) (Runtime, error) {
		return failingReads{l.rt, map[int64]error{source.agentIDForTest(t, l.env): errInternalRuntime}}, nil
	}
	l.leftOut(l.send(owner, current, l.link(source.ID)), source, current)
	if l.isOwnerOnly(current.ID) {
		t.Fatal("the receiver was marked for text it didn't get")
	}
}

func TestAParentGetsTheAnswerOfARunningOrdinaryChildWithNoMark(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	a := f.open("a")
	f.tick()
	child := f.childOf(a)
	f.exec(`UPDATE conversation_children SET reply = 'half way' WHERE id = ?`, a)
	f.exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id IN (?, ?)`, f.p.Conversation, child.ID)
	agent := child.agentIDForTest(t, f.env)
	f.rt.mu.Lock()
	f.rt.rawEntries[agent] = []json.RawMessage{json.RawMessage(legacyQuestion(1))}
	f.rt.busy = map[int64]bool{agent: true, f.p.AgentConversation: true}
	f.rt.mu.Unlock()
	receive := func() (ChildStatus, int) {
		t.Helper()
		family, err := f.svc.Children(t.Context(), f.p, []int64{a})
		if err != nil {
			t.Fatal(err)
		}
		notReady, err := f.svc.ReceiveChildren(t.Context(), f.p, family)
		if err != nil || f.isOwnerOnly(f.p.Conversation) {
			t.Fatalf("receiving = %v, parent marked %v", err, f.isOwnerOnly(f.p.Conversation))
		}
		return family.Children[0], notReady
	}
	if got, notReady := receive(); notReady != 0 || got.Reply != "half way" {
		t.Fatalf("a running child = %+v, %d not ready", got, notReady)
	}
	agentFor := f.svc.agent
	f.svc.agent = func(context.Context) (Runtime, error) {
		return failingReads{f.rt, map[int64]error{agent: errInternalRuntime}}, nil
	}
	if got, notReady := receive(); notReady != 1 || got.State != childNotReady || got.carriesText() || got.ID != a {
		t.Fatalf("a child that can't be judged = %+v, %d not ready", got, notReady)
	}
	f.svc.agent = agentFor
}

func TestACopyIsJudgedByItsOtherEntriesUnlessItIsOlderThanTheFirstScan(t *testing.T) {
	copied := entryLine(map[string]any{"id": 1, "kind": copyKind, "model": []any{map[string]any{"role": "user", "content": "hi"}}})
	c := newCitationEnv(t)
	ordinary, private, before := c.older(copied, legacyQuestion(2)), c.older(copied, resultEntry(2, "f1", "read_file")), c.older(copied)
	c.exec(`UPDATE conversations SET unchecked_copy = 1 WHERE id = ?`, before.ID)
	c.sweep()
	c.settled(ordinary, false)
	c.settled(private, true)
	c.settled(before, true)
}

func (c citationEnv) publish(conv Conversation, live bool) {
	c.t.Helper()
	var hash, sealed, messages any
	if live {
		hash, sealed, messages = fmt.Sprint("hash", conv.ID), []byte("x"), "[]"
	}
	c.exec(`INSERT INTO conversation_publications (conversation_id, agent_id, owner_id, workspace_id, version, token_hash, token_sealed, messages, updated_at)
		SELECT id, agent_id, owner_id, workspace_id, 1, ?, ?, ?, '2026-01-01T00:00:00.000Z' FROM conversations WHERE id = ?`, hash, sealed, messages, conv.ID)
}

func TestAPublishedConversationIsClassifiedBeforeTheOthers(t *testing.T) {
	c := newCitationEnv(t)
	plain, withdrawn, published := c.older(legacyQuestion(1)), c.older(legacyQuestion(1)), c.older(legacyQuestion(1))
	c.publish(withdrawn, false)
	c.publish(published, true)
	first, err := c.svc.pendingScans(t.Context(), true, 0)
	if err != nil || len(first) != 1 || first[0].id != published.ID {
		t.Fatalf("classified first = %+v, %v; want only %d", first, err, published.ID)
	}
	rest, err := c.svc.pendingScans(t.Context(), false, 0)
	if err != nil || len(rest) != 2 || rest[0].id != plain.ID || rest[1].id != withdrawn.ID {
		t.Fatalf("the others = %+v, %v", rest, err)
	}
}

func TestABusySharedConversationIsTriedAgainDuringTheLongPass(t *testing.T) {
	l := newLegacyEnv(t, legacyQuestion(1))
	for range classifyBatch + 1 {
		l.older(legacyQuestion(1))
	}
	last := l.older(legacyQuestion(1))
	l.makeBusy(l.current)
	agent, lastAgent := l.current.agentIDForTest(t, l.env), last.agentIDForTest(t, l.env)
	var order []int64
	l.svc.agent = func(context.Context) (Runtime, error) {
		return watchedReads{l.rt, func(conversation int64) {
			if len(order) == 20 {
				l.makeBusy()
			}
			order = append(order, conversation)
		}}, nil
	}
	l.sweep()
	l.settled(l.current, false)
	l.settled(last, false)
	at := func(conversation int64) int {
		found := -1
		for i, c := range order {
			if c == conversation {
				found = i
			}
		}
		return found
	}
	if at(agent) > at(lastAgent) {
		t.Fatalf("the shared conversation was settled after the whole pass: read %d of %d", at(agent), len(order))
	}
}

type watchedReads struct {
	Runtime
	seen func(conversation int64)
}

func (r watchedReads) Entries(ctx context.Context, conversation, before int64, limit int) (json.RawMessage, error) {
	r.seen(conversation)
	return r.Runtime.Entries(ctx, conversation, before, limit)
}

func logged(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	kept := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(kept) })
	return &out
}

func TestAConversationWhoseHistoryCannotBeReadIsMarkedAfterSeveralPasses(t *testing.T) {
	broken := map[string]error{"a server error": errInternalRuntime, "it is gone": &agentrt.StatusError{Code: http.StatusNotFound, Message: "unknown conversation"}}
	for name, failure := range broken {
		t.Run(name, func(t *testing.T) {
			c := newCitationEnv(t)
			source := c.older(legacyQuestion(1))
			receiver := c.older(searchResult(1, source.ID))
			c.failReads(failure, source)
			out := logged(t)
			for range maxUnreadable - 1 {
				c.sweep()
				c.stillPending(source)
			}
			if n := strings.Count(out.String(), fmt.Sprintf("conversation=%d ", source.ID)); n != 1 {
				t.Fatalf("%d lines name the conversation, want one: %s", n, out)
			}
			c.sweep()
			c.settled(source, true)
			c.sweep()
			c.settled(receiver, true)
		})
	}
}

func TestAHistoryWithBrokenEntriesIsMarkedAfterSeveralPasses(t *testing.T) {
	c := newCitationEnv(t)
	source := c.older(legacyQuestion(1))
	agent := source.agentIDForTest(t, c.env)
	c.svc.agent = func(context.Context) (Runtime, error) { return garbled{c.rt, agent}, nil }
	for range maxUnreadable {
		c.stillPending(source)
		c.sweep()
	}
	c.settled(source, true)
}

type garbled struct {
	Runtime
	conversation int64
}

func (r garbled) Entries(ctx context.Context, conversation, before int64, limit int) (json.RawMessage, error) {
	if conversation == r.conversation {
		return json.RawMessage(`{"entries":[{"id":"x"}],"before":3}`), nil
	}
	return r.Runtime.Entries(ctx, conversation, before, limit)
}

func TestARuntimeThatIsDownMarksNothing(t *testing.T) {
	for name, down := range map[string]error{
		"no connection":       errors.New("connection refused"),
		"not ready":           &agentrt.StatusError{Code: http.StatusServiceUnavailable, Message: "starting"},
		"every history fails": errInternalRuntime,
	} {
		t.Run(name, func(t *testing.T) {
			c := newCitationEnv(t)
			first, second := c.older(legacyQuestion(1)), c.older(legacyQuestion(1))
			c.failReads(down, first, second)
			for range 2 * maxUnreadable {
				if err := c.svc.classifyPending(t.Context()); err == nil && name != "every history fails" {
					t.Fatal("a pass with the runtime down succeeded")
				}
			}
			c.stillPending(first)
			c.stillPending(second)
			c.failReads(nil)
			c.sweep()
			c.settled(first, false)
			c.settled(second, false)
		})
	}
}

func TestTheOwnerIsToldThatAHistoryCannotBeRead(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	source := c.older(legacyQuestion(1))
	for name, conv := range map[string]Conversation{"itself": source, "its source": c.older(searchResult(1, source.ID))} {
		t.Run(name, func(t *testing.T) {
			c.failReads(errInternalRuntime, source)
			c.owner.expectCode(http.StatusConflict, "conversation_unreadable", http.MethodPut, path(c.ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id)), map[string]any{"role": "viewer"})
			if code := c.publicTextCode(conv); code != apierr.CodeConversationUnreadable {
				t.Fatalf("publishing = %q", code)
			}
		})
	}
	shared := c.older(legacyQuestion(1))
	c.exec(`UPDATE conversations SET owner_only_scan = 0 WHERE id = ?`, shared.ID)
	c.addViewer(shared, reader)
	c.failReads(errInternalRuntime, shared)
	reader.expectCode(http.StatusConflict, "conversation_unreadable", http.MethodPost, path(c.ws, fmt.Sprintf("/%d/copy", shared.ID)), map[string]any{})
}

func TestAParentIsLookedUpByItsKey(t *testing.T) {
	c := newCitationEnv(t)
	rows, err := c.db.Query(`EXPLAIN QUERY PLAN `+childParentSQL, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail)
	}
	if err := rows.Err(); err != nil || !strings.Contains(plan.String(), "INTEGER PRIMARY KEY (rowid=?)") {
		t.Fatalf("the plan is %q, %v", plan.String(), err)
	}
}

func TestSourcesThatReadEachOtherAreWalkedOnce(t *testing.T) {
	c := newCitationEnv(t)
	const size = 30
	var ring []Conversation
	var ids []int64
	for range size {
		conv := c.older()
		ring, ids = append(ring, conv), append(ids, conv.ID)
	}
	for _, conv := range ring {
		c.transcript(conv, searchResult(1, ids...))
	}
	current := c.older(searchResult(1, ids...))
	reads := 0
	rt := watchedReads{c.rt, func(int64) {
		reads++
		c.svc.forgetHistories()
	}}
	if err := c.svc.readAhead(t.Context(), rt, Conversation{ID: current.ID, WorkspaceID: c.ws, Owner: Person{ID: c.owner.id}, agentID: current.agentIDForTest(t, c.env)}); err != nil {
		t.Fatal(err)
	}
	if reads > size+1 {
		t.Fatalf("%d reads for %d sources", reads, size)
	}
}

func TestSourcesAreJudgedInTheOrderTheirTextCame(t *testing.T) {
	c := newCitationEnv(t)
	private := c.older(resultEntry(1, "f1", "read_file"))
	var entries []string
	for i := range 20 {
		entries = append(entries, searchResult(i+2, c.older(legacyQuestion(1)).ID))
	}
	current := c.older(append([]string{searchResult(1, private.ID)}, entries...)...)
	reads := 0
	rt := watchedReads{c.rt, func(int64) { reads++ }}
	v, err := c.svc.legacyVerdictOf(t.Context(), rt, Conversation{ID: current.ID, WorkspaceID: c.ws, Owner: Person{ID: c.owner.id}, agentID: current.agentIDForTest(t, c.env)})
	if err != nil || !v.affected || v.first != 1 || reads != 2 {
		t.Fatalf("verdict = %+v, %v after %d reads; want held from entry 1 after two", v, err, reads)
	}
}

func TestADisabledOwnersConversationIsNotLoggedAtEveryPass(t *testing.T) {
	c := newCitationEnv(t)
	doc := c.doc(privateSpace, "plan.md")
	current := c.older(c.noteEntry(1, "see "+doc))
	c.svc.SetPrivateSpaceCheck(func(context.Context, int64, int64, int64) (bool, error) { return false, access.ErrDisabled })
	out := logged(t)
	for range 2 {
		if err := c.svc.classifyPending(t.Context()); err != nil {
			t.Fatalf("the pass is reported as incomplete: %v", err)
		}
	}
	if out.Len() != 0 {
		t.Fatalf("logged: %s", out)
	}
	if held, err := holdsOwnerOnly(t.Context(), c.db, current.ID); err != nil || !held {
		t.Fatalf("held %v, %v", held, err)
	}
}
