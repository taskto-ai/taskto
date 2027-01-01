package knowledge

import (
	"testing"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
)

func TestSkillTextRejectsLinksAndAliases(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "SKILL.md", []byte("../../other"), "", alice, ""))
	_, err := s.SkillText(ctx, sp, "skill.md", 200)
	wantErr(t, err, ErrNotFound)
	err = s.write(ctx, sp, 0, false, func(r *repo) error {
		head := must[*object.Commit](t)(r.head())
		e := must[*object.TreeEntry](t)(r.entryAt(head, "SKILL.md"))
		e.Mode = filemode.Symlink
		tree, err := r.storeTree([]object.TreeEntry{*e})
		if err != nil {
			return err
		}
		h, old, _, err := r.newCommit(head, tree, alice, "link")
		if err != nil {
			return err
		}
		return r.setMain(h, old)
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.SkillText(ctx, sp, "SKILL.md", 200)
	wantErr(t, err, ErrNotFound)
}
