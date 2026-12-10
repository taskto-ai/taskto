package knowledge

import (
	"fmt"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func TestDeletedDocuments(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	a := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("a"), "", alice, ""))
	must[Result](t)(s.Delete(ctx, sp, "a.md", a.Doc.Version, bob, ""))
	b := must[Result](t)(s.Put(ctx, sp, "b.md", []byte("b"), "", alice, ""))
	must[Result](t)(s.Delete(ctx, sp, "b.md", b.Doc.Version, alice, ""))
	p := must[DeletedDocumentList](t)(s.DeletedDocuments(ctx, sp, "", 1))
	if len(p.Documents) != 1 || p.Documents[0].Path != "b.md" || !p.Documents[0].Restorable || p.Documents[0].Commit != b.Commit || p.Next == "" {
		t.Fatalf("first page: %+v", p)
	}
	next := must[DeletedDocumentList](t)(s.DeletedDocuments(ctx, sp, p.Next, 1))
	if len(next.Documents) != 1 || next.Documents[0].Path != "a.md" || next.Documents[0].Author.Name != bob.Name {
		t.Fatalf("second page: %+v", next)
	}
	_, err := s.DeletedDocuments(ctx, access.Space{ID: sp.ID, WorkspaceID: sp.WorkspaceID, Access: access.None}, "", 1)
	wantErr(t, err, access.ErrNotFound)
	other := sp
	other.Generation++
	_, err = s.DeletedDocuments(ctx, other, p.Next, 1)
	if err == nil {
		t.Fatal("cursor accepted for another generation")
	}
	must[Result](t)(s.Restore(ctx, sp, "b.md", p.Documents[0].Commit, "", alice, ""))
	_, err = s.RestoreAbsent(ctx, sp, "b.md", p.Documents[0].Commit, alice, "")
	wantErr(t, err, ErrConflict)
	_, err = s.DeletedDocuments(ctx, sp, p.Next, 1)
	wantErr(t, err, ErrInvalid)
	p = must[DeletedDocumentList](t)(s.DeletedDocuments(ctx, sp, "", 20))
	if len(p.Documents) != 2 || p.Documents[0].Restorable {
		t.Fatalf("reused path: %+v", p)
	}
	must[Removed](t)(s.RemoveOldVersions(ctx, sp, "a.md", "", alice))
	p = must[DeletedDocumentList](t)(s.DeletedDocuments(ctx, sp, "", 20))
	for _, d := range p.Documents {
		if d.Path == "a.md" && d.Restorable {
			t.Fatalf("removed history restorable: %+v", p)
		}
	}
}

func TestDeletedDocumentsBoundedScan(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	a := must[Result](t)(s.Put(ctx, sp, "old.md", []byte("old"), "", alice, ""))
	must[Result](t)(s.Delete(ctx, sp, "old.md", a.Doc.Version, alice, ""))
	var version string
	for i := 0; i < 55; i++ {
		res := must[Result](t)(s.Put(ctx, sp, "other.md", []byte(fmt.Sprint(i)), version, alice, ""))
		version = res.Doc.Version
	}
	p := must[DeletedDocumentList](t)(s.DeletedDocuments(ctx, sp, "", 10))
	if len(p.Documents) != 0 || p.Next == "" {
		t.Fatalf("bounded scan: %+v", p)
	}
	p = must[DeletedDocumentList](t)(s.DeletedDocuments(ctx, sp, p.Next, 10))
	if len(p.Documents) != 1 || p.Documents[0].Path != "old.md" {
		t.Fatalf("next scan: %+v", p)
	}
}

func TestRestoreDeletedRefusesAChangedPath(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	first := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, ""))
	gone := must[Result](t)(s.Delete(ctx, sp, "a.md", first.Doc.Version, alice, ""))

	again := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("two"), "", bob, ""))
	_, err := s.RestoreDeleted(ctx, sp, "a.md", first.Commit, gone.Commit, alice, "")
	wantErr(t, err, ErrConflict)
	if doc := must[Doc](t)(s.Read(ctx, sp, "a.md", "")); string(doc.Content) != "two" {
		t.Fatalf("recreated document overwritten: %q", doc.Content)
	}

	again = must[Result](t)(s.Put(ctx, sp, "a.md", []byte("three"), again.Doc.Version, bob, ""))
	must[Result](t)(s.Delete(ctx, sp, "a.md", again.Doc.Version, bob, ""))
	_, err = s.RestoreDeleted(ctx, sp, "a.md", first.Commit, gone.Commit, alice, "")
	wantErr(t, err, ErrConflict)
	if _, err := s.Read(ctx, sp, "a.md", ""); err == nil {
		t.Fatal("a stale restore brought the document back")
	}
}

func TestRestoreDeletedRestoresTheDeletedPath(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	first := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, ""))
	gone := must[Result](t)(s.Delete(ctx, sp, "a.md", first.Doc.Version, alice, ""))
	must[Result](t)(s.RestoreDeleted(ctx, sp, "a.md", first.Commit, gone.Commit, alice, ""))
	if doc := must[Doc](t)(s.Read(ctx, sp, "a.md", "")); string(doc.Content) != "one" {
		t.Fatalf("restored content: %q", doc.Content)
	}
	_, err := s.RestoreDeleted(ctx, sp, "a.md", first.Commit, "", alice, "")
	wantErr(t, err, ErrInvalid)
}
