package clifiles_test

import (
	"errors"
	"io"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/knowledge"
)

func (w *world) saved(c cliworker.FilesChange) (string, error) {
	w.t.Helper()
	name := c.Path
	if c.To != "" {
		name = c.To
	}
	entry, f, err := w.kb.Open(bg, w.space(w.alice, c.Space), name, c.Commit)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if entry.Version != c.Version {
		w.t.Fatalf("%s at %s is version %s, not %s", name, c.Commit, entry.Version, c.Version)
	}
	body, err := io.ReadAll(f)
	return string(body), err
}

func (w *world) expectSaved(c cliworker.FilesChange, outcome, want string) {
	w.t.Helper()
	if c.Outcome != outcome || c.Commit == "" || c.Version == "" {
		w.t.Fatalf("change = %+v, want %s with its commit and version", c, outcome)
	}
	if got, err := w.saved(c); err != nil || got != want {
		w.t.Fatalf("%s reads %q, %v; want %q", c.Path, got, err, want)
	}
}

func TestEverySavedFileResolvesToTheTurnsVersionAfterLaterEdits(t *testing.T) {
	w := newWorld(t, nil)
	for name, content := range map[string]string{"edit.md": "one", "old.md": "same", "busy.md": "base", "back.md": "base", "gone.md": "x", "kept.md": "x"} {
		w.put(w.alice, w.team, name, content)
	}
	w.seed(w.alice, w.team, "Team")
	w.put(w.alice, w.team, "busy.md", "theirs")
	w.put(w.alice, w.team, "kept.md", "theirs")
	sp := w.space(w.alice, w.team)
	if _, err := w.kb.Delete(bg, sp, "back.md", "", editor, ""); err != nil {
		t.Fatal(err)
	}
	w.fw.edit(w.conv, "Team/edit.md", "agent edit")
	w.fw.edit(w.conv, "Team/busy.md", "agent busy")
	w.fw.edit(w.conv, "Team/back.md", "agent back")
	w.fw.edit(w.conv, "Team/new.md", "same")
	w.fw.edit(w.conv, "Team/clip.mp4", "frames")
	w.fw.drop(w.conv, "Team/old.md")
	w.fw.drop(w.conv, "Team/gone.md")
	w.fw.drop(w.conv, "Team/kept.md")

	sum := w.svc.Finish(bg, w.turn())

	for _, name := range []string{"edit.md", "busy (2).md", "back.md", "new.md"} {
		w.put(w.alice, w.team, name, "later")
	}
	w.expectSaved(changeOf(t, sum, "edit.md"), "saved", "agent edit")
	w.expectSaved(changeOf(t, sum, "busy.md"), "copied", "agent busy")
	w.expectSaved(changeOf(t, sum, "back.md"), "restored", "agent back")
	w.expectSaved(changeOf(t, sum, "old.md"), "moved", "same")
	w.expectSaved(changeOf(t, sum, "clip.mp4"), "saved", "frames")
	for name, outcome := range map[string]string{"gone.md": "deleted", "kept.md": "kept"} {
		if c := changeOf(t, sum, name); c.Outcome != outcome || c.Commit != "" || c.Version != "" {
			t.Fatalf("%s = %+v, want %s with no version", name, c, outcome)
		}
	}
}

func TestARemovedVersionOfATurnIsGoneAndNeverANewerOne(t *testing.T) {
	w := newWorld(t, nil)
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/a.md", "the turn's")
	w.fw.edit(w.conv, "Team/clip.mp4", "the turn's frames")
	sum := w.svc.Finish(bg, w.turn())
	doc, clip := changeOf(t, sum, "a.md"), changeOf(t, sum, "clip.mp4")
	w.expectSaved(doc, "saved", "the turn's")

	sp := w.space(w.alice, w.team)
	w.put(w.alice, w.team, "clip.mp4", "newer frames")
	if got, err := w.saved(clip); !errors.Is(err, knowledge.ErrNotKept) {
		t.Fatalf("a replaced unversioned file reads %q, %v", got, err)
	}
	w.fw.edit(w.conv, "Team/other.mp4", "other frames")
	other := changeOf(t, w.svc.Finish(bg, w.turn()), "other.mp4")
	w.expectSaved(other, "saved", "other frames")
	if _, err := w.kb.Delete(bg, sp, "other.mp4", other.Version, editor, ""); err != nil {
		t.Fatal(err)
	}
	if got, err := w.saved(other); !errors.Is(err, knowledge.ErrNotKept) {
		t.Fatalf("a deleted unversioned file reads %q, %v", got, err)
	}
	later := w.put(w.alice, w.team, "a.md", "newer")
	if _, err := w.kb.RemoveOldVersions(bg, sp, "a.md", later, editor); err != nil {
		t.Fatal(err)
	}
	if got, err := w.saved(doc); !errors.Is(err, knowledge.ErrNotFound) {
		t.Fatalf("a removed version reads %q, %v", got, err)
	}
}
