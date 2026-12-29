package clifiles_test

import (
	"context"
	"fmt"
	"io"
	"maps"
	"path"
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
			name:  "a chain that a full quota refuses, saved once there is room",
			start: files{"a.zip": "a", "b.zip": bigB},
			agent: func(r *renames) {
				r.room = small
				r.rename("Team/b.zip", "Team/c.zip")
				r.rename("Team/a.zip", "Team/b.zip")
			},
			first: seen{
				told:   []string{"a.zip refused doc_kept", "b.zip refused quota_workspace", "c.zip refused quota_workspace"},
				space:  files{"a.zip": "a", "b.zip": bigB},
				folder: files{"b.zip": "a", "c.zip": bigB},
			},
			between: func(r *renames) { r.room = 1 << 40 },
			second: seen{
				told:   []string{},
				space:  files{"a.zip": "a", "b.zip": "a", "c.zip": bigB},
				folder: files{"a.zip": "a", "b.zip": "a", "c.zip": bigB},
			},
		},
		{
			name:  "a swap that a full quota refuses, saved once there is room",
			start: files{"a.zip": bigA, "b.zip": bigB},
			agent: func(r *renames) {
				r.room = small
				r.fw.edit(r.conv, "Team/a.zip", bigB)
				r.fw.edit(r.conv, "Team/b.zip", bigA)
			},
			first: seen{
				told:   []string{"a.zip refused quota_workspace", "b.zip refused quota_workspace"},
				space:  files{"a.zip": bigA, "b.zip": bigB},
				folder: files{"a.zip": bigB, "b.zip": bigA},
			},
			between: func(r *renames) { r.room = 1 << 40 },
			second: seen{
				told:   []string{},
				space:  files{"a.zip": bigB, "b.zip": bigA},
				folder: files{"a.zip": bigB, "b.zip": bigA},
			},
		},
		{
			name:  "a chain whose last name is refused",
			start: files{"a.zip": "a", "b.zip": secret},
			agent: func(r *renames) {
				r.scan(secretscan.Block)
				r.rename("Team/b.zip", "Team/c.py")
				r.rename("Team/a.zip", "Team/b.zip")
			},
			first: seen{
				told:   []string{"a.zip refused doc_kept", "b.zip copied b (2).zip doc_kept", "c.py refused upload_secret_found"},
				space:  files{"a.zip": "a", "b.zip": secret, "b (2).zip": "a"},
				folder: files{"b.zip": "a", "c.py": secret},
			},
			second: seen{
				told:   []string{"c.py refused upload_secret_found"},
				space:  files{"a.zip": "a", "b.zip": secret, "b (2).zip": "a"},
				folder: files{"a.zip": "a", "b.zip": secret, "b (2).zip": "a", "c.py": secret},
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
				told:   []string{"a.zip saved", "b.zip copied b (2).zip doc_kept", "c.py refused upload_secret_found", "z.zip refused doc_kept"},
				space:  files{"z.zip": "z", "a.zip": "z", "b.zip": secret, "b (2).zip": "a"},
				folder: files{"a.zip": "z", "b.zip": "a", "c.py": secret},
			},
			second: seen{
				told:   []string{"c.py refused upload_secret_found"},
				space:  files{"z.zip": "z", "a.zip": "z", "b.zip": secret, "b (2).zip": "a"},
				folder: files{"z.zip": "z", "a.zip": "z", "b.zip": secret, "b (2).zip": "a", "c.py": secret},
			},
		},
		{
			name:  "new work over a refused rename, and someone changes the file",
			start: files{"b.zip": secret},
			agent: func(r *renames) {
				r.scan(secretscan.Block)
				r.rename("Team/b.zip", "Team/c.py")
				r.fw.edit(r.conv, "Team/b.zip", "new work")
			},
			first: seen{
				told:   []string{"b.zip copied b (2).zip doc_kept", "c.py refused upload_secret_found"},
				space:  files{"b.zip": secret, "b (2).zip": "new work"},
				folder: files{"b.zip": "new work", "c.py": secret},
			},
			between: func(r *renames) { r.upload(r.team, "b.zip", "theirs") },
			second: seen{
				told:   []string{"c.py refused upload_secret_found"},
				space:  files{"b.zip": "theirs", "b (2).zip": "new work"},
				folder: files{"b.zip": "theirs", "b (2).zip": "new work", "c.py": secret},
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
		also    int
	}{
		{"a full team space", true, full, "quota_workspace", 0},
		{"a full personal space", false, full, "quota_workspace", 0},
		{"a team space that can't be measured", true, quota.ErrUnavailable, "save_failed", 0},
		{"a personal space that can't be measured", false, quota.ErrUnavailable, "save_failed", 0},
		{"a full team space that also loses a file", true, full, "quota_workspace", 1},
		{"a full personal space that also loses a file", false, full, "quota_workspace", 1},
		{"a full team space that also loses three files", true, full, "quota_workspace", 3},
		{"a full personal space that also loses three files", false, full, "quota_workspace", 3},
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
			for i := range c.also {
				r.upload(to, fmt.Sprintf("old%d.md", i), "old")
			}
			r.prepare()
			r.kb.SetQuota(func(sp access.Space, _ int64) (func(), error) {
				if sp.ID == to {
					return nil, c.refusal
				}
				return nil, nil
			})
			r.rename(move[0], move[1])
			want := []string{"a.zip refused doc_kept", "a.zip refused " + c.code}
			for i := range c.also {
				r.fw.drop(r.conv, path.Join(path.Dir(move[1]), fmt.Sprintf("old%d.md", i)))
				want = append(want, fmt.Sprintf("old%d.md deleted", i))
			}

			if told := r.finish(); !slices.Equal(told, want) {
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

func TestAWriteNeverErasesAFileWhoseNewPlaceDidNotTakeIt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, to string
		before   func(r *renames)
		after    func(r *renames)
	}{
		{name: "a private folder", to: "Team/hr/c.zip", before: func(r *renames) { r.markFolder("hr") }},
		{name: "outside every space", to: "c.zip"},
		{name: "a space that is only read", to: "Reports/c.zip"},
		{name: "a space with no room", to: "My files/c.zip", before: func(r *renames) { r.fullIn(r.private(r.alice)) }},
		{name: "a space left while the agent worked", to: "Reports/c.zip", after: func(r *renames) {
			r.exec(`DELETE FROM space_members WHERE space_id = ?`, r.reports)
		}},
		{name: "a space denied while the agent worked", to: "Reports/c.zip", after: func(r *renames) { r.deny(r.reports) }},
	} {
		for _, over := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, written over %v", c.name, over), func(t *testing.T) {
				t.Parallel()
				r := newRenames(t)
				r.upload(r.team, "b.zip", "B")
				r.put(r.alice, r.team, "hr/x.md", "x")
				r.put(r.bob, r.reports, "r.md", "r")
				r.put(r.alice, r.private(r.alice), "m.md", "m")
				if c.before != nil {
					c.before(r)
				}
				r.prepare()
				r.rename("Team/b.zip", c.to)
				want := map[string]string{"b.zip": "B", "hr/x.md": "x"}
				if over {
					r.fw.edit(r.conv, "Team/b.zip", "new work")
					want["b (2).zip"] = "new work"
				}
				if c.after != nil {
					c.after(r)
				}
				r.finish()
				if got := r.files(r.team); !maps.Equal(got, want) {
					t.Fatalf("the space has %q, want %q", got, want)
				}
			})
		}
	}
}

func (r *renames) fullIn(space int64) {
	r.kb.SetQuota(func(sp access.Space, _ int64) (func(), error) {
		if sp.ID == space {
			return nil, &quota.Error{Scope: quota.ScopeWorkspace, Limit: 1, Used: 1}
		}
		return nil, nil
	})
}

func TestTheFilesOfASpaceTheTurnNoLongerSavesHoldNothingBackUnlessTheyAreNew(t *testing.T) {
	t.Parallel()
	r := newRenames(t)
	r.upload(r.team, "a.zip", "a")
	r.put(r.bob, r.reports, "r.md", "r")
	r.prepare()
	r.deny(r.reports)
	r.fw.drop(r.conv, "Team/a.zip")

	if told := r.finish(); !slices.Equal(told, []string{"a.zip deleted"}) {
		t.Fatalf("told %q", told)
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

func TestAFileMovedToASpaceThatClosesWhileTheAgentWorksStaysInItsOwn(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ change, told string }{
		"the person leaves it":        {`DELETE FROM space_members WHERE space_id = ?`, ""},
		"the person may only read it": {`UPDATE space_members SET role = 'viewer' WHERE space_id = ?`, "a.zip refused space_read_only"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRenames(t)
			mine := r.private(r.alice)
			r.upload(mine, "a.zip", "a")
			r.put(r.alice, r.team, "n.md", "n")
			r.prepare()
			r.rename("My files/a.zip", "Team/a.zip")
			r.fw.onCollect = func() { r.exec(c.change, r.team) }
			want := []string{"a.zip refused doc_kept"}
			if c.told != "" {
				want = append(want, c.told)
			}

			if told := r.finish(); !slices.Equal(told, want) {
				t.Fatalf("told %q, want %q", told, want)
			}
			if got := r.files(mine); !maps.Equal(got, map[string]string{"a.zip": "a"}) {
				t.Fatalf("its space has %q", got)
			}
		})
	}
}

func TestAFileMovedToASpaceThatIsOnlyReadAndEditedStaysInItsOwn(t *testing.T) {
	t.Parallel()
	r := newRenames(t)
	r.upload(r.team, "a.zip", "a")
	for _, name := range []string{"b.md", "c.md"} {
		r.put(r.bob, r.reports, name, name)
	}
	r.prepare()
	r.fw.drop(r.conv, "Team/a.zip")
	r.fw.edit(r.conv, "Reports/a.zip", "edited")
	r.fw.drop(r.conv, "Reports/b.md")
	r.fw.drop(r.conv, "Reports/c.md")

	r.finish()

	if got, want := r.files(r.team), (map[string]string{"a.zip": "a"}); !maps.Equal(got, want) {
		t.Fatalf("the space has %q, want %q", got, want)
	}
}

func TestAFullSpaceIsAskedBeforeTheOneThatLosesTheFile(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, moved, over string
		want              map[string]string
	}{
		{name: "edited on the way", moved: "edited", want: map[string]string{"a.zip": "a"}},
		{name: "another file in its old place", moved: "a", over: "new", want: map[string]string{"a.zip": "a", "a (2).zip": "new"}},
	} {
		for _, toTeam := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, to the team space %v", c.name, toTeam), func(t *testing.T) {
				t.Parallel()
				r := newRenames(t)
				from, to, folder, other := r.team, r.private(r.alice), "Team", "My files"
				if toTeam {
					from, to, folder, other = to, from, other, folder
				}
				r.upload(from, "a.zip", "a")
				r.put(r.alice, to, "n.md", "n")
				r.prepare()
				r.fullIn(to)
				r.fw.drop(r.conv, folder+"/a.zip")
				r.fw.edit(r.conv, other+"/a.zip", c.moved)
				if c.over != "" {
					r.fw.edit(r.conv, folder+"/a.zip", c.over)
				}

				r.finish()

				if got := r.files(from); !maps.Equal(got, c.want) {
					t.Fatalf("its space has %q, want %q", got, c.want)
				}
			})
		}
	}
}

func TestFilesSwappedBetweenSpacesAreNeverLost(t *testing.T) {
	t.Parallel()
	for _, refuses := range []string{"Team", "My files", "neither"} {
		for _, inPlace := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s refuses, in place %v", refuses, inPlace), func(t *testing.T) {
				t.Parallel()
				r := newRenames(t)
				mine := r.private(r.alice)
				r.upload(mine, "m.zip", "MINE")
				r.upload(r.team, "t.zip", "TEAM")
				r.prepare()
				if space, ok := map[string]int64{"Team": r.team, "My files": mine}[refuses]; ok {
					r.fullIn(space)
				}
				if inPlace {
					r.fw.edit(r.conv, "My files/m.zip", "TEAM")
					r.fw.edit(r.conv, "Team/t.zip", "MINE")
				} else {
					r.rename("My files/m.zip", "Team/m.zip")
					r.rename("Team/t.zip", "My files/t.zip")
				}

				told := r.finish()

				r.holds(told, "MINE", "TEAM")
			})
		}
	}
}

func TestAFileMovedIntoASpaceThatSwapsWithAnotherIsNeverLost(t *testing.T) {
	t.Parallel()
	for _, private := range []bool{false, true} {
		t.Run(fmt.Sprintf("from the personal space %v", private), func(t *testing.T) {
			t.Parallel()
			r := newRenames(t)
			r.exec(`UPDATE space_members SET role = 'editor' WHERE space_id = ? AND user_id = ?`, r.reports, r.alice)
			spaces := map[string]int64{"Reports": r.reports, "My files": r.private(r.alice)}
			loser, other := "Reports", "My files"
			if private {
				loser, other = other, loser
			}
			r.upload(spaces[loser], "c.zip", "C")
			r.upload(spaces[other], "b.zip", "B")
			r.upload(r.team, "a.zip", "A")
			r.prepare()
			r.fullIn(r.team)
			r.rename(loser+"/c.zip", "Team/c.zip")
			r.rename("Team/a.zip", other+"/a.zip")
			r.rename(other+"/b.zip", "Team/b.zip")

			told := r.finish()

			r.holds(told, "A", "B", "C")
		})
	}
}

func (r *renames) holds(told []string, bodies ...string) {
	r.t.Helper()
	held := []string{}
	for _, space := range []int64{r.team, r.reports, r.private(r.alice)} {
		held = slices.AppendSeq(held, maps.Values(r.files(space)))
	}
	for _, body := range bodies {
		if !slices.Contains(held, body) {
			r.t.Errorf("%s is in no space: told %q", body, told)
		}
	}
}

func TestTheSameVersionIsSavedBesideAFileOnce(t *testing.T) {
	t.Parallel()
	r := newRenames(t)
	r.upload(r.team, "b.zip", "original")
	r.prepare()
	r.fw.edit(r.conv, "backup.zip", "original")
	for range 3 {
		r.fw.edit(r.conv, "Team/b.zip", "a build")
		if told := r.finish(); !slices.Contains(told, "b.zip copied b (2).zip doc_kept") {
			t.Fatalf("told %q", told)
		}
		r.prepare()
	}
	if got, want := r.files(r.team), (map[string]string{"b.zip": "original", "b (2).zip": "a build"}); !maps.Equal(got, want) {
		t.Fatalf("the space has %q, want %q", got, want)
	}
}

func TestAMoveBetweenSpacesThatIsSavedLeavesNoCopyBehind(t *testing.T) {
	t.Parallel()
	for _, over := range []string{"", "new"} {
		for _, toTeam := range []bool{false, true} {
			t.Run(fmt.Sprintf("in its old place %q, to the team space %v", over, toTeam), func(t *testing.T) {
				t.Parallel()
				r := newRenames(t)
				from, to, folder, other := r.team, r.private(r.alice), "Team", "My files"
				if toTeam {
					from, to, folder, other = to, from, other, folder
				}
				r.upload(from, "a.zip", "a")
				for _, name := range []string{"n.md", "o.md"} {
					r.put(r.alice, to, name, name)
				}
				r.prepare()
				r.rename(folder+"/a.zip", other+"/a.zip")
				r.fw.drop(r.conv, other+"/n.md")
				r.fw.drop(r.conv, other+"/o.md")
				want := map[string]string{}
				if over != "" {
					r.fw.edit(r.conv, folder+"/a.zip", over)
					want["a.zip"] = over
				}

				told := r.finish()

				if got := r.files(from); !maps.Equal(got, want) {
					t.Errorf("its old space has %q, want %q: told %q", got, want, told)
				}
				if got := r.files(to); !maps.Equal(got, map[string]string{"a.zip": "a"}) {
					t.Errorf("its new space has %q", got)
				}
			})
		}
	}
}
