package conversations

import (
	"testing"
)

func TestACodingChildCarriesTheMarksOfItsParentBeforeItsPromptIsSent(t *testing.T) {
	for name, parent := range map[string]struct {
		mark func(*childEnv)
		want string
	}{
		"none":       {func(*childEnv) {}, noMarks},
		"owner-only": {func(f *childEnv) { f.setOwnerOnly(f.p.Conversation) }, ownerOnlyMark},
		"both":       {func(f *childEnv) { f.markParent() }, bothMarks},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			choice := f.choose()
			parent.mark(f)
			atSend := ""
			f.rt.mu.Lock()
			f.rt.onSubmit = func() {
				var child int64
				if f.db.QueryRow(`SELECT id FROM conversations WHERE origin LIKE 'child:%'`).Scan(&child) == nil {
					atSend = f.marks(child)
				}
			}
			f.rt.mu.Unlock()
			f.runningCodingChild(choice)
			if atSend != parent.want {
				t.Fatalf("the coding child when its prompt was sent: %q, want %q", atSend, parent.want)
			}
		})
		t.Run(name+" by rename", func(t *testing.T) {
			f := newCodingEnv(t)
			id := f.runningCodingChild(f.choose())
			parent.mark(f)
			if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "rename", ChildAction{ID: id, Round: 1, Text: "go on"}); err != nil {
				t.Fatal(err)
			}
			if got := f.marks(f.childOf(id).ID); got != parent.want {
				t.Fatalf("the coding child: %s, want %s", got, parent.want)
			}
		})
	}
}

func TestTheReplyOfAMarkedCodingChildMarksItsParentOrIsWithheld(t *testing.T) {
	for name, tc := range map[string]struct {
		mark, state, reply, parent string
	}{
		"plain":      {"UPDATE conversations SET owner_only_content = 0 WHERE id = ?", "done", "finished", noMarks},
		"owner-only": {"UPDATE conversations SET owner_only_content = 1 WHERE id = ?", "done", "finished", ownerOnlyMark},
		"mail":       {"UPDATE conversations SET owner_only_content = 1, account_content = 1 WHERE id = ?", "withheld", "", noMarks},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			id := f.runningCodingChild(f.choose())
			f.launchedAndEnded(id)
			f.finish(f.expect(id, "running"))
			f.tick()
			f.expect(id, "done")
			f.exec(tc.mark, f.childOf(id).ID)
			family, err := f.svc.Children(t.Context(), f.p, []int64{id})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.svc.ReceiveChildren(t.Context(), f.p, family); err != nil {
				t.Fatal(err)
			}
			if c := family.Children[0]; c.State != tc.state || c.Reply != tc.reply {
				t.Fatalf("the parent agent got %+v", c)
			}
			if got := f.marks(f.p.Conversation); got != tc.parent {
				t.Fatalf("the parent: %s, want %s", got, tc.parent)
			}
		})
	}
}
