package knowledge

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
)

func TestCopyPrivateFileToTeam(t *testing.T) {
	w := newWorld(t, Options{})
	docs := func(sp access.Space, name string) string {
		return fmt.Sprintf("/api/workspaces/%d/spaces/%d/docs/%s", w.ws, sp.ID, name)
	}
	target := fmt.Sprintf("/api/workspaces/%d/spaces/%d/copy", w.ws, w.team.ID)
	expect(t, w.alice.do(http.MethodPut, docs(w.alicePrivate, "note.md"), map[string]string{"content": "private text"}), http.StatusCreated)
	req := CopyRequest{SourceSpace: w.alicePrivate.ID, SourcePath: "note.md", DestinationPath: "copy.md"}
	expect(t, w.alice.do(http.MethodPost, target, req), http.StatusCreated)
	if got := decode[DocReply](t, w.alice.do(http.MethodGet, docs(w.team, "copy.md"), nil)); got.Content == nil || *got.Content != "private text" {
		t.Fatalf("copy = %+v", got)
	}
	if got := decode[DocReply](t, w.alice.do(http.MethodGet, docs(w.alicePrivate, "note.md"), nil)); got.Content == nil || *got.Content != "private text" {
		t.Fatalf("source = %+v", got)
	}
	expect(t, w.alice.do(http.MethodPost, target, req), http.StatusConflict)
	req.DestinationPath = "other.md"
	expect(t, w.owner.do(http.MethodPost, target, req), http.StatusNotFound)
	expect(t, w.bob.do(http.MethodPost, target, req), http.StatusForbidden)
	req.SourcePath = "board.whiteboard.json"
	expect(t, w.alice.do(http.MethodPost, target, req), http.StatusBadRequest)
	req.SourcePath = "note.md"
	req.DestinationPath = "board.whiteboard.json"
	expect(t, w.alice.do(http.MethodPost, target, req), http.StatusBadRequest)
	req.DestinationPath = "missing.md"
	req.SourceSpace = w.team.ID
	expect(t, w.alice.do(http.MethodPost, target, req), http.StatusNotFound)
}

func TestCopyUnversionedFile(t *testing.T) {
	w := newWorld(t, Options{})
	src := fmt.Sprintf("/api/workspaces/%d/spaces/%d/docs/video.mp4", w.ws, w.alicePrivate.ID)
	dst := fmt.Sprintf("/api/workspaces/%d/spaces/%d", w.ws, w.team.ID)
	expect(t, w.alice.do(http.MethodPut, src, rawBody("video bytes")), http.StatusCreated)
	rec := w.alice.do(http.MethodPost, dst+"/copy", CopyRequest{w.alicePrivate.ID, "video.mp4", "copy.mp4"})
	expect(t, rec, http.StatusCreated)
	result := decode[Result](t, rec)
	if result.Doc == nil || result.Doc.Versioned {
		t.Fatalf("result = %+v", result)
	}
	rec = w.alice.do(http.MethodGet, dst+"/docs/copy.mp4?raw=true", nil)
	expect(t, rec, http.StatusOK)
	if rec.Body.String() != "video bytes" {
		t.Fatalf("bytes = %q", rec.Body.String())
	}
}

func TestCopyRejectsAnotherWorkspace(t *testing.T) {
	w := newWorld(t, Options{})
	rec := w.owner.do(http.MethodPost, "/api/workspaces", map[string]string{"name": "Other"})
	expect(t, rec, http.StatusCreated)
	created := decode[struct {
		Workspace auth.Membership `json:"workspace"`
	}](t, rec)
	other := w.private(w.owner, created.Workspace.WorkspaceID)
	target := fmt.Sprintf("/api/workspaces/%d/spaces/%d/copy", w.ws, w.team.ID)
	expect(t, w.owner.do(http.MethodPost, target, CopyRequest{other.ID, "note.md", "copy.md"}), http.StatusNotFound)
}

func TestCopySnapshotAndAccessRecheck(t *testing.T) {
	w := newWorld(t, Options{})
	source, err := w.e.spaces.Check(ctx, w.alice.id, w.alicePrivate.ID)
	if err != nil {
		t.Fatal(err)
	}
	dest, err := w.e.spaces.Check(ctx, w.alice.id, w.team.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.e.store.Put(ctx, source, "note.md", []byte("captured"), "", alice, "")
	if err != nil {
		t.Fatal(err)
	}
	_, captured, err := w.e.store.Stream(ctx, source, "note.md", "")
	if err != nil {
		t.Fatal(err)
	}
	defer captured.Close()
	_, err = w.e.store.Delete(ctx, source, "note.md", "", alice, "")
	if err != nil {
		t.Fatal(err)
	}
	guard := func() (func(), error) { return w.e.spaces.CopyBarrier(ctx, w.alice.id, source, dest) }
	_, err = w.e.store.putFileGuarded(ctx, dest, "copy.md", captured, "", alice, "", guard)
	if err != nil {
		t.Fatal(err)
	}
	got, err := w.e.store.Read(ctx, dest, "copy.md", "")
	if err != nil || string(got.Content) != "captured" {
		t.Fatalf("copy = %q, %v", got.Content, err)
	}
	expect(t, w.owner.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members/%d", w.ws, w.team.ID, w.alice.id), nil), http.StatusNoContent)
	_, err = w.e.store.putFileGuarded(ctx, dest, "refused.md", strings.NewReader("captured"), "", alice, "", guard)
	if !errors.Is(err, access.ErrNotFound) {
		t.Fatalf("revoked access = %v", err)
	}
	if _, err := w.e.store.Read(ctx, dest, "refused.md", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("refused file = %v", err)
	}
}
