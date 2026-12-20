package clifiles_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliworker"
)

type denyEverySpace struct{}

func (denyEverySpace) Admit(_ context.Context, req agentpolicy.Request) (agentpolicy.Decision, error) {
	if req.Kind == agentpolicy.KindSpaceAccess {
		return agentpolicy.Decision{Reason: agentpolicy.ReasonSpace}, nil
	}
	return agentpolicy.Decision{Allowed: true}, nil
}

func TestADeniedSpaceIsNotInTheWorkingFolderAndItsFilesAreNotNamedOrCounted(t *testing.T) {
	w := newWorld(t, func(o *clifiles.Options) {
		o.Limits = cliworker.FileLimits{Files: 2, Bytes: 1000, File: 100, Seconds: 60}
	})
	mine := w.private(w.alice)
	w.put(w.alice, mine, "notes.md", "my notes")
	w.put(w.alice, w.team, "a.md", "a")
	w.put(w.alice, w.team, "b.md", "b")
	w.put(w.alice, w.reports, "secret.md", "denied")
	w.put(w.alice, w.reports, "more.md", "denied")
	w.deny(w.reports)
	p := w.prepare()
	if !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got, want := w.fw.paths(w.conv), []string{"My files/notes.md", "Team/a.md"}; !slices.Equal(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	for _, left := range p.Summary.LeftOut {
		if left.Space == w.reports {
			t.Fatalf("the summary names the denied space: %+v", p.Summary.LeftOut)
		}
	}
	if len(p.Summary.LeftOut) != 1 || p.Summary.LeftOut[0].Space != w.team || p.Summary.LeftOut[0].Path != "b.md" {
		t.Fatalf("left out = %+v, want only the allowed space's b.md", p.Summary.LeftOut)
	}
	if n := w.rowCount(w.conv); n != 2 {
		t.Fatalf("rows = %d, want 2", n)
	}
	var folders int
	w.scan(&folders, `SELECT count(*) FROM cli_file_copies WHERE conversation_id = ? AND space_id = ?`, w.conv, w.reports)
	if folders != 0 {
		t.Fatalf("the denied space has %d rows", folders)
	}
}

func TestASpaceDeniedAfterItWasCopiedIsRemovedAtTheNextTurnWithoutSavingAndComesBackWhenAllowed(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.reports, "r.md", "report")
	w.put(w.alice, w.team, "a.md", "team")
	w.put(w.alice, w.team, "attachments/img.md", "asset")
	w.prepare()
	if got := w.fw.paths(w.conv); len(got) != 3 {
		t.Fatalf("paths = %v", got)
	}
	w.fw.edit(w.conv, "Team/a.md", "edited by the agent")
	w.deny(w.team)
	p := w.prepare()
	if !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got := w.fw.paths(w.conv); !slices.Equal(got, []string{"Reports/r.md"}) {
		t.Fatalf("paths = %v, want only the allowed space", got)
	}
	if n := w.rowCount(w.conv); n != 2 {
		t.Fatalf("rows = %d, want 2", n)
	}
	var manifest int
	w.scan(&manifest, `SELECT count(*) FROM cli_file_manifest m JOIN cli_file_copies c ON c.id = m.copy_id WHERE c.conversation_id = ? AND c.space_id = ?`, w.conv, w.team)
	if manifest != 0 {
		t.Fatalf("%d manifest rows of the denied space are left", manifest)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "team" {
		t.Fatalf("the edit of a denied space was saved: %q", got)
	}
	w.deny()
	w.prepare()
	if got, want := w.fw.paths(w.conv), []string{"Reports/r.md", "Team/a.md", "Team/attachments/img.md"}; !slices.Equal(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	if body, _ := w.fw.read(w.conv, "Team/a.md"); body != "team" {
		t.Fatalf("the copy came back as %q", body)
	}
}

func TestAChangeInASpaceDeniedDuringATurnIsNotSavedByFinish(t *testing.T) {
	w := newWorld(t, nil)
	mine := w.private(w.alice)
	w.put(w.alice, mine, "notes.md", "notes")
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "My files/notes.md", "private edit")
	w.fw.edit(w.conv, "Team/a.md", "team edit")
	w.deny(w.team)
	sum := w.svc.Finish(bg, w.turn())
	if sum.Unavailable != "" {
		t.Fatalf("summary = %+v", sum)
	}
	if got, _ := w.content(w.alice, mine, "notes.md"); got != "private edit" {
		t.Fatalf("the allowed space's edit = %q", got)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "a" {
		t.Fatalf("the denied space's edit was saved: %q", got)
	}
}

func TestADeniedSpaceIsRemovedFromAComputersFolderToo(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.reports, "r.md", "report")
	w.put(w.world.alice, w.team, "a.md", "a")
	w.deny(w.team)
	p := w.svc.Prepare(bg, w.onNode())
	if !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got := w.alice.paths(w.conv); !slices.Equal(got, []string{"Reports/r.md"}) {
		t.Fatalf("the node's folder = %v", got)
	}
	w.deny()
	w.svc.Prepare(bg, w.onNode())
	if got := w.alice.paths(w.conv); !slices.Equal(got, []string{"Reports/r.md", "Team/a.md"}) {
		t.Fatalf("the node's folder after allowing = %v", got)
	}
	w.alice.edit(w.conv, "Team/a.md", "edited on the node")
	w.deny(w.team)
	w.svc.Prepare(bg, w.onNode())
	if got := w.alice.paths(w.conv); !slices.Equal(got, []string{"Reports/r.md"}) {
		t.Fatalf("the node's folder after denying = %v", got)
	}
	if got, _ := w.content(w.world.alice, w.team, "a.md"); got != "a" {
		t.Fatalf("the edit of a denied space was saved: %q", got)
	}
	if len(w.fw.paths(w.conv)) != 0 {
		t.Fatalf("the server's worker has %v", w.fw.paths(w.conv))
	}
}

func TestADenialTouchesNeitherAnotherPersonsFolderNorAMemberlessSpace(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "t.md", "team")
	w.put(w.alice, w.reports, "r.md", "report")
	bobs := w.conversation(w.bob)
	bobTurn := clifiles.Turn{Conversation: bobs, User: w.bob, Workspace: w.ws, Agent: "Codex"}
	w.svc.Prepare(bg, bobTurn)
	w.prepare()
	w.deny(w.team)
	w.svc.Prepare(bg, bobTurn)
	if got := w.fw.paths(bobs); !slices.Equal(got, []string{"Reports/r.md"}) {
		t.Fatalf("bob's folder = %v", got)
	}
	w.prepare()
	if got := w.fw.paths(w.conv); !slices.Equal(got, []string{"Reports/r.md"}) {
		t.Fatalf("alice's folder = %v", got)
	}
	w.deny(w.reports)
	w.svc.Prepare(bg, bobTurn)
	if got := w.fw.paths(bobs); len(got) != 0 {
		t.Fatalf("bob's folder keeps a denied space: %v", got)
	}
	w.deny()
	w.svc.Prepare(bg, bobTurn)
	if got := w.fw.paths(bobs); !slices.Equal(got, []string{"Reports/r.md"}) {
		t.Fatalf("bob's folder = %v", got)
	}
}

func TestAnotherWorkspacesPolicyChangesNothing(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "t.md", "team")
	other := w.insert(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, other, w.alice)
	otherSpace := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Elsewhere') RETURNING id`, other)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, otherSpace, w.alice)
	policytest.PutDeniedSpaces(t, w.db, w.policy, other, w.alice, otherSpace)
	w.prepare()
	if got := w.fw.paths(w.conv); !slices.Equal(got, []string{"Team/t.md"}) {
		t.Fatalf("paths = %v", got)
	}
	policytest.PutDeniedSpaces(t, w.db, w.policy, other, w.alice)
	w.deny(w.reports)
	w.prepare()
	if got := w.fw.paths(w.conv); !slices.Equal(got, []string{"Team/t.md"}) {
		t.Fatalf("paths = %v", got)
	}
}

func TestAPrivateSpaceIsNeverAskedOfThePolicy(t *testing.T) {
	w := newWorld(t, func(o *clifiles.Options) { o.Policy = denyEverySpace{} })
	mine := w.private(w.alice)
	w.put(w.alice, mine, "notes.md", "my notes")
	w.put(w.alice, mine, "attachments/pic.md", "attached")
	w.put(w.alice, w.team, "a.md", "a")
	p := w.prepare()
	if !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got, want := w.fw.paths(w.conv), []string{"My files/attachments/pic.md", "My files/notes.md"}; !slices.Equal(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
}

func TestAPolicyThatCannotBeReadPreparesNoSpaceFilesAndRemovesWhatWasThere(t *testing.T) {
	for name, tweak := range map[string]func(*clifiles.Options){
		"unreadable": func(o *clifiles.Options) { o.Policy = policytest.Failing{} },
		"missing":    func(o *clifiles.Options) { o.Policy = nil },
	} {
		t.Run(name, func(t *testing.T) {
			fresh := newWorld(t, tweak)
			fresh.put(fresh.alice, fresh.private(fresh.alice), "mine.md", "mine")
			fresh.put(fresh.alice, fresh.team, "a.md", "a")
			p := fresh.prepare()
			if p.Available || p.Summary.Unavailable != clifiles.ReasonFailed {
				t.Fatalf("prepared = %+v", p)
			}
			if got := fresh.fw.paths(fresh.conv); len(got) != 0 {
				t.Fatalf("files were written: %v", got)
			}
			if n := fresh.rowCount(fresh.conv); n != 0 {
				t.Fatalf("rows = %d", n)
			}

			held := newWorld(t, nil)
			held.put(held.alice, held.team, "a.md", "a")
			held.prepare()
			if got := held.fw.paths(held.conv); len(got) != 1 {
				t.Fatalf("paths = %v", got)
			}
			opts := clifiles.Options{}
			tweak(&opts)
			broken := held.rebuild(opts.Policy)
			p = broken.Prepare(bg, held.turn())
			if p.Available || p.Summary.Unavailable != clifiles.ReasonFailed {
				t.Fatalf("prepared = %+v", p)
			}
			if got := held.fw.paths(held.conv); len(got) != 0 {
				t.Fatalf("the folder kept %v while the policy was unreadable", got)
			}
			if n := held.rowCount(held.conv); n != 0 {
				t.Fatalf("rows = %d", n)
			}
		})
	}
}

func TestAPolicyThatCannotBeReadSavesNothingAtFinish(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited")
	broken := w.rebuild(policytest.Failing{})
	sum := broken.Finish(bg, w.turn())
	if sum.Unavailable != clifiles.ReasonFailed {
		t.Fatalf("summary = %+v", sum)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "a" {
		t.Fatalf("a.md = %q", got)
	}
	if !strings.Contains(strings.Join(w.fw.paths(w.conv), ","), "Team/a.md") {
		t.Fatal("the folder was removed by a failed finish")
	}
}
