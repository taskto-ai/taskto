package clifiles_test

import (
	"context"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/secretscan"
)

type renames struct {
	*world
	room int64
}

func newRenames(t *testing.T) *renames {
	t.Helper()
	r := &renames{world: newWorld(t, nil), room: 1 << 40}
	r.kb.SetQuota(func(_ access.Space, adding int64) (func(), error) {
		if adding > r.room {
			return nil, &quota.Error{Scope: quota.ScopeWorkspace, Limit: 1, Used: 1}
		}
		return nil, nil
	})
	return r
}

func (r *renames) upload(space int64, name, body string) {
	r.t.Helper()
	sp := r.space(r.alice, space)
	sp.Access = access.Write
	if _, err := r.kb.PutFile(bg, sp, name, strings.NewReader(body), r.versions(space)[name], editor, ""); err != nil {
		r.t.Fatal(err)
	}
}

func (r *renames) versions(space int64) map[string]string {
	r.t.Helper()
	page, err := r.kb.List(bg, r.space(r.alice, space), "", "", 1000)
	if err != nil {
		r.t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range page.Docs {
		out[e.Path] = e.Version
	}
	return out
}

func (r *renames) files(space int64) map[string]string {
	r.t.Helper()
	out := map[string]string{}
	for name := range r.versions(space) {
		_, body, err := r.kb.Stream(bg, r.space(r.alice, space), name, "")
		if err != nil {
			r.t.Fatalf("%s can't be read: %v", name, err)
		}
		content, err := io.ReadAll(body)
		_ = body.Close()
		if err != nil {
			r.t.Fatal(err)
		}
		out[name] = string(content)
	}
	return out
}

func (r *renames) folder() map[string]string {
	out := map[string]string{}
	for _, name := range r.fw.paths(r.conv) {
		if rel, ok := strings.CutPrefix(name, "Team/"); ok {
			out[rel], _ = r.fw.read(r.conv, name)
		}
	}
	return out
}

func (r *renames) rename(from, to string) {
	r.t.Helper()
	body, ok := r.fw.read(r.conv, from)
	if !ok {
		r.t.Fatalf("%s isn't in the folder", from)
	}
	r.fw.drop(r.conv, from)
	r.fw.edit(r.conv, to, body)
}

func (r *renames) scan(mode secretscan.Mode) {
	r.kb.SetUploadScan(func(context.Context, access.Space) (secretscan.Mode, error) { return mode, nil })
}

func (r *renames) finish() []string {
	r.t.Helper()
	got := r.svc.Finish(bg, r.turn())
	if got.Unavailable != "" {
		r.t.Fatalf("unavailable = %q", got.Unavailable)
	}
	told := []string{}
	for _, c := range got.Changes {
		said := c.Path + " " + c.Outcome
		if c.To != "" {
			said += " " + c.To
		}
		if c.Code != "" {
			said += " " + c.Code
		}
		told = append(told, said)
	}
	slices.Sort(told)
	return told
}

type seen struct {
	told   []string
	space  map[string]string
	folder map[string]string
}

func (r *renames) want(when string, told []string, want seen) {
	r.t.Helper()
	if !slices.Equal(told, want.told) {
		r.t.Errorf("%s: told %q, want %q", when, told, want.told)
	}
	if got := r.files(r.team); !maps.Equal(got, want.space) {
		r.t.Errorf("%s: the space has %q, want %q", when, got, want.space)
	}
	if got := r.folder(); !maps.Equal(got, want.folder) {
		r.t.Errorf("%s: the folder has %q, want %q", when, got, want.folder)
	}
}

func TestARefusedRenameNeverCostsAFile(t *testing.T) {
	t.Parallel()
	type files = map[string]string
	const small = 100
	secret := "S AK" + "IA" + strings.Repeat("Q7", 8)
	bigA, bigB := strings.Repeat("A", 9000), strings.Repeat("B", 9000)
	for _, c := range []struct {
		name          string
		start         files
		agent         func(r *renames)
		between       func(r *renames)
		first, second seen
	}{
		{
			name:  "a full quota, over another file",
			start: files{"a.zip": bigA, "b.zip": "b"},
			agent: func(r *renames) {
				r.room = small
				r.rename("Team/a.zip", "Team/b.zip")
			},
			first: seen{
				told:   []string{"a.zip refused doc_kept", "b.zip refused quota_workspace"},
				space:  files{"a.zip": bigA, "b.zip": "b"},
				folder: files{"b.zip": bigA},
			},
			between: func(r *renames) { r.room = 1 << 40 },
			second: seen{
				told:   []string{},
				space:  files{"a.zip": bigA, "b.zip": bigA},
				folder: files{"a.zip": bigA, "b.zip": bigA},
			},
		},
		{
			name:  "the scan refuses the new name",
			start: files{"old.zip": secret},
			agent: func(r *renames) {
				r.scan(secretscan.Block)
				r.rename("Team/old.zip", "Team/new.py")
			},
			first: seen{
				told:   []string{"new.py refused upload_secret_found", "old.zip refused doc_kept"},
				space:  files{"old.zip": secret},
				folder: files{"new.py": secret},
			},
			second: seen{
				told:   []string{"new.py refused upload_secret_found"},
				space:  files{"old.zip": secret},
				folder: files{"old.zip": secret, "new.py": secret},
			},
		},
		{
			name:  "renamed and edited, then refused",
			start: files{"old.zip": "plain"},
			agent: func(r *renames) {
				r.scan(secretscan.Block)
				r.fw.drop(r.conv, "Team/old.zip")
				r.fw.edit(r.conv, "Team/new.py", secret)
			},
			first: seen{
				told:   []string{"new.py refused upload_secret_found", "old.zip refused doc_kept"},
				space:  files{"old.zip": "plain"},
				folder: files{"new.py": secret},
			},
			second: seen{
				told:   []string{"new.py refused upload_secret_found"},
				space:  files{"old.zip": "plain"},
				folder: files{"old.zip": "plain", "new.py": secret},
			},
		},
		{
			name:  "a file kept in git stays deleted, and can be restored",
			start: files{"old.md": secret},
			agent: func(r *renames) {
				r.scan(secretscan.Block)
				r.rename("Team/old.md", "Team/new.md")
			},
			first: seen{
				told:   []string{"new.md refused upload_secret_found", "old.md deleted"},
				space:  files{},
				folder: files{"new.md": secret},
			},
			second: seen{
				told:   []string{"new.md refused upload_secret_found"},
				space:  files{},
				folder: files{"new.md": secret},
			},
		},
		{
			name:  "someone makes the refused name a folder",
			start: files{"old.zip": secret},
			agent: func(r *renames) {
				r.scan(secretscan.Block)
				r.rename("Team/old.zip", "Team/a")
			},
			first: seen{
				told:   []string{"a refused upload_secret_found", "old.zip refused doc_kept"},
				space:  files{"old.zip": secret},
				folder: files{"a": secret},
			},
			between: func(r *renames) { r.put(r.alice, r.team, "a/c.md", "theirs") },
			second: seen{
				told:   []string{"a refused upload_secret_found"},
				space:  files{"old.zip": secret, "a/c.md": "theirs"},
				folder: files{"old.zip": secret, "a": secret, "a/c.md": "theirs"},
			},
		},
		{
			name:  "the refused file's folder is made private later",
			start: files{"old.zip": secret, "hr/x.md": "x"},
			agent: func(r *renames) {
				r.scan(secretscan.Block)
				r.rename("Team/old.zip", "Team/hr/new.py")
			},
			first: seen{
				told:   []string{"hr/new.py refused upload_secret_found", "old.zip refused doc_kept"},
				space:  files{"old.zip": secret, "hr/x.md": "x"},
				folder: files{"hr/new.py": secret, "hr/x.md": "x"},
			},
			between: func(r *renames) { r.markFolder("hr") },
			second: seen{
				told:   []string{"hr/new.py refused agent_private"},
				space:  files{"old.zip": secret, "hr/x.md": "x"},
				folder: files{"old.zip": secret, "hr/new.py": secret},
			},
		},
		{
			name:  "a chain whose last name is refused",
			start: files{"a.zip": "a", "b.zip": bigB},
			agent: func(r *renames) {
				r.room = 1000
				r.rename("Team/b.zip", "Team/c.zip")
				r.rename("Team/a.zip", "Team/b.zip")
			},
			first: seen{
				told:   []string{"a.zip refused doc_kept", "b.zip refused doc_kept", "c.zip refused quota_workspace"},
				space:  files{"a.zip": "a", "b.zip": bigB},
				folder: files{"b.zip": "a", "c.zip": bigB},
			},
			between: func(r *renames) { r.room = 1 << 40 },
			second: seen{
				told:   []string{},
				space:  files{"a.zip": "a", "b.zip": bigB, "c.zip": bigB},
				folder: files{"a.zip": "a", "b.zip": "a", "c.zip": bigB},
			},
		},
		{
			name:  "a longer chain",
			start: files{"z.zip": "z", "a.zip": "a", "b.zip": secret},
			agent: func(r *renames) {
				r.scan(secretscan.Block)
				r.rename("Team/b.zip", "Team/c.py")
				r.rename("Team/a.zip", "Team/b.zip")
				r.rename("Team/z.zip", "Team/a.zip")
			},
			first: seen{
				told:   []string{"a.zip refused doc_kept", "b.zip refused doc_kept", "c.py refused upload_secret_found", "z.zip refused doc_kept"},
				space:  files{"z.zip": "z", "a.zip": "a", "b.zip": secret},
				folder: files{"a.zip": "z", "b.zip": "a", "c.py": secret},
			},
			second: seen{
				told:   []string{"c.py refused upload_secret_found"},
				space:  files{"z.zip": "z", "a.zip": "a", "b.zip": secret},
				folder: files{"z.zip": "z", "a.zip": "z", "b.zip": "a", "c.py": secret},
			},
		},
		{
			name:  "someone replaces the kept file between turns",
			start: files{"a.zip": bigA, "b.zip": "b"},
			agent: func(r *renames) {
				r.room = small
				r.rename("Team/a.zip", "Team/b.zip")
			},
			first: seen{
				told:   []string{"a.zip refused doc_kept", "b.zip refused quota_workspace"},
				space:  files{"a.zip": bigA, "b.zip": "b"},
				folder: files{"b.zip": bigA},
			},
			between: func(r *renames) {
				r.room = 1 << 40
				r.upload(r.team, "a.zip", "theirs")
			},
			second: seen{
				told:   []string{},
				space:  files{"a.zip": "theirs", "b.zip": bigA},
				folder: files{"a.zip": "theirs", "b.zip": bigA},
			},
		},
		{
			name:  "a legal hold lifted before the next turn",
			start: files{"old.zip": secret},
			agent: func(r *renames) {
				r.scan(secretscan.Block)
				r.kb.SetLegalHold(func(access.Space) (bool, error) { return true, nil })
				r.rename("Team/old.zip", "Team/new.py")
			},
			first: seen{
				told:   []string{"new.py refused upload_secret_found", "old.zip refused legal_hold_in_force"},
				space:  files{"old.zip": secret},
				folder: files{"new.py": secret},
			},
			between: func(r *renames) {
				r.kb.SetLegalHold(func(access.Space) (bool, error) { return false, nil })
			},
			second: seen{
				told:   []string{"new.py refused upload_secret_found"},
				space:  files{"old.zip": secret},
				folder: files{"old.zip": secret, "new.py": secret},
			},
		},
		{
			name:  "a folder takes the kept file's name",
			start: files{"x/a.zip": "zip"},
			agent: func(r *renames) {
				r.scan(secretscan.Block)
				r.fw.drop(r.conv, "Team/x/a.zip")
				r.fw.edit(r.conv, "Team/x/a.zip/clean.md", "clean")
				r.fw.edit(r.conv, "Team/z.py", secret)
			},
			first: seen{
				told:   []string{"x/a.zip refused x/a (2).zip doc_kept", "x/a.zip/clean.md saved", "z.py refused upload_secret_found"},
				space:  files{"x/a (2).zip": "zip", "x/a.zip/clean.md": "clean"},
				folder: files{"x/a.zip/clean.md": "clean", "z.py": secret},
			},
			second: seen{
				told:   []string{"z.py refused upload_secret_found"},
				space:  files{"x/a (2).zip": "zip", "x/a.zip/clean.md": "clean"},
				folder: files{"x/a (2).zip": "zip", "x/a.zip/clean.md": "clean", "z.py": secret},
			},
		},
		{
			name:  "the folder is renamed by case only",
			start: files{"Docs/a.zip": secret, "Docs/n.md": "n"},
			agent: func(r *renames) {
				r.scan(secretscan.Block)
				r.rename("Team/Docs/a.zip", "Team/docs/a.py")
				r.rename("Team/Docs/n.md", "Team/docs/n.md")
			},
			first: seen{
				told:   []string{"Docs/a.zip refused a (2).zip doc_kept", "Docs/n.md moved docs/n.md", "docs/a.py refused upload_secret_found"},
				space:  files{"a (2).zip": secret, "docs/n.md": "n"},
				folder: files{"docs/a.py": secret, "docs/n.md": "n"},
			},
			second: seen{
				told:   []string{"docs/a.py refused upload_secret_found"},
				space:  files{"a (2).zip": secret, "docs/n.md": "n"},
				folder: files{"a (2).zip": secret, "docs/a.py": secret, "docs/n.md": "n"},
			},
		},
		{
			name:  "moved to a private folder",
			start: files{"a.zip": "a", "hr/x.md": "x"},
			agent: func(r *renames) {
				r.markFolder("hr")
				r.rename("Team/a.zip", "Team/hr/a.zip")
			},
			first: seen{
				told:   []string{"a.zip refused doc_kept", "hr/a.zip refused agent_private"},
				space:  files{"a.zip": "a", "hr/x.md": "x"},
				folder: files{"hr/a.zip": "a", "hr/x.md": "x"},
			},
			second: seen{
				told:   []string{"hr/a.zip refused agent_private"},
				space:  files{"a.zip": "a", "hr/x.md": "x"},
				folder: files{"a.zip": "a", "hr/a.zip": "a"},
			},
		},
		{
			name:  "moved outside every space",
			start: files{"a.zip": "a"},
			agent: func(r *renames) { r.rename("Team/a.zip", "a.zip") },
			first: seen{
				told:   []string{"a.zip refused doc_kept", "a.zip refused outside_space"},
				space:  files{"a.zip": "a"},
				folder: files{},
			},
			second: seen{
				told:   []string{"a.zip refused outside_space"},
				space:  files{"a.zip": "a"},
				folder: files{"a.zip": "a"},
			},
		},
		{
			name:  "moved to a space that is only read",
			start: files{"a.zip": "a"},
			agent: func(r *renames) { r.rename("Team/a.zip", "Reports/a.zip") },
			first: seen{
				told:   []string{"a.zip refused doc_kept", "a.zip refused space_read_only"},
				space:  files{"a.zip": "a"},
				folder: files{},
			},
			second: seen{
				told:   []string{"a.zip refused space_read_only"},
				space:  files{"a.zip": "a"},
				folder: files{"a.zip": "a"},
			},
		},
		{
			name:  "moved to a space the person has just left",
			start: files{"a.zip": "a"},
			agent: func(r *renames) {
				r.rename("Team/a.zip", "Reports/a.zip")
				r.fw.onCollect = func() { r.exec(`DELETE FROM space_members WHERE space_id = ?`, r.reports) }
			},
			first: seen{
				told:   []string{"a.zip refused doc_kept"},
				space:  files{"a.zip": "a"},
				folder: files{},
			},
			second: seen{
				told:   []string{},
				space:  files{"a.zip": "a"},
				folder: files{"a.zip": "a"},
			},
		},
		{
			name:  "moved to a space with no room",
			start: files{"a.zip": bigA},
			agent: func(r *renames) {
				r.room = small
				r.rename("Team/a.zip", "My files/a.zip")
			},
			first: seen{
				told:   []string{"a.zip refused doc_kept", "a.zip refused quota_workspace"},
				space:  files{"a.zip": bigA},
				folder: files{},
			},
			second: seen{
				told:   []string{"a.zip refused quota_workspace"},
				space:  files{"a.zip": bigA},
				folder: files{"a.zip": bigA},
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newRenames(t)
			for name, body := range c.start {
				r.upload(r.team, name, body)
			}
			r.put(r.bob, r.reports, "r.md", "r")
			r.put(r.alice, r.private(r.alice), "m.md", "m")
			r.prepare()
			c.agent(r)
			r.want("first turn", r.finish(), c.first)
			r.fw.onCollect = nil
			if c.between != nil {
				c.between(r)
			}
			r.prepare()
			r.want("second turn", r.finish(), c.second)
		})
	}
}

func (r *renames) markFolder(name string) {
	r.t.Helper()
	r.mark(r.alice, r.team, name)
	r.exec(`UPDATE agent_private_paths SET is_folder = 1 WHERE path = ?`, name)
}

func TestAFileMovedToAnotherSpaceThatDoesNotTakeItStaysInItsOwn(t *testing.T) {
	t.Parallel()
	full := error(&quota.Error{Scope: quota.ScopeWorkspace, Limit: 1, Used: 1})
	for _, c := range []struct {
		name    string
		toTeam  bool
		refusal error
		code    string
	}{
		{"a full team space", true, full, "quota_workspace"},
		{"a full personal space", false, full, "quota_workspace"},
		{"a team space that can't be measured", true, quota.ErrUnavailable, "save_failed"},
		{"a personal space that can't be measured", false, quota.ErrUnavailable, "save_failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newRenames(t)
			from, to, move := r.team, r.private(r.alice), []string{"Team/a.zip", "My files/a.zip"}
			if c.toTeam {
				from, to, move = to, from, []string{"My files/a.zip", "Team/a.zip"}
			}
			r.upload(from, "a.zip", "a")
			r.upload(to, "m.md", "m")
			r.prepare()
			r.kb.SetQuota(func(sp access.Space, _ int64) (func(), error) {
				if sp.ID == to {
					return nil, c.refusal
				}
				return nil, nil
			})
			r.rename(move[0], move[1])

			if told, want := r.finish(), []string{"a.zip refused doc_kept", "a.zip refused " + c.code}; !slices.Equal(told, want) {
				t.Fatalf("told %q, want %q", told, want)
			}
			if got := r.files(from); !maps.Equal(got, map[string]string{"a.zip": "a"}) {
				t.Fatalf("its space has %q", got)
			}
		})
	}
}

func TestARefusedFileThatStaysHoldsBackOnlyDeletesOfFilesOutsideGit(t *testing.T) {
	t.Parallel()
	r := newRenames(t)
	r.upload(r.team, "a.zip", "a")
	r.upload(r.team, "n.md", "n")
	r.upload(r.team, "r.zip", "old build")
	r.prepare()
	r.scan(secretscan.Block)
	r.fw.edit(r.conv, "Team/k.py", "AK"+"IA"+strings.Repeat("Q7", 8))
	r.finish()
	r.prepare()
	r.fw.drop(r.conv, "Team/a.zip")
	r.fw.drop(r.conv, "Team/n.md")
	r.fw.edit(r.conv, "Team/r.zip", "new build")

	told := r.finish()

	if want := []string{"a.zip refused doc_kept", "k.py refused upload_secret_found", "n.md deleted", "r.zip saved"}; !slices.Equal(told, want) {
		t.Fatalf("told %q, want %q", told, want)
	}
	if got, want := r.files(r.team), (map[string]string{"a.zip": "a", "r.zip": "new build"}); !maps.Equal(got, want) {
		t.Fatalf("the space has %q, want %q", got, want)
	}
	r.fw.drop(r.conv, "Team/k.py")
	r.prepare()
	r.fw.drop(r.conv, "Team/a.zip")
	if told := r.finish(); !slices.Equal(told, []string{"a.zip deleted"}) {
		t.Fatalf("with nothing refused, told %q", told)
	}
}

func TestAFileKeptBackByAChainIsSavedOnceTheAgentEditsItAgain(t *testing.T) {
	t.Parallel()
	r := newRenames(t)
	r.upload(r.team, "a.zip", "a")
	r.upload(r.team, "b.zip", strings.Repeat("B", 9000))
	r.prepare()
	r.room = 1000
	r.rename("Team/b.zip", "Team/c.zip")
	r.rename("Team/a.zip", "Team/b.zip")
	r.finish()
	r.room = 1 << 40
	r.prepare()
	r.fw.edit(r.conv, "Team/b.zip", "again")

	if told := r.finish(); !slices.Equal(told, []string{"b.zip saved"}) {
		t.Fatalf("told %q", told)
	}
	want := map[string]string{"a.zip": "a", "b.zip": "again", "c.zip": strings.Repeat("B", 9000)}
	if got := r.files(r.team); !maps.Equal(got, want) {
		t.Fatalf("the space has %q", got)
	}
}

func TestOnlyWhatTheWorkerCouldNotTakeHoldsBackADelete(t *testing.T) {
	t.Parallel()
	const kept, deleted = "a.zip refused doc_kept", "a.zip deleted"
	for reason, want := range map[cliworker.SkipReason]string{
		cliworker.SkipTooLarge: kept, cliworker.SkipOverCount: kept, cliworker.SkipOverTotal: kept, cliworker.SkipHardLinked: kept,
		cliworker.SkipUnreadable: kept, cliworker.SkipBadName: kept, cliworker.SkipLink: deleted, cliworker.SkipNotRegular: deleted,
	} {
		t.Run(string(reason), func(t *testing.T) {
			t.Parallel()
			r := newRenames(t)
			r.upload(r.team, "a.zip", "a")
			r.prepare()
			r.rename("Team/a.zip", "Team/b.zip")
			r.fw.skipped = []cliworker.Skipped{{Path: "Team/b.zip", Reason: reason}}
			if told := r.finish(); !slices.Equal(told, []string{want}) {
				t.Fatalf("told %q, want %q", told, want)
			}
		})
	}
}
