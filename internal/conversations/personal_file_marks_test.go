package conversations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func (c citationEnv) markedBeforeSending(conv func() int64) *bool {
	marked := new(bool)
	c.rt.mu.Lock()
	defer c.rt.mu.Unlock()
	c.rt.onSubmit = func() { *marked = c.isOwnerOnly(conv()) }
	return marked
}

func TestAMessageAboutAPersonalFileMarksItsConversationBeforeItIsSent(t *testing.T) {
	c := newCitationEnv(t)
	attached := c.file("attachments/2026-12-06/notes.md")
	for name, tc := range map[string]struct {
		body   map[string]any
		marked bool
	}{
		"attached": {map[string]any{"content": "read it", "attachments": []FileRef{attached}}, true},
		"cited":    {map[string]any{"content": "see " + c.doc(privateSpace, "plan.md")}, true},
		"private":  {map[string]any{"content": "read it", "private": true}, true},
		"ordinary": {map[string]any{"content": "see " + c.doc(52, "plan.md")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			current := c.owner.create(c.ws, nil)
			before := c.markedBeforeSending(func() int64 { return current.ID })
			if res := c.linkEnv.post(c.owner, current, tc.body); res.code != http.StatusAccepted {
				t.Fatalf("the send = %d %s", res.code, res.body)
			}
			if *before != tc.marked || c.isOwnerOnly(current.ID) != tc.marked {
				t.Fatalf("marked %v before the send and %v after it, want %v", *before, c.isOwnerOnly(current.ID), tc.marked)
			}
		})
	}
}

func TestTextAboutAPersonalFileMarksTheConversationsItMovesTo(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	source := c.withTranscript(c.owner, "Plan", "what the file says")
	if res := c.post(c.owner, source, "see "+c.doc(privateSpace, "plan.md")); res.code != http.StatusAccepted {
		t.Fatalf("the send = %d %s", res.code, res.body)
	}
	current := c.owner.create(c.ws, nil)
	c.send(c.owner, current, c.link(source.ID))
	if !c.isOwnerOnly(current.ID) {
		t.Fatal("the text of a conversation about a personal file moved on without a mark")
	}
	c.linkEnv.refuseShare(c.owner, reader, current)
}

func TestANoteOrATitleThatNamesAPersonalFileMarksItsConversation(t *testing.T) {
	c := newCitationEnv(t)
	for name, tc := range map[string]struct {
		space  int64
		marked bool
	}{"a private document": {privateSpace, true}, "a shared one": {52, false}} {
		t.Run(name, func(t *testing.T) {
			text := c.doc(tc.space, "plan.md")
			noted, renamed := c.owner.create(c.ws, nil), c.owner.create(c.ws, nil)
			c.owner.expect(http.StatusAccepted, http.MethodPost, notesPath(c.ws, noted.ID), map[string]any{"content": text})
			c.owner.expect(http.StatusOK, http.MethodPatch, path(c.ws, fmt.Sprintf("/%d", renamed.ID)), map[string]any{"title": text})
			created := decode[Conversation](t, c.owner.expect(http.StatusCreated, http.MethodPost, path(c.ws, ""), map[string]any{"title": text}))
			for way, conv := range map[string]Conversation{"noted": noted, "renamed": renamed, "created": created} {
				if c.isOwnerOnly(conv.ID) != tc.marked {
					t.Errorf("%s: marked %v, want %v", way, !tc.marked, tc.marked)
				}
			}
		})
	}
}

func TestAStartAboutAPersonalFileMarksItsConversationBeforeItIsSent(t *testing.T) {
	doc := newCitationEnv(t).doc(privateSpace, "plan.md")
	for name, tc := range map[string]struct {
		change func(*Start)
		marked bool
	}{
		"cited in the prompt": {func(st *Start) { st.Prompt = "see " + doc }, true},
		"named in the title":  {func(st *Start) { st.Title = "about " + doc }, true},
		"private":             {func(st *Start) { st.Private = true }, true},
		"ordinary":            {func(*Start) {}, false},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCitationEnv(t)
			st := Start{Workspace: c.ws, User: c.owner.id, Prompt: "hello", Origin: Origin{Kind: "routine", Key: "routine-run:1", RoutineID: 2}}
			tc.change(&st)
			before := c.markedBeforeSending(func() int64 {
				var id int64
				if err := c.db.QueryRow(`SELECT id FROM conversations WHERE origin = 'routine-run:1'`).Scan(&id); err != nil {
					t.Error(err)
				}
				return id
			})
			if _, err := c.svc.Start(t.Context(), st); err != nil {
				t.Fatal(err)
			}
			if *before != tc.marked {
				t.Fatalf("marked before the send = %v, want %v", *before, tc.marked)
			}
		})
	}
}

func TestAPrivateStartIsRefusedInAConversationOthersAlreadyRead(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	started, err := c.startRoutine("routine-run:1", "hello")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`,
		started.Conversation.ID, reader.id, c.owner.id); err != nil {
		t.Fatal(err)
	}
	_, err = c.svc.Start(t.Context(), Start{Workspace: c.ws, User: c.owner.id, Prompt: "again", Private: true,
		Origin: Origin{Kind: "routine", Key: "routine-run:1", RoutineID: 2}})
	if !errors.Is(err, ErrCitesPrivateFile) || c.inputsTo(started.Conversation) != 1 {
		t.Fatalf("the start = %v with %d prompts sent, want ErrCitesPrivateFile and one", err, c.inputsTo(started.Conversation))
	}
}

func TestAnAgentThatNamesAChildAfterAPersonalFileMarksIt(t *testing.T) {
	f := newChildEnv(t)
	f.svc.SetPrivateSpaceCheck(func(context.Context, int64, int64, int64) (bool, error) { return false, nil })
	f.delegate()
	a := f.open("a")
	f.tick()
	f.finish(f.expect(a, "running"))
	f.tick()
	child := f.childOf(a)
	for title, marked := range map[string]bool{"Plain": false, fmt.Sprintf("[x](/w/%d/files/plan)", f.p.Workspace): true} {
		f.exec(`UPDATE conversations SET owner_only_content = 0 WHERE id = ?`, child.ID)
		if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "rename", ChildAction{ID: a, Round: 1, Text: title}); err != nil {
			t.Fatal(err)
		}
		if f.isOwnerOnly(child.ID) != marked {
			t.Errorf("a child named %q is marked %v, want %v", title, !marked, marked)
		}
	}
}
