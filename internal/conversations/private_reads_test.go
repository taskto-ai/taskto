package conversations

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func (e *env) notePrivateReads(id int64, reads PrivateReads) {
	e.t.Helper()
	marks := map[PrivateReads]privateMarks{PrivateReadsPossible: {filesSent: true}, PrivateReadsRead: {read: true}}[reads]
	if err := raisePrivateMarks(e.t.Context(), e.db, id, marks); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) privateReads(id int64) PrivateReads {
	e.t.Helper()
	got, err := privateMarksOf(e.t.Context(), e.db, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return got.level()
}

func TestOnlyTheOwnerLearnsWhatTheAgentReadAndSharingStaysAllowed(t *testing.T) {
	l, owner := newLinkEnv(t)
	viewer, poster, outsider := l.invite(owner, l.ws, "viewer@example.com"), l.invite(owner, l.ws, "poster@example.com"), l.invite(owner, l.ws, "outsider@example.com")
	conv := owner.create(l.ws, nil)
	endpoint := path(l.ws, fmt.Sprintf("/%d/share-availability", conv.ID))
	for _, want := range []PrivateReads{PrivateReadsNone, PrivateReadsPossible, PrivateReadsRead} {
		l.notePrivateReads(conv.ID, want)
		got := decode[ShareAvailability](t, owner.expect(http.StatusOK, http.MethodGet, endpoint, nil))
		if got.PrivateReads != want || got.PrivateAttachments {
			t.Fatalf("the owner's answer = %+v, want %s and shareable", got, want)
		}
	}
	for role, c := range map[string]*client{RoleViewer: viewer, RoleParticipant: poster} {
		owner.expect(http.StatusOK, http.MethodPut, path(l.ws, fmt.Sprintf("/%d/members/%d", conv.ID, c.id)), map[string]any{"role": role, "private_reads": PrivateReadsRead})
	}
	for name, c := range map[string]*client{"viewer": viewer, "participant": poster} {
		c.expectCode(http.StatusForbidden, "conversation_read_only", http.MethodGet, endpoint, nil)
		for _, rest := range []string{"", fmt.Sprintf("/%d", conv.ID), fmt.Sprintf("/%d/members", conv.ID)} {
			if body := c.expect(http.StatusOK, http.MethodGet, path(l.ws, rest), nil).Body.String(); strings.Contains(body, "private_reads") {
				t.Fatalf("a %s learns of the owner's private space from %q: %s", name, rest, body)
			}
		}
	}
	outsider.expect(http.StatusNotFound, http.MethodGet, endpoint, nil)
}

func TestWhatWasReadNeverGoesDown(t *testing.T) {
	l, owner := newLinkEnv(t)
	conv := owner.create(l.ws, nil)
	l.notePrivateReads(conv.ID, PrivateReadsRead)
	l.notePrivateReads(conv.ID, PrivateReadsPossible)
	if got := l.privateReads(conv.ID); got != PrivateReadsRead {
		t.Fatalf("private reads = %s, want read", got)
	}
}

func TestPrivateReadsFollowALinkedConversation(t *testing.T) {
	l, owner := newLinkEnv(t)
	earlier := l.withTranscript(owner, "Earlier", "we agreed on the plan")
	l.notePrivateReads(earlier.ID, PrivateReadsRead)
	current, plain := owner.create(l.ws, nil), owner.create(l.ws, nil)
	l.send(owner, current, "continue from "+l.link(earlier.ID))
	l.send(owner, plain, "hello")
	if got, other := l.privateReads(current.ID), l.privateReads(plain.ID); got != PrivateReadsRead || other != PrivateReadsNone {
		t.Fatalf("linked = %s, unlinked = %s", got, other)
	}
}

func TestPrivateReadsFollowIntoAChildInItsTransaction(t *testing.T) {
	l, owner := newLinkEnv(t)
	parent, child := owner.create(l.ws, nil), owner.create(l.ws, nil)
	l.notePrivateReads(parent.ID, PrivateReadsPossible)
	tx, err := l.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := inheritContentMarks(t.Context(), tx, parent.ID, child.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := l.privateReads(child.ID); got != PrivateReadsPossible {
		t.Fatalf("the child = %s, want possible", got)
	}
}

func TestAConversationAnAppOfThePrivateSpaceStartsIsRecorded(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	var private, shared int64
	if err := e.db.QueryRow(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, ws, owner.id).Scan(&private); err != nil {
		t.Fatal(err)
	}
	if err := e.db.QueryRow(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, ws).Scan(&shared); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		space, prompt int64
		want          PrivateReads
	}{
		{private, private, PrivateReadsRead},
		{shared, private, PrivateReadsRead},
		{shared, shared, PrivateReadsNone},
		{shared, 0, PrivateReadsPossible},
	} {
		started, err := e.svc.Start(t.Context(), Start{Workspace: ws, User: owner.id, Prompt: "go", PromptSpace: c.prompt,
			Origin: Origin{Kind: "app", Key: fmt.Sprintf("app:%d", i), SpaceID: c.space, AppID: 5}})
		if err != nil {
			t.Fatal(err)
		}
		if got := e.privateReads(started.Conversation.ID); got != c.want {
			t.Fatalf("started from space %d with a prompt of space %d = %s, want %s", c.space, c.prompt, got, c.want)
		}
	}
}

func TestAGuestsCopySaysNothingOfTheOwnersPrivateSpace(t *testing.T) {
	l, owner := newLinkEnv(t)
	guest := l.invite(owner, l.ws, "guest@example.com")
	source := owner.create(l.ws, nil)
	l.notePrivateReads(source.ID, PrivateReadsRead)
	id, err := l.svc.recordCopy(t.Context(), Conversation{ID: source.ID, WorkspaceID: l.ws, Owner: Person{ID: owner.id}, viewer: owner.id, agentID: source.agentIDForTest(t, l.env)}, 90001, nil)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := func(conv int64) string { return path(l.ws, fmt.Sprintf("/%d/share-availability", conv)) }
	if got := decode[ShareAvailability](t, owner.expect(http.StatusOK, http.MethodGet, endpoint(id), nil)).PrivateReads; got != PrivateReadsNone {
		t.Fatalf("a copy = %s, want none", got)
	}
	guest.expect(http.StatusNotFound, http.MethodGet, endpoint(source.ID), nil)
}

func TestAShareIsRefusedUntilTheOwnerHasSeenWhatTheAgentRead(t *testing.T) {
	l, owner := newLinkEnv(t)
	reader, other := l.invite(owner, l.ws, "reader@example.com"), l.invite(owner, l.ws, "other@example.com")
	conv := owner.create(l.ws, nil)
	member := func(c *client) string { return path(l.ws, fmt.Sprintf("/%d/members/%d", conv.ID, c.id)) }
	owner.expect(http.StatusOK, http.MethodPut, member(reader), map[string]any{"role": RoleViewer})
	roles := func() string {
		var got string
		if err := l.db.QueryRow(`SELECT coalesce(group_concat(role), '') || '/' || (SELECT count(*) FROM audit_events WHERE action IN ('conversation_shared', 'conversation_share_changed'))
			FROM conversation_members WHERE conversation_id = ?`, conv.ID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := roles()
	for _, step := range []struct {
		now    PrivateReads
		unseen []any
	}{
		{PrivateReadsPossible, []any{nil, PrivateReadsNone}},
		{PrivateReadsRead, []any{nil, PrivateReadsNone, PrivateReadsPossible}},
	} {
		l.notePrivateReads(conv.ID, step.now)
		for _, seen := range step.unseen {
			for _, r := range []struct {
				to   *client
				body map[string]any
			}{
				{other, map[string]any{"role": RoleViewer}},
				{other, map[string]any{"role": RoleViewer, "if_new": true}},
				{other, map[string]any{"role": RoleParticipant}},
				{reader, map[string]any{"role": RoleParticipant}},
			} {
				if seen != nil {
					r.body["private_reads"] = seen
				}
				owner.expectCode(http.StatusConflict, "conversation_private_reads_unseen", http.MethodPut, member(r.to), r.body)
			}
		}
	}
	owner.expect(http.StatusBadRequest, http.MethodPut, member(other), map[string]any{"role": RoleViewer, "private_reads": "seen"})
	if after := roles(); after != before {
		t.Fatalf("refused shares changed %s to %s", before, after)
	}
	reader.expectCode(http.StatusForbidden, "conversation_read_only", http.MethodPut, member(other), map[string]any{"role": RoleViewer})
	other.expect(http.StatusNotFound, http.MethodPut, member(other), map[string]any{"role": RoleViewer})
	owner.expect(http.StatusOK, http.MethodPut, member(other), map[string]any{"role": RoleViewer, "private_reads": PrivateReadsRead})
}

func TestTheOwnerIsToldWhyItCannotBeTold(t *testing.T) {
	l, owner := newLinkEnv(t)
	older, coding := owner.create(l.ws, nil), owner.create(l.ws, nil)
	if _, err := l.db.Exec(`DELETE FROM conversation_private_reads WHERE conversation_id = ?`, older.ID); err != nil {
		t.Fatal(err)
	}
	causes := func(id int64) string {
		got := decode[ShareAvailability](t, owner.expect(http.StatusOK, http.MethodGet, path(l.ws, fmt.Sprintf("/%d/share-availability", id)), nil))
		return fmt.Sprintf("%s %v", got.PrivateReads, got.PrivateReadsCauses)
	}
	if got := causes(coding.ID); got != "none []" {
		t.Fatalf("a new chat = %s", got)
	}
	next := owner.create(l.ws, nil)
	if err := l.svc.receivePrivateReads(t.Context(), next.ID, []int64{older.ID}); err != nil {
		t.Fatal(err)
	}
	if got := causes(next.ID); got != "possible [unrecorded]" {
		t.Fatalf("a chat with the text of one that has no record = %s", got)
	}
	for _, id := range []int64{older.ID, coding.ID} {
		if got := causes(older.ID); id == older.ID && got != "possible [unrecorded]" {
			t.Fatalf("an older chat = %s", got)
		}
		if err := l.svc.MayReadPrivateSpace(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	if o, c := causes(older.ID), causes(coding.ID); o != "possible [files_sent unrecorded]" || c != "possible [files_sent]" {
		t.Fatalf("after a coding agent's turn: older %s, new %s", o, c)
	}
	later := owner.create(l.ws, nil)
	if err := l.svc.receivePrivateReads(t.Context(), later.ID, []int64{older.ID}); err != nil {
		t.Fatal(err)
	}
	if got := causes(later.ID); got != "possible [files_sent unrecorded]" {
		t.Fatalf("a chat with an older one's text = %s", got)
	}
}
