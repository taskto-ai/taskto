package clifiles_test

import (
	"errors"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliworker"
)

func TestAnEditIsSavedAsOneCommitByTheOwnerNamingTheCLI(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "one")
	w.put(w.alice, w.team, "b.md", "two")
	w.seed(w.alice, w.team, "Team")
	before, err := w.kb.Head(bg, w.space(w.alice, w.team))
	if err != nil {
		t.Fatal(err)
	}
	w.fw.edit(w.conv, "Team/a.md", "one edited")
	w.fw.edit(w.conv, "Team/b.md", "two edited")
	w.fw.edit(w.conv, "Team/c.md", "three")
	sum := w.svc.Finish(bg, w.turn())
	for _, p := range []string{"a.md", "b.md", "c.md"} {
		if c := changeOf(t, sum, p); c.Outcome != "saved" || c.Space != w.team {
			t.Fatalf("%s: %+v", p, c)
		}
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "one edited" {
		t.Fatalf("a.md = %q", got)
	}
	hist, err := w.kb.History(bg, w.space(w.alice, w.team), "a.md", "", 5)
	if err != nil {
		t.Fatal(err)
	}
	top := hist.Commits[0]
	if top.Author.Email != "alice@example.com" || top.Agent != "Claude Code" {
		t.Fatalf("commit = %+v", top)
	}
	after, _ := w.kb.Head(bg, w.space(w.alice, w.team))
	hist2, err := w.kb.History(bg, w.space(w.alice, w.team), "b.md", "", 5)
	if err != nil {
		t.Fatal(err)
	}
	if hist2.Commits[0].Commit != top.Commit || after == before || after != top.Commit {
		t.Fatalf("three files were not one commit: %s %s %s", before, after, hist2.Commits[0].Commit)
	}
	if again := w.svc.Finish(bg, w.turn()); len(again.Changes) != 0 {
		t.Fatalf("a second save found %+v", again.Changes)
	}
}

func TestAChangeMeanwhileIsKeptAndTheAgentsVersionSavedBesideIt(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "report.md", "v1")
	w.seed(w.alice, w.team, "Team")
	w.put(w.alice, w.team, "report.md", "theirs")
	w.fw.edit(w.conv, "Team/report.md", "agents")
	sum := w.svc.Finish(bg, w.turn())
	c := changeOf(t, sum, "report.md")
	if c.Outcome != "copied" || c.To != "report (2).md" {
		t.Fatalf("change = %+v", c)
	}
	if got, _ := w.content(w.alice, w.team, "report.md"); got != "theirs" {
		t.Fatalf("report.md = %q", got)
	}
	if got, _ := w.content(w.alice, w.team, "report (2).md"); got != "agents" {
		t.Fatalf("copy = %q", got)
	}
	if again := w.svc.Finish(bg, w.turn()); len(again.Changes) != 0 {
		t.Fatalf("saved again: %+v", again.Changes)
	}
}

func TestADeletedFileIsDeletedOrKeptByTheSameTable(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "gone.md", "x")
	w.put(w.alice, w.team, "busy.md", "y")
	w.seed(w.alice, w.team, "Team")
	w.put(w.alice, w.team, "busy.md", "y changed")
	w.fw.drop(w.conv, "Team/gone.md")
	w.fw.drop(w.conv, "Team/busy.md")
	sum := w.svc.Finish(bg, w.turn())
	if c := changeOf(t, sum, "gone.md"); c.Outcome != "deleted" {
		t.Fatalf("gone.md: %+v", c)
	}
	if c := changeOf(t, sum, "busy.md"); c.Outcome != "kept" {
		t.Fatalf("busy.md: %+v", c)
	}
	if _, ok := w.content(w.alice, w.team, "gone.md"); ok {
		t.Fatal("gone.md is still there")
	}
	if got, _ := w.content(w.alice, w.team, "busy.md"); got != "y changed" {
		t.Fatalf("busy.md = %q", got)
	}
}

func TestARenamedFileIsSavedAsAMove(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "old.md", "same content")
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/new.md", "same content")
	w.fw.drop(w.conv, "Team/old.md")
	sum := w.svc.Finish(bg, w.turn())
	if c := changeOf(t, sum, "old.md"); c.Outcome != "moved" || c.To != "new.md" {
		t.Fatalf("change = %+v", c)
	}
}

func TestAPathUnderAPrivateMarkOrOutsideEveryFolderIsRefused(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.mark(w.alice, w.team, "hr")
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/hr/new.md", "planted")
	w.fw.edit(w.conv, "Elsewhere/x.md", "outside")
	w.fw.edit(w.conv, "loose.md", "loose")
	sum := w.svc.Finish(bg, w.turn())
	if c := changeOf(t, sum, "hr/new.md"); c.Outcome != "refused" || c.Code != clifiles.CodePrivate {
		t.Fatalf("private: %+v", c)
	}
	for _, p := range []string{"Elsewhere/x.md", "loose.md"} {
		if c := changeOf(t, sum, p); c.Outcome != "refused" || c.Code != clifiles.CodeOutside {
			t.Fatalf("%s: %+v", p, c)
		}
	}
	for _, p := range []string{"hr/new.md", "x.md", "loose.md"} {
		if _, ok := w.content(w.alice, w.team, p); ok {
			t.Fatalf("%s was saved", p)
		}
	}
}

func TestASpaceTheOwnerOnlyReadsIsNotSaved(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.bob, w.reports, "r.md", "report")
	w.seed(w.alice, w.reports, "Reports")
	w.fw.edit(w.conv, "Reports/r.md", "edited")
	w.fw.edit(w.conv, "Reports/new.md", "new")
	sum := w.svc.Finish(bg, w.turn())
	for _, p := range []string{"r.md", "new.md"} {
		if c := changeOf(t, sum, p); c.Outcome != "refused" || c.Code != clifiles.CodeReadOnly {
			t.Fatalf("%s: %+v", p, c)
		}
	}
	if got, _ := w.content(w.bob, w.reports, "r.md"); got != "report" {
		t.Fatalf("r.md = %q", got)
	}
	if _, ok := w.content(w.bob, w.reports, "new.md"); ok {
		t.Fatal("new.md was saved in a space the owner only reads")
	}
}

func TestATruncatedCollectDeletesNothing(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.put(w.alice, w.team, "b.md", "b")
	w.seed(w.alice, w.team, "Team")
	w.fw.drop(w.conv, "Team/a.md")
	w.fw.edit(w.conv, "Team/b.md", "b edited")
	w.fw.truncated = true
	sum := w.svc.Finish(bg, w.turn())
	if _, ok := w.content(w.alice, w.team, "a.md"); !ok {
		t.Fatal("a file was deleted after a collect that stopped at a limit")
	}
	if c := changeOf(t, sum, "b.md"); c.Outcome != "saved" {
		t.Fatalf("b.md: %+v", c)
	}
}

func TestAMissingFolderIsForgottenAndNothingIsDeleted(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.seed(w.alice, w.team, "Team")
	delete(w.fw.disk, w.conv)
	sum := w.svc.Finish(bg, w.turn())
	if len(sum.Changes) != 0 {
		t.Fatalf("changes = %+v", sum.Changes)
	}
	if _, ok := w.content(w.alice, w.team, "a.md"); !ok {
		t.Fatal("a file was deleted because its folder was gone")
	}
	if w.rowCount(w.conv) != 0 {
		t.Fatal("the rows of a missing folder were kept")
	}
}

func TestACollectThatFailsKeepsTheRowsForALaterSave(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.fw.collectErr = errors.New("worker unreachable")
	if sum := w.svc.Finish(bg, w.turn()); sum.Unavailable != clifiles.ReasonCollect {
		t.Fatalf("summary = %+v", sum)
	}
	if w.rowCount(w.conv) != 1 {
		t.Fatal("the row was dropped")
	}
	w.fw.collectErr = nil
	if c := changeOf(t, w.svc.Finish(bg, w.turn()), "a.md"); c.Outcome != "saved" {
		t.Fatalf("change = %+v", c)
	}
}

func TestSkippedFilesAreReportedWithTheirSpace(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.seed(w.alice, w.team, "Team")
	w.fw.skipped = []cliworker.Skipped{{Path: "Team/link.md", Reason: cliworker.SkipLink}, {Path: "stray.md", Reason: cliworker.SkipNotRegular}}
	sum := w.svc.Finish(bg, w.turn())
	want := []cliworker.FilesSkip{{Space: w.team, Path: "link.md", Reason: "link"}, {Path: "stray.md", Reason: "not_regular"}}
	if !slices.Equal(sum.Skipped, want) {
		t.Fatalf("skipped = %+v", sum.Skipped)
	}
}

func TestASpaceOfAnotherGenerationIsNeverSaved(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "old team")
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.exec(`DELETE FROM spaces WHERE id = ?`, w.team)
	again := w.insert(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Team') RETURNING id`, w.team, w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, again, w.alice)
	if sum := w.svc.Finish(bg, w.turn()); len(sum.Changes) != 0 {
		t.Fatalf("changes = %+v", sum.Changes)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "old team" {
		t.Fatalf("an edit of the old space was saved into the new one: %q", got)
	}
}

func TestASpaceTheOwnerLeftIsNeverSaved(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.team, w.alice)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.team, w.bob)
	if sum := w.svc.Finish(bg, w.turn()); len(sum.Changes) != 0 || sum.Unavailable != "" {
		t.Fatalf("summary = %+v", sum)
	}
	if got, _ := w.content(w.bob, w.team, "a.md"); got != "a" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestADisabledAccountIsNeverSaved(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00Z' WHERE id = ?`, w.alice)
	if sum := w.svc.Finish(bg, w.turn()); sum.Unavailable != clifiles.ReasonDisabled || len(sum.Changes) != 0 {
		t.Fatalf("summary = %+v", sum)
	}
	w.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, w.alice)
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "a" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestARowThatWasNeverReadyIsNeverSaved(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.seed(w.alice, w.team, "Team")
	w.exec(`UPDATE cli_file_copies SET ready = 0`)
	w.exec(`DELETE FROM cli_file_manifest`)
	w.fw.edit(w.conv, "Team/stale.md", "left behind by a crashed send")
	if sum := w.svc.Finish(bg, w.turn()); len(sum.Changes) != 0 {
		t.Fatalf("changes = %+v", sum.Changes)
	}
	if _, ok := w.content(w.alice, w.team, "stale.md"); ok {
		t.Fatal("a file of a send that never finished was saved")
	}
}

func TestReleaseSavesThenRemovesAndKeepsTheFolderWhenTheSaveCannotBeMade(t *testing.T) {
	w := newWorld(t, nil)
	if err := w.svc.Release(bg, w.conv, true); err != nil {
		t.Fatal(err)
	}
	w.put(w.alice, w.team, "a.md", "a")
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.fw.collectErr = errors.New("worker unreachable")
	if err := w.svc.Release(bg, w.conv, true); err == nil {
		t.Fatal("a folder whose changes could not be collected was released")
	}
	if w.rowCount(w.conv) != 1 {
		t.Fatal("the rows were dropped")
	}
	w.fw.collectErr = nil
	if err := w.svc.Release(bg, w.conv, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited" {
		t.Fatalf("a.md = %q", got)
	}
	if len(w.fw.paths(w.conv)) != 0 || w.rowCount(w.conv) != 0 {
		t.Fatal("the folder was kept")
	}
}

func TestReleaseWithoutSavingDropsTheEditsAndTheFolder(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/a.md", "edited")
	if err := w.svc.Release(bg, w.conv, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "a" {
		t.Fatalf("a.md = %q", got)
	}
	if len(w.fw.paths(w.conv)) != 0 || w.rowCount(w.conv) != 0 {
		t.Fatal("the folder was kept")
	}
}

func TestReleaseSpaceRemovesEveryFolderHoldingACopyOfThatSpaceAndNoOther(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.put(w.alice, w.reports, "r.md", "r")
	w.seed(w.alice, w.team, "Team")
	other := w.conversation(w.alice)
	first := w.conv
	w.conv = other
	w.seed(w.alice, w.reports, "Reports")
	w.conv = first
	if err := w.svc.ReleaseSpace(bg, w.team, w.space(w.alice, w.team).Generation); err != nil {
		t.Fatal(err)
	}
	if w.rowCount(first) != 0 || len(w.fw.paths(first)) != 0 {
		t.Fatal("the folder with a copy of the space was kept")
	}
	if n := w.scalar(`SELECT count(*) FROM cli_file_manifest WHERE copy_id NOT IN (SELECT id FROM cli_file_copies)`); n != 0 {
		t.Fatalf("%d manifest rows left", n)
	}
	if w.rowCount(other) != 1 || len(w.fw.paths(other)) == 0 {
		t.Fatal("a folder with no copy of the space was released")
	}
	if len(w.fw.removed) != 1 || w.fw.removed[0] != first {
		t.Fatalf("removed = %v", w.fw.removed)
	}
	if err := w.svc.ReleaseSpace(bg, w.team, w.space(w.alice, w.team).Generation); err != nil {
		t.Fatalf("a second release failed: %v", err)
	}
}

func (w *world) scalar(q string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.db.QueryRow(q, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func TestAWriteLostBetweenTheCollectAndTheSaveIsRefusedAsReadOnly(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.fw.onCollect = func() {
		w.exec(`UPDATE space_members SET role = 'viewer' WHERE space_id = ? AND user_id = ?`, w.team, w.alice)
	}
	sum := w.svc.Finish(bg, w.turn())
	if c := changeOf(t, sum, "a.md"); c.Outcome != "refused" || c.Code != clifiles.CodeReadOnly {
		t.Fatalf("change = %+v", c)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "a" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestASpaceTheOwnerLeftBetweenTheCollectAndTheSaveIsDropped(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.exec(`UPDATE space_members SET role = 'editor' WHERE space_id = ? AND user_id = ?`, w.reports, w.alice)
	w.put(w.alice, w.reports, "r.md", "r")
	w.seed(w.alice, w.team, "Team")
	w.seed(w.alice, w.reports, "Reports")
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.fw.edit(w.conv, "Reports/r.md", "edited")
	w.fw.onCollect = func() {
		w.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.team, w.alice)
		w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.team, w.bob)
	}
	sum := w.svc.Finish(bg, w.turn())
	if c := changeOf(t, sum, "r.md"); c.Outcome != "saved" {
		t.Fatalf("r.md: %+v", c)
	}
	for _, c := range sum.Changes {
		if c.Space == w.team {
			t.Fatalf("a change of a space the owner left: %+v", c)
		}
	}
	if got, _ := w.content(w.bob, w.team, "a.md"); got != "a" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestAnAccountDisabledBetweenTheCollectAndTheSaveSavesNothingAndKeepsTheRows(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.seed(w.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.fw.onCollect = func() {
		w.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00Z' WHERE id = ?`, w.alice)
	}
	sum := w.svc.Finish(bg, w.turn())
	if sum.Unavailable != clifiles.ReasonDisabled || len(sum.Changes) != 0 {
		t.Fatalf("summary = %+v", sum)
	}
	if w.rowCount(w.conv) != 1 {
		t.Fatal("the rows were dropped")
	}
	w.fw.onCollect = nil
	w.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, w.alice)
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "a" {
		t.Fatalf("a.md = %q", got)
	}
	if c := changeOf(t, w.svc.Finish(bg, w.turn()), "a.md"); c.Outcome != "saved" {
		t.Fatalf("change = %+v", c)
	}
}
