package clifiles_test

import (
	"fmt"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliworker"
)

func refusedOutside(t *testing.T, sum cliworker.FilesSummary, path string) {
	t.Helper()
	if c := changeOf(t, sum, path); c.Outcome != "refused" || c.Code != clifiles.CodeOutside || c.Space != 0 {
		t.Fatalf("change = %+v", c)
	}
}

func TestAFileInNoSpaceIsReportedByEveryTurnThatEndsWithIt(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "penguin.svg", "drawn")
	for range 3 {
		refusedOutside(t, w.svc.Finish(bg, w.turn()), "penguin.svg")
		p := w.prepare()
		if !p.Available || len(p.Summary.Changes) != 0 || !slices.Equal(p.Undelivered, []string{"penguin.svg"}) {
			t.Fatalf("prepared = %+v", p)
		}
	}
	p := w.prepare()
	if !slices.Equal(p.Undelivered, []string{"penguin.svg"}) {
		t.Fatalf("a start that failed lost the file: %+v", p)
	}
	w.fw.drop(w.conv, "penguin.svg")
	w.fw.edit(w.conv, p.PrivateFolder+"/penguin.svg", "drawn")
	sum := w.svc.Finish(bg, w.turn())
	if c := changeOf(t, sum, "penguin.svg"); len(sum.Changes) != 1 || c.Outcome != "saved" || c.Space != w.private(w.alice) {
		t.Fatalf("a moved file = %+v", sum)
	}
	if p := w.prepare(); len(p.Undelivered) != 0 || len(p.Summary.Changes) != 0 {
		t.Fatalf("after the move = %+v", p)
	}
}

func TestMoreFilesThanASummaryHoldsAreReportedAgain(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	for i := range 230 {
		w.fw.edit(w.conv, fmt.Sprintf("loose-%03d.svg", i), "x")
	}
	for range 2 {
		if sum := w.svc.Finish(bg, w.turn()); len(sum.Changes) != 200 || sum.More != 30 {
			t.Fatalf("%d changes and %d more", len(sum.Changes), sum.More)
		}
		if p := w.prepare(); len(p.Undelivered) != 230 || len(p.Summary.Changes) != 0 || p.Summary.More != 0 {
			t.Fatalf("%d undelivered, %+v", len(p.Undelivered), p.Summary)
		}
	}
}

func TestAFileInNoSpaceOnAnOfflineComputerIsReportedWhenItIsBack(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "a")
	w.svc.Prepare(bg, w.onNode())
	w.alice.edit(w.conv, "penguin.svg", "drawn")
	refusedOutside(t, w.svc.Finish(bg, w.onNode()), "penguin.svg")
	w.nodes.set(aliceNode, clifiles.ErrNodeOffline)
	if sum := w.svc.Finish(bg, w.onNode()); sum.Unavailable != clifiles.ReasonCollect {
		t.Fatalf("offline = %+v", sum)
	}
	if p := w.svc.Prepare(bg, w.onNode()); p.Available || len(p.Undelivered) != 0 {
		t.Fatalf("offline = %+v", p)
	}
	w.nodes.set(aliceNode, nil)
	if p := w.svc.Prepare(bg, w.onNode()); !slices.Equal(p.Undelivered, []string{"penguin.svg"}) {
		t.Fatalf("back = %+v", p)
	}
	refusedOutside(t, w.svc.Finish(bg, w.onNode()), "penguin.svg")
}

func TestAFolderMadeAgainReportsWhatWasLostWithTheOldOneAndNamesNothing(t *testing.T) {
	for name, remake := range map[string]func(w *nodeWorld) clifiles.Prepared{
		"released": func(w *nodeWorld) clifiles.Prepared {
			if err := w.svc.Release(bg, w.conv, true); err != nil {
				w.t.Fatal(err)
			}
			return w.svc.Prepare(bg, w.onNode())
		},
		"moved to the server": func(w *nodeWorld) clifiles.Prepared { return w.svc.Prepare(bg, w.turn()) },
		"lost with a send that broke off": func(w *nodeWorld) clifiles.Prepared {
			w.alice.putErr = errBroken
			p := w.svc.Prepare(bg, w.onNode())
			w.alice.putErr = nil
			if p.Available {
				w.t.Fatal("the send did not break off")
			}
			return p
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newNodeWorld(t)
			w.put(w.world.alice, w.team, "a.md", "a")
			w.svc.Prepare(bg, w.onNode())
			w.alice.edit(w.conv, "penguin.svg", "drawn")
			p := remake(w)
			refusedOutside(t, p.Summary, "penguin.svg")
			if len(p.Undelivered) != 0 {
				t.Fatalf("the note names a file that is gone: %+v", p)
			}
			if p := w.svc.Prepare(bg, w.onNode()); !p.Available || len(p.Undelivered) != 0 || len(p.Summary.Changes) != 0 {
				t.Fatalf("the turn after = %+v", p)
			}
		})
	}
}

func TestPrepareNamesTheFoldersThePersonCanOnlyRead(t *testing.T) {
	w := newWorld(t, nil)
	if p := w.prepare(); !slices.Equal(p.ReadOnly, []string{"Reports"}) {
		t.Fatalf("prepared = %+v", p)
	}
}

func TestAFolderForANewSpaceNeverTakesTheNameOfWhatIsInNoSpace(t *testing.T) {
	for _, loose := range []string{"Design/draft.svg", "design/draft.svg", "Design"} {
		t.Run(loose, func(t *testing.T) {
			w := newWorld(t, nil)
			w.put(w.alice, w.team, "a.md", "a")
			w.prepare()
			w.fw.edit(w.conv, loose, "drawn")
			w.svc.Finish(bg, w.turn())
			design := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Design') RETURNING id`, w.ws)
			w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, design, w.alice)
			w.put(w.alice, design, "guide.md", "guide")
			for range 2 {
				p := w.prepare()
				if body, ok := w.fw.read(w.conv, loose); !p.Available || !ok || body != "drawn" {
					t.Fatalf("the file is gone: %+v, %v", p, w.fw.paths(w.conv))
				}
				if _, ok := w.fw.read(w.conv, "Design (2)/guide.md"); !ok || !slices.Equal(p.Undelivered, []string{loose}) {
					t.Fatalf("prepared = %+v, %v", p, w.fw.paths(w.conv))
				}
				refusedOutside(t, w.svc.Finish(bg, w.turn()), loose)
			}
		})
	}
}

func TestAFolderForANewSpaceNeverTakesTheNameOfASkippedFile(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "Reports (old)/film.mov", "frames")
	w.fw.skipped = []cliworker.Skipped{{Path: "Reports (old)/film.mov", Reason: cliworker.SkipTooLarge}}
	w.exec(`UPDATE spaces SET name = 'Reports (old)' WHERE id = ?`, w.reports)
	w.exec(`DELETE FROM cli_file_copies WHERE space_id = ?`, w.reports)
	w.prepare()
	if _, ok := w.fw.read(w.conv, "Reports (old)/film.mov"); !ok {
		t.Fatalf("the skipped file is gone: %v", w.fw.paths(w.conv))
	}
}

func TestARefusalGivenBackIsSaidByTheNextTurnOnce(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "penguin.svg", "drawn")
	if err := w.svc.Release(bg, w.conv, true); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		p := w.prepare()
		refusedOutside(t, p.Summary, "penguin.svg")
		given := p.Summary
		given.Unavailable = clifiles.ReasonShared
		given.LeftOut = []cliworker.FilesSkip{{Space: w.team, Path: "big.bin", Reason: "too_large"}}
		given.Changes = append(slices.Clone(given.Changes), cliworker.FilesChange{Space: w.team, Path: "a.md", Outcome: "saved"})
		w.svc.GiveBack(w.conv, given)
	}
	w.svc.GiveBack(w.conv, cliworker.FilesSummary{Changes: []cliworker.FilesChange{
		{Path: "cat.svg", Outcome: "refused", Code: clifiles.CodeOutside},
	}})
	p := w.prepare()
	refusedOutside(t, p.Summary, "penguin.svg")
	refusedOutside(t, p.Summary, "cat.svg")
	if len(p.Summary.Changes) != 2 || p.Summary.Unavailable != "" || len(p.Summary.LeftOut) != 0 {
		t.Fatalf("summary = %+v", p.Summary)
	}
	if p := w.prepare(); !p.Summary.Empty() {
		t.Fatalf("said again: %+v", p.Summary)
	}
}
