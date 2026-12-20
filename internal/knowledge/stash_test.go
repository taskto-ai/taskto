package knowledge

import (
	"errors"
	"io/fs"
	"os"
	"testing"
)

func TestStashSetsTheFilesAsideAndUnstashBringsThemBackWhole(t *testing.T) {
	s, dataDir := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("x"), "", alice, ""))
	if err := s.StashSpace(sp); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sp.Dir(dataDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the directory remains: %v", err)
	}
	if _, err := os.Stat(sp.Dir(dataDir) + stashSuffix); err != nil {
		t.Fatalf("nothing was set aside: %v", err)
	}
	if _, err := s.Read(ctx, sp, "a.md", ""); !errors.Is(err, ErrSpaceRemoved) {
		t.Fatalf("a stashed space reads: %v", err)
	}
	if err := s.StashSpace(sp); err != nil {
		t.Fatalf("stashing it again: %v", err)
	}
	if err := s.UnstashSpace(sp); err != nil {
		t.Fatal(err)
	}
	doc, err := s.Read(ctx, sp, "a.md", "")
	if err != nil || string(doc.Content) != "x" {
		t.Fatalf("after unstash: %q, %v", doc.Content, err)
	}
	if err := s.UnstashSpace(sp); err != nil {
		t.Fatalf("unstashing it again: %v", err)
	}
}

func TestDropStashedSpaceRemovesOnlyTheSetAsideCopyAndIsRepeatable(t *testing.T) {
	s, dataDir := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("x"), "", alice, ""))
	if err := s.StashSpace(sp); err != nil {
		t.Fatal(err)
	}
	if err := s.DropStashedSpace(sp); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sp.Dir(dataDir) + stashSuffix); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the copy remains: %v", err)
	}
	if err := s.DropStashedSpace(sp); err != nil {
		t.Fatalf("dropping it again: %v", err)
	}
	s.ForgetSpace(sp)
}
