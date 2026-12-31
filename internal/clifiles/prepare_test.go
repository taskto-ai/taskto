package clifiles_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/knowledge"
)

func TestPrepareWritesEveryReadableSpaceUnderItsFolder(t *testing.T) {
	w := newWorld(t, nil)
	mine := w.private(w.alice)
	w.put(w.alice, mine, "notes.md", "my notes")
	w.put(w.alice, w.team, "plan/q1.md", "team plan")
	w.put(w.alice, w.reports, "r.md", "report")
	p := w.prepare()
	if !p.Available || p.Summary.Unavailable != "" {
		t.Fatalf("prepared = %+v", p)
	}
	want := []string{"My files/notes.md", "Reports/r.md", "Team/plan/q1.md"}
	if got := w.fw.paths(w.conv); !slices.Equal(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	if n := w.rowCount(w.conv); n != 3 {
		t.Fatalf("rows = %d", n)
	}
}

func TestPrepareNamesThePrivateFolderItChose(t *testing.T) {
	t.Run("with its usual name, in the first turn and the next", func(t *testing.T) {
		w := newWorld(t, nil)
		for range 2 {
			if p := w.prepare(); !p.Available || p.PrivateFolder != "My files" {
				t.Fatalf("prepared = %+v", p)
			}
		}
	})
	t.Run("numbered when a team space has the name", func(t *testing.T) {
		w := newWorld(t, nil)
		w.exec(`UPDATE spaces SET name = 'My files' WHERE id = ?`, w.team)
		w.put(w.alice, w.team, "a.md", "a")
		w.seed(w.alice, w.team, "My files")
		mine := w.private(w.alice)
		for range 2 {
			p := w.prepare()
			if !p.Available || p.PrivateFolder != "My files (2)" {
				t.Fatalf("prepared = %+v", p)
			}
			w.fw.edit(w.conv, p.PrivateFolder+"/penguin.svg", "drawn")
			if c := changeOf(t, w.svc.Finish(bg, w.turn()), "penguin.svg"); c.Outcome != "saved" || c.Space != mine {
				t.Fatalf("change = %+v", c)
			}
			w.fw.drop(w.conv, p.PrivateFolder+"/penguin.svg")
			w.svc.Finish(bg, w.turn())
		}
	})
	t.Run("not at all in a conversation someone else can read", func(t *testing.T) {
		w := newWorld(t, nil)
		w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, w.conv, w.bob, w.alice)
		if p := w.prepare(); p.Available || p.PrivateFolder != "" || p.Summary.Unavailable != clifiles.ReasonShared {
			t.Fatalf("prepared = %+v", p)
		}
	})
}

func TestCLIWorkingFolderKeepsWikiAssetsButExcludesPersonalFiles(t *testing.T) {
	w := newWorld(t, nil)
	mine := w.private(w.alice)
	for _, name := range []string{
		"attachments/.personal/data.txt",
		"attachments/2026-12-06/report.txt",
		"attachments/assets/logo.txt",
	} {
		w.put(w.alice, mine, name, "data")
		w.put(w.alice, w.team, name, "wiki asset")
	}
	p := w.prepare()
	want := []string{
		"My files/attachments/assets/logo.txt",
		"Team/attachments/.personal/data.txt",
		"Team/attachments/2026-12-06/report.txt",
		"Team/attachments/assets/logo.txt",
	}
	if got := w.fw.paths(w.conv); !p.Available || !slices.Equal(got, want) {
		t.Fatalf("prepared = %+v, paths = %v, want %v", p, got, want)
	}
	w.fw.edit(w.conv, "My files/attachments/.personal/data.txt", "changed without attachment")
	if c := changeOf(t, w.svc.Finish(bg, w.turn()), "attachments/.personal/data.txt"); c.Code != clifiles.CodePrivate {
		t.Fatalf("change = %+v", c)
	}
	if got, _ := w.content(w.alice, mine, "attachments/.personal/data.txt"); got != "data" {
		t.Fatalf("personal file changed to %q", got)
	}
}

func TestAPrivateFileIsNeverWrittenAndAMarkedFolderIsLeftOut(t *testing.T) {
	w := newWorld(t, nil)
	mine := w.private(w.alice)
	w.put(w.alice, mine, "open.md", "open")
	w.put(w.alice, mine, "secret.md", "secret")
	w.put(w.alice, w.team, "hr/salaries.md", "salaries")
	w.put(w.alice, w.team, "hr/offers.md", "offers")
	w.put(w.alice, w.team, "ok.md", "ok")
	w.mark(w.alice, mine, "secret.md")
	w.mark(w.alice, w.team, "hr")
	w.prepare()
	want := []string{"My files/open.md", "Team/ok.md"}
	if got := w.fw.paths(w.conv); !slices.Equal(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
}

func TestAFileMarkedPrivateAfterItWasSentIsRemovedAtTheNextTurn(t *testing.T) {
	w := newWorld(t, nil)
	mine := w.private(w.alice)
	w.put(w.alice, mine, "a.md", "a")
	w.put(w.alice, mine, "b.md", "b")
	w.prepare()
	w.mark(w.alice, mine, "b.md")
	w.prepare()
	if got := w.fw.paths(w.conv); !slices.Equal(got, []string{"My files/a.md"}) {
		t.Fatalf("paths = %v", got)
	}
}

func TestAfterACopyBesideTheNextSendBringsTheNewerFileAndTheCopy(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "report.md", "v1")
	w.prepare()
	w.put(w.bob, w.reports, "unrelated.md", "x")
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
	w.prepare()
	if body, _ := w.fw.read(w.conv, "Team/report.md"); body != "theirs" {
		t.Fatalf("the folder has %q", body)
	}
	if body, _ := w.fw.read(w.conv, "Team/report (2).md"); body != "agents" {
		t.Fatalf("the copy in the folder is %q", body)
	}
}

func TestASpaceTheOwnerOnlyReadsIsWrittenButNotSaved(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.bob, w.reports, "r.md", "report")
	w.prepare()
	if body, ok := w.fw.read(w.conv, "Reports/r.md"); !ok || body != "report" {
		t.Fatalf("the folder has %q", body)
	}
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

func TestAnotherPersonsConversationHasNoFolderForTheSpacesTheyDoNotRead(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "secret.md", "team only")
	w.put(w.alice, w.private(w.alice), "mine.md", "alice only")
	bobs := w.conversation(w.bob)
	w.svc.Prepare(bg, clifiles.Turn{Conversation: bobs, User: w.bob, Workspace: w.ws, Agent: "Codex"})
	for _, p := range w.fw.paths(bobs) {
		if strings.HasPrefix(p, "Team/") || strings.Contains(p, "mine.md") {
			t.Fatalf("bob's folder has %s", p)
		}
	}
	w.put(w.bob, w.reports, "r.md", "report")
	w.svc.Prepare(bg, clifiles.Turn{Conversation: bobs, User: w.bob, Workspace: w.ws, Agent: "Codex"})
	if got := w.fw.paths(bobs); !slices.Equal(got, []string{"Reports/r.md"}) {
		t.Fatalf("paths = %v", got)
	}
}

func TestASharedConversationHasNoFolderAndAnExistingOneIsSavedThenRemoved(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited before sharing")
	w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, w.conv, w.bob)
	p := w.prepare()
	if p.Available || p.Summary.Unavailable != clifiles.ReasonShared {
		t.Fatalf("prepared = %+v", p)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited before sharing" {
		t.Fatalf("a.md = %q", got)
	}
	if got := w.fw.paths(w.conv); len(got) != 0 || w.rowCount(w.conv) != 0 {
		t.Fatalf("the folder was kept: %v, %d rows", got, w.rowCount(w.conv))
	}
}

func TestADisabledAccountHasNoNewFilesAndItsFolderAndUnsavedWorkAreKept(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00Z' WHERE id = ?`, w.alice)
	p := w.prepare()
	if p.Available || p.Summary.Unavailable != clifiles.ReasonDisabled {
		t.Fatalf("prepared = %+v", p)
	}
	w.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, w.alice)
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "a" {
		t.Fatalf("a.md = %q", got)
	}
	if body, ok := w.fw.read(w.conv, "Team/a.md"); !ok || body != "edited" || w.rowCount(w.conv) != 3 {
		t.Fatalf("the folder was thrown away: %q %v rows %d", body, ok, w.rowCount(w.conv))
	}
	if p := w.prepare(); !p.Available {
		t.Fatalf("prepared again = %+v", p)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited" {
		t.Fatalf("the unsaved work was lost: %q", got)
	}
}

func TestReleaseOfADisabledAccountKeepsTheFolderRowsAndCleanup(t *testing.T) {
	w := newWorld(t, nil)
	w.scheduler()
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T00:00:00Z' WHERE id = ?`, w.alice)
	if err := w.svc.Release(bg, w.conv, true); err == nil {
		t.Fatal("a release of a disabled account's folder reported success")
	}
	if body, ok := w.fw.read(w.conv, "Team/a.md"); !ok || body != "edited" || w.rowCount(w.conv) != 3 || w.jobs() != 1 {
		t.Fatalf("kept nothing: %q %v rows %d jobs %d", body, ok, w.rowCount(w.conv), w.jobs())
	}
	w.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, w.alice)
	if err := w.svc.Release(bg, w.conv, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited" || w.rowCount(w.conv) != 0 || w.jobs() != 0 {
		t.Fatalf("a.md = %q rows %d jobs %d", got, w.rowCount(w.conv), w.jobs())
	}
}

func TestASpaceTheOwnerLeftIsRemovedWithoutSaving(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.put(w.alice, w.private(w.alice), "mine.md", "mine")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.team, w.alice)
	w.prepare()
	if got := w.fw.paths(w.conv); !slices.Equal(got, []string{"My files/mine.md"}) {
		t.Fatalf("paths = %v", got)
	}
	if got, _ := w.content(w.bob, w.reports, "a.md"); got != "" {
		t.Fatal("unexpected")
	}
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.team, w.alice)
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "a" {
		t.Fatalf("the edit of a space the owner had left was saved: %q", got)
	}
}

func TestASpaceOfAnotherGenerationIsRemovedWithoutSaving(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "old team")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.exec(`DELETE FROM spaces WHERE id = ?`, w.team)
	again := w.insert(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Team') RETURNING id`, w.team, w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, again, w.alice)
	sum := w.svc.Finish(bg, w.turn())
	if len(sum.Changes) != 0 {
		t.Fatalf("changes = %+v", sum.Changes)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "old team" {
		t.Fatalf("an edit of the old space was saved into the new one: %q", got)
	}
	w.prepare()
	if body, _ := w.fw.read(w.conv, "Team/a.md"); body != "old team" {
		t.Fatalf("the old space's folder was kept: %q", body)
	}
}

func TestACrashBetweenTheTurnAndItsSaveIsSavedAtTheNextTurnStart(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited by the agent")
	p := w.prepare()
	if !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if c := changeOf(t, p.Summary, "a.md"); c.Outcome != "saved" {
		t.Fatalf("change = %+v", c)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited by the agent" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestARowThatWasNeverReadyIsSentAgainAndNeverSaved(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.exec(`UPDATE cli_file_copies SET ready = 0`)
	w.exec(`DELETE FROM cli_file_manifest`)
	w.fw.edit(w.conv, "Team/stale.md", "left behind by a crashed send")
	if sum := w.svc.Finish(bg, w.turn()); len(sum.Changes) != 0 {
		t.Fatalf("changes = %+v", sum.Changes)
	}
	w.prepare()
	if _, ok := w.content(w.alice, w.team, "stale.md"); ok {
		t.Fatal("a file of a send that never finished was saved")
	}
	if got := w.fw.paths(w.conv); slices.Contains(got, "Team/stale.md") {
		t.Fatalf("paths = %v", got)
	}
}

func TestAMissingFolderIsSentAgainAndNothingIsDeleted(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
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
	w.prepare()
	if body, _ := w.fw.read(w.conv, "Team/a.md"); body != "a" {
		t.Fatalf("the folder has %q", body)
	}
}

func TestACollectThatFailsIsRetriedAndKeepsTheRows(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.fw.collectErr = errors.New("worker unreachable")
	if sum := w.svc.Finish(bg, w.turn()); sum.Unavailable != clifiles.ReasonCollect {
		t.Fatalf("summary = %+v", sum)
	}
	if p := w.prepare(); p.Available || p.Summary.Unavailable != clifiles.ReasonCollect {
		t.Fatalf("prepared = %+v", p)
	}
	if body, _ := w.fw.read(w.conv, "Team/a.md"); body != "edited" {
		t.Fatalf("the agent's edit was overwritten: %q", body)
	}
	w.fw.collectErr = nil
	if p := w.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestAFailedSendRemovesTheHalfWrittenFolder(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.fw.putErr = errors.New("worker unreachable")
	p := w.prepare()
	if p.Available || p.Summary.Unavailable != clifiles.ReasonFailed {
		t.Fatalf("prepared = %+v", p)
	}
	if w.rowCount(w.conv) != 0 || !slices.Contains(w.fw.removed, w.conv) {
		t.Fatal("a half-written folder was kept")
	}
}

func TestAFolderThatIsNotThisConversationsIsNeitherAdoptedNorRemoved(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	if p := w.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	w.put(w.alice, w.team, "b.md", "b")
	w.fw.putErr = fmt.Errorf("%w: elsewhere", cliworker.ErrFilesForeign)
	if p := w.prepare(); p.Available {
		t.Fatalf("prepared over a foreign folder: %+v", p)
	}
	if slices.Contains(w.fw.removed, w.conv) {
		t.Fatal("a folder that was not provably this conversation's was removed")
	}
	if got := w.fw.adopts; len(got) != 2 || got[0] || !got[1] {
		t.Fatalf("adopt flags = %v, want first send fresh and the one with rows adopting", got)
	}
}

func TestLimitsLeaveFilesOutAndNameThem(t *testing.T) {
	w := newWorld(t, func(o *clifiles.Options) {
		o.Limits = cliworker.FileLimits{Files: 2, Bytes: 100, File: 20, Seconds: 60}
	})
	mine := w.private(w.alice)
	w.put(w.alice, mine, "a.md", "aaaa")
	w.put(w.alice, mine, "b.md", "bbbb")
	w.put(w.alice, mine, "c.md", "cccc")
	w.put(w.alice, mine, "huge.md", strings.Repeat("x", 40))
	p := w.prepare()
	if got := w.fw.paths(w.conv); !slices.Equal(got, []string{"My files/a.md", "My files/b.md"}) {
		t.Fatalf("paths = %v", got)
	}
	want := []cliworker.FilesSkip{{Space: mine, Path: "c.md", Reason: "over_count"}, {Space: mine, Path: "huge.md", Reason: "too_large"}}
	if !slices.Equal(p.Summary.LeftOut, want) {
		t.Fatalf("left out = %+v", p.Summary.LeftOut)
	}
}

func TestTheByteLimitLeavesTheRestOut(t *testing.T) {
	w := newWorld(t, func(o *clifiles.Options) {
		o.Limits = cliworker.FileLimits{Files: 10, Bytes: 10, File: 8, Seconds: 60}
	})
	mine := w.private(w.alice)
	w.put(w.alice, mine, "a.md", "aaaaaa")
	w.put(w.alice, mine, "b.md", "bbbbbb")
	p := w.prepare()
	if len(p.Summary.LeftOut) != 1 || p.Summary.LeftOut[0].Reason != "over_total" || p.Summary.LeftOut[0].Path != "b.md" {
		t.Fatalf("left out = %+v", p.Summary.LeftOut)
	}
}

func TestOnlyThreeFoldersPerPersonTheOldestIsSavedAndRemoved(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	convs := []int64{w.conv}
	for range 3 {
		convs = append(convs, w.conversation(w.alice))
	}
	for i, c := range convs {
		w.now = w.now.Add(10 * time.Minute)
		w.svc.Prepare(bg, clifiles.Turn{Conversation: c, User: w.alice, Workspace: w.ws, Agent: "Claude Code"})
		if i == 0 {
			w.fw.edit(c, "Team/a.md", "edited in the oldest")
		}
	}
	if len(w.fw.paths(convs[0])) != 0 || w.rowCount(convs[0]) != 0 {
		t.Fatal("the oldest folder was kept")
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited in the oldest" {
		t.Fatalf("the oldest folder was not saved first: %q", got)
	}
	for _, c := range convs[1:] {
		if w.rowCount(c) == 0 {
			t.Fatalf("conversation %d lost its folder", c)
		}
	}
}

func TestReleaseSavesThenRemovesAndAConversationWithNoFolderIsLeftAlone(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	if err := w.svc.Release(bg, w.conv, true); err != nil {
		t.Fatal(err)
	}
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited")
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

func TestFolderNamesAreNumberedWhenTakenOrNotAllowed(t *testing.T) {
	w := newWorld(t, nil)
	a := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'My files') RETURNING id`, w.ws)
	b := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'a/b') RETURNING id`, w.ws)
	c := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, w.ws)
	for _, id := range []int64{a, b, c} {
		w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, id, w.alice)
		w.put(w.alice, id, "f.md", "x")
	}
	w.put(w.alice, w.private(w.alice), "f.md", "x")
	w.put(w.alice, w.team, "f.md", "x")
	w.prepare()
	got := w.fw.paths(w.conv)
	for _, want := range []string{"My files/f.md", "My files (2)/f.md", "Space/f.md", "Team/f.md", "Team (2)/f.md"} {
		if !slices.Contains(got, want) {
			t.Fatalf("paths = %v, missing %s", got, want)
		}
	}
}

func TestADeepFileThatTheFolderPrefixWouldMakeTooDeepIsLeftOut(t *testing.T) {
	w := newWorld(t, nil)
	deep := strings.Repeat("d/", knowledge.MaxDepth-1) + "f.md"
	w.put(w.alice, w.team, deep, "deep")
	w.put(w.alice, w.team, "ok.md", "ok")
	p := w.prepare()
	if len(p.Summary.LeftOut) != 1 || p.Summary.LeftOut[0].Reason != "bad_name" {
		t.Fatalf("left out = %+v", p.Summary.LeftOut)
	}
	if got := w.fw.paths(w.conv); !slices.Equal(got, []string{"Team/ok.md"}) {
		t.Fatalf("paths = %v", got)
	}
}

func TestAnUnchangedTurnSendsNothingNew(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "a")
	w.fw.mu.Lock()
	w.fw.clock = 5_000_000
	w.fw.mu.Unlock()
	w.prepare()
	if body, _ := w.fw.read(w.conv, "Team/a.md"); body != "a" {
		t.Fatalf("body = %q", body)
	}
	w.put(w.alice, w.team, "a.md", "a2")
	w.prepare()
	if body, _ := w.fw.read(w.conv, "Team/a.md"); body != "a2" {
		t.Fatalf("a changed file was not sent: %q", body)
	}
}

func TestANewFolderStartsEmptyEvenWhenSomethingWasLeftAtItsName(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.fw.edit(w.conv, "Team/left-behind.md", "from a send that never finished")
	w.prepare()
	if got := w.fw.paths(w.conv); !slices.Equal(got, []string{"Team/a.md"}) {
		t.Fatalf("paths = %v", got)
	}
}

func TestAManifestThatCannotBeStoredRemovesTheFolderSoItIsNeverSavedAgainstAStaleOne(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.exec(`CREATE TRIGGER no_ready BEFORE UPDATE ON cli_file_copies BEGIN SELECT RAISE(ABORT, 'no'); END`)
	p := w.prepare()
	if p.Available || p.Summary.Unavailable != clifiles.ReasonFailed {
		t.Fatalf("prepared = %+v", p)
	}
	if w.rowCount(w.conv) != 0 || !slices.Contains(w.fw.removed, w.conv) || len(w.fw.paths(w.conv)) != 0 {
		t.Fatal("a folder whose manifest was not stored was kept")
	}
	w.exec(`DROP TRIGGER no_ready`)
	if p := w.prepare(); !p.Available {
		t.Fatalf("prepared again = %+v", p)
	}
}

func TestManyRemovalsBecomeOneFolderRemovalAndTheSpaceIsSentInFull(t *testing.T) {
	w := newWorld(t, func(o *clifiles.Options) { o.RemovalBudget = 20 })
	for _, name := range []string{"a.md", "b.md", "c.md", "keep.md"} {
		w.put(w.alice, w.team, name, name)
	}
	w.prepare()
	sp := w.space(w.alice, w.team)
	sp.Access = access.Write
	for _, name := range []string{"a.md", "b.md", "c.md"} {
		doc, err := w.kb.Read(bg, sp, name, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.kb.Delete(bg, sp, name, doc.Version, editor, ""); err != nil {
			t.Fatal(err)
		}
	}
	w.put(w.alice, w.team, "keep.md", "keep changed")
	before := w.fw.clock
	if p := w.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if last := w.fw.putRemoves[len(w.fw.putRemoves)-1]; !slices.Equal(last, []string{"Team"}) {
		t.Fatalf("removals = %v", last)
	}
	if got := w.fw.paths(w.conv); !slices.Equal(got, []string{"Team/keep.md"}) {
		t.Fatalf("paths = %v", got)
	}
	var rows int
	if err := w.db.QueryRow(`SELECT count(*) FROM cli_file_manifest`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("manifest rows = %d (%v)", rows, err)
	}
	w.prepare()
	if w.fw.clock != before+1 {
		t.Fatalf("the next turn wrote files again: %d, %d", before, w.fw.clock)
	}
}

func TestFewRemovalsStayPerFile(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.put(w.alice, w.team, "b.md", "b")
	w.prepare()
	sp := w.space(w.alice, w.team)
	sp.Access = access.Write
	doc, err := w.kb.Read(bg, sp, "a.md", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.kb.Delete(bg, sp, "a.md", doc.Version, editor, ""); err != nil {
		t.Fatal(err)
	}
	w.prepare()
	if last := w.fw.putRemoves[len(w.fw.putRemoves)-1]; !slices.Equal(last, []string{"Team/a.md"}) {
		t.Fatalf("removals = %v", last)
	}
}

func (w *world) privateReads() int {
	w.t.Helper()
	var got int
	w.scan(&got, `SELECT private_reads FROM conversations WHERE id = ?`, w.conv)
	return got
}

func TestAFolderWithPrivateFilesIsRecordedBeforeItIsSent(t *testing.T) {
	w := newWorld(t, nil)
	w.exec(`UPDATE conversations SET private_reads = 0`)
	w.put(w.alice, w.team, "plan.md", "team")
	if p := w.prepare(); !p.Available || w.privateReads() != 0 {
		t.Fatalf("with an empty private space: %+v, private_reads = %d", p, w.privateReads())
	}
	w.put(w.alice, w.private(w.alice), "diary.md", "mine")
	w.exec(`CREATE TRIGGER no_mark BEFORE UPDATE OF private_reads ON conversations BEGIN SELECT RAISE(ABORT, 'no'); END`)
	p := w.prepare()
	for _, path := range w.fw.paths(w.conv) {
		if strings.HasSuffix(path, "diary.md") {
			t.Fatalf("a private file was sent with no record of it: %+v", p)
		}
	}
	if p.Available {
		t.Fatal("the folder was offered though it could not be recorded")
	}
	w.exec(`DROP TRIGGER no_mark`)
	if p := w.prepare(); !p.Available || w.privateReads() != 1 {
		t.Fatalf("with a private file: %+v, private_reads = %d", p, w.privateReads())
	}
}
