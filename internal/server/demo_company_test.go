package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/democompany"
	"taskto.ai/taskto/internal/routines"
)

type demoServer struct {
	*stack
	url     string
	company *democompany.Company
	opts    democompany.Options
}

func newDemoServer(t *testing.T) *demoServer {
	t.Helper()
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		o.DataDir = o.BackupDataDir
		o.Routines = routines.New(db)
		if err := o.Routines.Enable(o.Scheduler); err != nil {
			t.Fatal(err)
		}
		if err := apps.New(db, access.New(db, nil)).EnableReminders(o.Scheduler); err != nil {
			t.Fatal(err)
		}
	})
	company, err := democompany.Read(os.DirFS("../../demo/alderfrost"))
	if err != nil {
		t.Fatal(err)
	}
	passwords := map[string]string{}
	for _, p := range company.People {
		passwords[p.Email] = "a password for " + p.Key
	}
	web := httptest.NewServer(s.h)
	t.Cleanup(web.Close)
	return &demoServer{stack: s, url: web.URL, company: company, opts: democompany.Options{
		Base: web.URL, Today: time.Now(), Passwords: passwords, Progress: io.Discard,
	}}
}

func (d *demoServer) workspace(name string) (int64, string) {
	d.t.Helper()
	code, made := d.browser(d.alice.cookie, http.MethodPost, "/api/workspaces", map[string]any{"name": name})
	if code != http.StatusCreated {
		d.t.Fatalf("make a workspace = %d %v", code, made)
	}
	workspace := id(made["workspace"].(map[string]any)["id"])
	return workspace, d.invite(workspace, "admin")
}

func (d *demoServer) invite(workspace int64, role string) string {
	d.t.Helper()
	code, invite := d.browser(d.alice.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/invites", workspace),
		map[string]any{"email": "maya@alderfrost.example", "role": role})
	if code != http.StatusCreated {
		d.t.Fatalf("invite = %d %v", code, invite)
	}
	return invite["token"].(string)
}

func (d *demoServer) login(key string) string {
	d.t.Helper()
	email := key + "@alderfrost.example"
	body := fmt.Sprintf(`{"email":%q,"password":%q}`, email, d.opts.Passwords[email])
	resp, err := http.Post(d.url+"/api/login", "application/json", strings.NewReader(body))
	if err != nil {
		d.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(resp.Cookies()) == 0 {
		d.t.Fatalf("%s signs in = %d", key, resp.StatusCode)
	}
	return resp.Cookies()[0].Value
}

func (d *demoServer) spaces(cookie string, workspace int64) map[string]int64 {
	d.t.Helper()
	code, got := d.browser(cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces", workspace), nil)
	if code != http.StatusOK {
		d.t.Fatalf("spaces = %d %v", code, got)
	}
	found := map[string]int64{}
	for _, v := range got["spaces"].([]any) {
		if space := v.(map[string]any); space["kind"] == "shared" {
			found[space["name"].(string)] = id(space["id"])
		}
	}
	return found
}

func newDemoWithGallery(t *testing.T) *demoServer {
	t.Helper()
	source := officialGallerySource(t)
	d := newDemoServer(t)
	entries, err := d.company.ReadGallery(os.DirFS(source))
	if err != nil {
		t.Fatal(err)
	}
	d.opts.Gallery = entries
	return d
}

func TestOfficialGalleryDemoFillsANewWorkspaceAndNothingElse(t *testing.T) {
	d := newDemoWithGallery(t)
	before := d.spaces(d.alice.cookie, d.one)
	workspace, invite := d.workspace(d.company.Name)
	d.opts.Invite, d.opts.RemoveInviter = invite, true
	d.opts.Progress = whenDone{step: "the boards", then: func() { d.addSomeone(workspace) }}
	result, err := democompany.Load(t.Context(), d.company, d.opts)
	if err != nil {
		t.Fatal(err)
	}
	docs, cards, records := 0, 0, 0
	for _, s := range d.company.Spaces {
		docs += len(s.Docs)
		for _, b := range s.Boards {
			cards += len(b.Cards)
		}
		for _, a := range s.Apps {
			records += len(a.Records)
		}
	}
	if result != (democompany.Result{Workspace: workspace, Docs: docs, Cards: cards, Records: records}) {
		t.Errorf("result = %+v, want %d documents, %d cards, %d records", result, docs, cards, records)
	}

	maya, tom := d.login("maya"), d.login("tom")
	all := d.spaces(maya, workspace)
	if len(all) != len(d.company.Spaces) {
		t.Errorf("the presenter sees %v", all)
	}
	if seen := d.spaces(tom, workspace); len(seen) != 2 || seen["Finance"] != 0 || seen["Sales"] != 0 {
		t.Errorf("the technician sees %v", seen)
	}
	margins := fmt.Sprintf("/api/workspaces/%d/spaces/%d/docs/job-margins.md", workspace, all["Finance"])
	if code, body := d.browser(maya, http.MethodGet, margins, nil); code != http.StatusOK {
		t.Errorf("the presenter reads the margins = %d %v", code, body)
	}
	if code, body := d.browser(tom, http.MethodGet, margins, nil); code != http.StatusNotFound {
		t.Errorf("the technician reads the margins = %d %v", code, body)
	}

	if code, body := d.browser(maya, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/agent-activity/notice", workspace), nil); code != http.StatusOK || body["due"] != false {
		t.Errorf("the notice waits for the presenter = %d %v", code, body)
	}

	if code, body := d.browser(d.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", workspace), nil); code == http.StatusOK {
		t.Errorf("the inviter is still in the demo: %v", body)
	}
	if code, body := d.browser(d.carol.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", workspace), nil); code != http.StatusOK {
		t.Errorf("someone who joined during the run was removed: %d %v", code, body)
	}
	if code, body := d.browser(maya, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", d.one), nil); code == http.StatusOK {
		t.Errorf("the presenter is in the other workspace: %v", body)
	}
	if after := d.spaces(d.alice.cookie, d.one); len(after) != len(before) {
		t.Errorf("the other workspace had %v, now %v", before, after)
	}
}

func TestOfficialGalleryDemoStartsFreshBesideTheOldOne(t *testing.T) {
	d := newDemoWithGallery(t)
	first, invite := d.workspace(d.company.Name)
	d.opts.Invite = invite
	if _, err := democompany.Load(t.Context(), d.company, d.opts); err != nil {
		t.Fatal(err)
	}
	second, invite := d.workspace(d.company.Name)
	d.opts.Invite = invite
	result, err := democompany.Load(t.Context(), d.company, d.opts)
	if err != nil || result.Workspace != second || second == first {
		t.Fatalf("the second copy = %+v %v, want workspace %d", result, err, second)
	}
	if n := len(d.spaces(d.login("maya"), first)); n != len(d.company.Spaces) {
		t.Errorf("the first copy has %d spaces left", n)
	}
}

func (d *demoServer) refuses(workspace int64, role, reason string) {
	d.t.Helper()
	members := d.members(workspace)
	before := d.spaces(d.alice.cookie, workspace)
	d.opts.Invite, d.opts.RemoveInviter = d.invite(workspace, role), true
	result, err := democompany.Load(d.t.Context(), d.company, d.opts)
	if err == nil || !strings.Contains(err.Error(), reason) {
		d.t.Errorf("error = %v, want %q", err, reason)
	}
	if result != (democompany.Result{}) {
		d.t.Errorf("a refused workspace is reported as filled: %+v", result)
	}
	if after := d.spaces(d.alice.cookie, workspace); len(after) != len(before) {
		d.t.Errorf("the workspace had %v, now %v", before, after)
	}
	if role == "admin" {
		if after := d.members(workspace); after != members {
			d.t.Errorf("the workspace had %d members, now %d", members, after)
		}
	}
}

func (d *demoServer) members(workspace int64) int {
	d.t.Helper()
	code, got := d.browser(d.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", workspace), nil)
	if code != http.StatusOK {
		d.t.Fatalf("members = %d %v", code, got)
	}
	return len(got["members"].([]any))
}

func (d *demoServer) addSomeone(workspace int64) {
	d.t.Helper()
	if _, err := d.db.ExecContext(d.t.Context(), "INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')", workspace, d.carol.id); err != nil {
		d.t.Fatal(err)
	}
}

type whenDone struct {
	step string
	then func()
}

func (w whenDone) Write(line []byte) (int, error) {
	if strings.Contains(string(line), w.step) {
		w.then()
	}
	return len(line), nil
}

func TestTheDemoCompanyRefusesAWorkspaceOfAnotherName(t *testing.T) {
	d := newDemoServer(t)
	for _, name := range []string{"Someone's own", "Alderfrost Kitchen", strings.ToLower(d.company.Name)} {
		workspace, _ := d.workspace(name)
		d.refuses(workspace, "admin", "another workspace")
		if after := d.workspaceName(workspace); after != name {
			t.Errorf("the refused workspace %q is now named %q", name, after)
		}
	}
}

func TestTheDemoCompanyRefusesAWorkspaceWithSharedSpaces(t *testing.T) {
	d := newDemoServer(t)
	workspace, _ := d.workspace(d.company.Name)
	if code, body := d.browser(d.alice.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/spaces", workspace), map[string]any{"name": "Plans"}); code != http.StatusCreated {
		t.Fatalf("make a space = %d %v", code, body)
	}
	d.refuses(workspace, "admin", "shared spaces")
}

func TestTheDemoCompanyRefusesAWorkspaceWithOtherMembers(t *testing.T) {
	d := newDemoServer(t)
	workspace, _ := d.workspace(d.company.Name)
	d.addSomeone(workspace)
	d.refuses(workspace, "admin", "other members")
}

func TestTheDemoCompanyNeedsAnAdminsInvitation(t *testing.T) {
	d := newDemoServer(t)
	workspace, _ := d.workspace(d.company.Name)
	d.refuses(workspace, "member", "as an admin")
}

func (d *demoServer) workspaceName(workspace int64) string {
	d.t.Helper()
	var name string
	if err := d.db.QueryRowContext(d.t.Context(), "SELECT name FROM workspaces WHERE id = ?", workspace).Scan(&name); err != nil {
		d.t.Fatal(err)
	}
	return name
}

func TestTheDemoCompanyCorrectsANameWithoutItsFinalLetter(t *testing.T) {
	d := newDemoServer(t)
	workspace, invite := d.workspace(strings.TrimSuffix(d.company.Name, "s"))
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	d.opts.Invite = invite
	d.opts.Progress = whenDone{step: "the workspace", then: stop}
	result, err := democompany.Load(ctx, d.company, d.opts)
	if !errors.Is(err, context.Canceled) || result.Workspace != workspace {
		t.Fatalf("the load = %+v %v, want it stopped after entering workspace %d", result, err, workspace)
	}
	if name := d.workspaceName(workspace); name != d.company.Name {
		t.Errorf("the workspace is named %q, want %q", name, d.company.Name)
	}
}

func TestTheDemoCompanyKeepsTheNameOfAWorkspaceItRefuses(t *testing.T) {
	d := newDemoServer(t)
	misspelled := strings.TrimSuffix(d.company.Name, "s")
	workspace, _ := d.workspace(misspelled)
	d.addSomeone(workspace)
	d.refuses(workspace, "admin", "other members")
	if name := d.workspaceName(workspace); name != misspelled {
		t.Errorf("the refused workspace is now named %q, want %q", name, misspelled)
	}
}
