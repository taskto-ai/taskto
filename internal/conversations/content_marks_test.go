package conversations

import (
	"fmt"
	"testing"
)

func (e *env) marks(id int64) string {
	e.t.Helper()
	return fmt.Sprintf("owner-only %v, account %v", e.isOwnerOnly(id), e.holdsAccountContent(id))
}

const (
	noMarks       = "owner-only false, account false"
	ownerOnlyMark = "owner-only true, account false"
	bothMarks     = "owner-only true, account true"
)

func TestAMailChatIsRefusedAsALinkAndLeavesNoMarkWhileAnOwnerOnlyOneLinksAndMarks(t *testing.T) {
	l, owner := newLinkEnv(t)
	mail := l.withTranscript(owner, "Mail", accountSecret)
	l.turnAccountToolsOn(mail.ID)
	if !l.markAccountContent(mail, owner.id) {
		t.Fatal("not marked")
	}
	private := l.withTranscript(owner, "Private talk", ownerOnlyLine)
	l.setOwnerOnly(private.ID)
	current := owner.create(l.ws, nil)

	for name, content := range map[string]string{
		"mail alone":       l.link(mail.ID),
		"owner-only, mail": l.link(private.ID) + " and " + l.link(mail.ID),
		"mail, owner-only": l.link(mail.ID) + " and " + l.link(private.ID),
	} {
		l.refusedLink(owner, current, content)
		if got := l.marks(current.ID); got != noMarks {
			t.Fatalf("%s: a refused link left %s", name, got)
		}
	}

	if reply := l.send(owner, current, l.link(private.ID)); len(reply.Skipped) != 0 {
		t.Fatalf("skipped = %+v", reply.Skipped)
	}
	if got := l.marks(current.ID); got != ownerOnlyMark {
		t.Fatalf("an owner-only link left %s", got)
	}
}

func TestAChildGetsExactlyTheMarksOfItsParent(t *testing.T) {
	parents := map[string]struct {
		mark func(*childEnv)
		want string
	}{
		"none":       {func(*childEnv) {}, noMarks},
		"owner-only": {func(f *childEnv) { f.setOwnerOnly(f.p.Conversation) }, ownerOnlyMark},
		"both":       {func(f *childEnv) { f.markParent() }, bothMarks},
	}
	for name, parent := range parents {
		t.Run(name+" at creation", func(t *testing.T) {
			f := newChildEnv(t)
			parent.mark(f)
			f.delegate()
			id := f.open("one")
			f.tick()
			if got := f.marks(f.childOf(id).ID); got != parent.want {
				t.Fatalf("the child: %s, want %s", got, parent.want)
			}
		})
		for _, op := range []string{"send", "rename"} {
			t.Run(name+" by "+op, func(t *testing.T) {
				f := newChildEnv(t)
				f.delegate()
				id := f.open("one")
				f.tick()
				f.finish(f.expect(id, "running"))
				f.tick()
				parent.mark(f)
				if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, op, ChildAction{ID: id, Round: 1, Text: "go on"}); err != nil {
					t.Fatal(err)
				}
				if got := f.marks(f.childOf(id).ID); got != parent.want {
					t.Fatalf("the child: %s, want %s", got, parent.want)
				}
			})
		}
		t.Run(name+" by answer", func(t *testing.T) {
			f := newChildEnv(t)
			id, _ := f.askedQuestion()
			parent.mark(f)
			if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "answer", ChildAction{ID: id, Round: 1, Text: "Blue"}); err != nil {
				t.Fatal(err)
			}
			if got := f.marks(f.childOf(id).ID); got != parent.want {
				t.Fatalf("the child: %s, want %s", got, parent.want)
			}
		})
	}
}

func TestAChildsMailTextNeverReachesAParentWithoutItsMark(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	a, b := f.open("a"), f.open("b")
	f.tick()
	f.exec(`UPDATE conversation_children SET state = 'done', reply = ? WHERE id IN (?, ?)`, accountSecret, a, b)
	f.exec(`INSERT INTO conversation_child_files (child, path) VALUES (?, 'zanzibar.md')`, a)
	f.exec(`UPDATE conversations SET owner_only_content = 1, account_content = 1 WHERE id = ?`, f.childOf(a).ID)

	read := func() []ChildStatus {
		t.Helper()
		family, err := f.svc.Children(t.Context(), f.p, []int64{a, b})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.ReceiveChildren(t.Context(), f.p, family); err != nil {
			t.Fatal(err)
		}
		return family.Children
	}
	got := read()
	if got[0].State != "withheld" || got[0].Reply != "" || got[0].Question != nil || len(got[0].Files) != 0 || got[1].Reply != accountSecret {
		t.Fatalf("children = %+v, want the first withheld and the second given", got)
	}
	if marks := f.marks(f.p.Conversation); marks != noMarks {
		t.Fatalf("a parent that got nothing: %s", marks)
	}
	f.markParent()
	if got := read(); got[0].State != "done" || got[0].Reply != accountSecret {
		t.Fatalf("a parent with the mark got %+v", got[0])
	}
}
