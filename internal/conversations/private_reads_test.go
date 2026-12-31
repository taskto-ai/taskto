package conversations

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func (e *env) notePrivateReads(id int64, reads PrivateReads) {
	e.t.Helper()
	if err := NotePrivateReads(e.t.Context(), e.db, id, reads); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) privateReads(id int64) PrivateReads {
	e.t.Helper()
	got, err := privateReadsOf(e.t.Context(), e.db, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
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
		owner.expect(http.StatusOK, http.MethodPut, path(l.ws, fmt.Sprintf("/%d/members/%d", conv.ID, c.id)), map[string]any{"role": role})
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
	for space, want := range map[int64]PrivateReads{private: PrivateReadsRead, shared: PrivateReadsNone} {
		started, err := e.svc.Start(t.Context(), Start{Workspace: ws, User: owner.id, Prompt: "go",
			Origin: Origin{Kind: "app", Key: fmt.Sprintf("app:%d", space), SpaceID: space, AppID: 5}})
		if err != nil {
			t.Fatal(err)
		}
		if got := e.privateReads(started.Conversation.ID); got != want {
			t.Fatalf("started from space %d = %s, want %s", space, got, want)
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
