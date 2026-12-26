//go:build unix

package nodes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodefolders"
)

type folderRig struct {
	state     *os.Root
	statePath string
	home      string
}

func newFolderRig(t *testing.T) *folderRig {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(home, ".local", "state", "taskto")
	if err := os.MkdirAll(statePath, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(statePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return &folderRig{state: root, statePath: statePath, home: home}
}

func (r *folderRig) dir(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(r.home, name)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAFolderIsKeptInNodeJSONAndComesBack(t *testing.T) {
	r := newFolderRig(t)
	projects := r.dir(t, "Projects")
	added, err := AddNodeFolder(r.state, r.statePath, projects, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if added.Label != "Projects" || added.Path != projects || !added.Write || !nodefolders.ValidID(added.ID) {
		t.Fatalf("added %+v", added)
	}
	other, err := AddNodeFolder(r.state, r.statePath, r.dir(t, "Reference"), "Docs", false)
	if err != nil || other.Write || other.Label != "Docs" {
		t.Fatalf("added %+v, %v", other, err)
	}
	listed, err := ListNodeFolders(r.state)
	if err != nil || len(listed) != 2 || listed[0] != added || listed[1] != other {
		t.Fatalf("listed %v, %v", listed, err)
	}
	data, err := os.ReadFile(filepath.Join(r.statePath, nodeConfigFile))
	if err != nil || !strings.Contains(string(data), `"folders"`) {
		t.Fatalf("node.json holds %s, %v", data, err)
	}
	if err := RemoveNodeFolder(r.state, added.ID); err != nil {
		t.Fatal(err)
	}
	if listed, _ = ListNodeFolders(r.state); len(listed) != 1 || listed[0] != other {
		t.Fatalf("after the removal %v", listed)
	}
	if err := RemoveNodeFolder(r.state, added.ID); err == nil {
		t.Fatal("a folder that is gone was removed again")
	}
}

func TestAFolderIsResolvedAndChecked(t *testing.T) {
	r := newFolderRig(t)
	real := r.dir(t, "real")
	if err := os.Symlink(real, filepath.Join(r.home, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.home, "file.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	added, err := AddNodeFolder(r.state, r.statePath, filepath.Join(r.home, "link"), "", false)
	if err != nil || added.Path != real {
		t.Fatalf("a link resolved to %+v, %v", added, err)
	}
	for name, path := range map[string]string{
		"a file":    filepath.Join(r.home, "file.txt"),
		"a missing": filepath.Join(r.home, "missing"),
		"the same":  real,
	} {
		if _, err := AddNodeFolder(r.state, r.statePath, path, "x"+name, false); err == nil {
			t.Errorf("%s folder was accepted", name)
		}
	}
	if _, err := AddNodeFolder(r.state, r.statePath, r.dir(t, "second"), "real", false); err == nil {
		t.Error("a label used twice was accepted")
	}
	if _, err := AddNodeFolder(r.state, r.statePath, r.dir(t, "third"), "bad\nlabel", false); err == nil {
		t.Error("a label with a control character was accepted")
	}
}

func TestTheNodesOwnStateCanNeverBeShared(t *testing.T) {
	r := newFolderRig(t)
	for name, path := range map[string]string{
		"the state":       r.statePath,
		"inside it":       r.dir(t, ".local/state/taskto/inside"),
		"its parent":      filepath.Join(r.home, ".local", "state"),
		"the whole home":  r.home,
		"a link to state": filepath.Join(r.home, "to-state"),
	} {
		if name == "a link to state" {
			if err := os.Symlink(r.statePath, path); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := AddNodeFolder(r.state, r.statePath, path, "x", true); err == nil {
			t.Errorf("%s was shared", name)
		}
	}
	listed, _ := ListNodeFolders(r.state)
	if len(listed) != 0 {
		t.Fatalf("folders %v", listed)
	}
}

func TestAHandEditedFolderOverTheStateIsNotServed(t *testing.T) {
	r := newFolderRig(t)
	good := r.dir(t, "good")
	id, _ := nodefolders.NewID()
	bad, _ := nodefolders.NewID()
	settings := NodeSettings{Folders: []nodefolders.Folder{
		{ID: id, Label: "Good", Path: good},
		{ID: bad, Label: "Home", Path: r.home, Write: true},
	}}
	if err := SaveNodeSettings(r.state, settings); err != nil {
		t.Fatal(err)
	}
	folders, err := NewFolderSource(r.state, r.statePath).Folders()
	if err != nil || len(folders) != 1 || folders[0].ID != id {
		t.Fatalf("served %v, %v", folders, err)
	}
}

func TestNodeJSONFoldersAreReadStrictly(t *testing.T) {
	const id = "0123456789abcdef"
	good := `{"id":"` + id + `","label":"Projects","path":"/srv/projects","write":true}`
	if _, err := parseNodeConfig([]byte(`{"folders":[` + good + `]}`)); err != nil {
		t.Fatal(err)
	}
	for name, doc := range map[string]string{
		"not a list":      `{"folders":{}}`,
		"null":            `{"folders":null}`,
		"an extra field":  `{"folders":[{"id":"` + id + `","label":"P","path":"/srv/p","write":true,"x":1}]}`,
		"a missing field": `{"folders":[{"id":"` + id + `","label":"P","path":"/srv/p"}]}`,
		"a string write":  `{"folders":[{"id":"` + id + `","label":"P","path":"/srv/p","write":"yes"}]}`,
		"a relative path": `{"folders":[{"id":"` + id + `","label":"P","path":"p","write":false}]}`,
		"an unclean path": `{"folders":[{"id":"` + id + `","label":"P","path":"/srv/../p","write":false}]}`,
		"a bad id":        `{"folders":[{"id":"x","label":"P","path":"/srv/p","write":false}]}`,
		"a bad label":     `{"folders":[{"id":"` + id + `","label":"","path":"/srv/p","write":false}]}`,
		"a repeated id":   `{"folders":[` + good + `,` + good + `]}`,
		"seventeen":       `{"folders":[` + strings.TrimSuffix(strings.Repeat(good+",", 17), ",") + `]}`,
	} {
		if _, err := parseNodeConfig([]byte(doc)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestTheWorkerAPIServesFoldersOnlyToThePairedAccount(t *testing.T) {
	r := newFolderRig(t)
	shared := r.dir(t, "shared")
	if err := os.WriteFile(filepath.Join(shared, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	folder, err := AddNodeFolder(r.state, r.statePath, shared, "Shared", true)
	if err != nil {
		t.Fatal(err)
	}
	account := cliowner.Account{User: 9, Identity: "0123456789abcdef0123456789abcdef"}
	mounts, err := NodeOptions{Account: account, Folders: NewFolderSource(r.state, r.statePath)}.workerMounts()
	if err != nil {
		t.Fatal(err)
	}
	api := requireIdentity(account, nodeWorkerAPI(nil, mounts...))
	get := func(identity, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
		if identity != "" {
			req.Header.Set(IdentityHeader, identity)
		}
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec
	}
	if rec := get(account.Identity, "/folders/users/9"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), folder.ID) || strings.Contains(rec.Body.String(), shared) {
		t.Fatalf("the folders: %d %s", rec.Code, rec.Body)
	}
	if rec := get("fedcba9876543210fedcba9876543210", "/folders/users/9"); rec.Code != http.StatusNotFound {
		t.Fatalf("another identity: %d", rec.Code)
	}
	if rec := get("", "/folders/users/9"); rec.Code != http.StatusNotFound {
		t.Fatalf("no identity: %d", rec.Code)
	}
	if rec := get(account.Identity, "/folders/users/10"); rec.Code == http.StatusOK {
		t.Fatalf("another user: %d", rec.Code)
	}
	if err := RemoveNodeFolder(r.state, folder.ID); err != nil {
		t.Fatal(err)
	}
	rec := get(account.Identity, "/folders/users/9")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), folder.ID) {
		t.Fatalf("after the removal: %d %s", rec.Code, rec.Body)
	}
}

func TestNoFoldersAreMountedWithoutASourceOrAnAccount(t *testing.T) {
	r := newFolderRig(t)
	account := cliowner.Account{User: 9, Identity: "0123456789abcdef0123456789abcdef"}
	for name, opts := range map[string]NodeOptions{
		"no source":  {Account: account},
		"no account": {Folders: NewFolderSource(r.state, r.statePath)},
	} {
		mounts, err := opts.workerMounts()
		if err != nil {
			t.Fatal(err)
		}
		api := nodeWorkerAPI(nil, mounts...)
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/folders/users/9", nil)
		req.Header.Set(IdentityHeader, account.Identity)
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
}

func TestTheFolderHandlersIdentityHeaderIsTheNodesOwn(t *testing.T) {
	if nodefolders.IdentityHeader != IdentityHeader {
		t.Fatalf("%s and %s", nodefolders.IdentityHeader, IdentityHeader)
	}
}

func TestTheStateIsRecognisedByIdentityAndNotOnlyByName(t *testing.T) {
	r := newFolderRig(t)
	swapped := filepath.Join(r.home, ".LOCAL", "state", "taskto")
	if _, err := os.Stat(swapped); err != nil {
		t.Skip("this filesystem tells names apart by case")
	}
	if nodefolders.Overlaps(swapped, r.statePath) {
		t.Fatal("the names were taken for the same")
	}
	if _, err := AddNodeFolder(r.state, r.statePath, swapped, "state", true); err == nil {
		t.Fatal("the state directory was shared under another spelling of its name")
	}
	if listed, _ := ListNodeFolders(r.state); len(listed) != 0 {
		t.Fatalf("folders %v", listed)
	}
}

func TestAFolderTurnedIntoALinkToTheStateIsNotServed(t *testing.T) {
	r := newFolderRig(t)
	shared := r.dir(t, "shared")
	if err := os.WriteFile(filepath.Join(r.statePath, "credential"), []byte("pairing secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder, err := AddNodeFolder(r.state, r.statePath, shared, "Shared", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(shared); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.statePath, shared); err != nil {
		t.Fatal(err)
	}
	account := cliowner.Account{User: 9, Identity: "0123456789abcdef0123456789abcdef"}
	mounts, err := NodeOptions{Account: account, Folders: NewFolderSource(r.state, r.statePath)}.workerMounts()
	if err != nil {
		t.Fatal(err)
	}
	api := requireIdentity(account, nodeWorkerAPI(nil, mounts...))
	send := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
		req.Header.Set(IdentityHeader, account.Identity)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec
	}
	if rec := send(http.MethodGet, "/folders/users/9", ""); strings.Contains(rec.Body.String(), folder.ID) {
		t.Fatalf("a folder over the state is listed: %s", rec.Body)
	}
	rec := send(http.MethodPost, "/folders/users/9/"+folder.ID+"/read", `{"path":"credential","offset":0,"length":10}`)
	if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "pairing") {
		t.Fatalf("the state was read: %d %s", rec.Code, rec.Body)
	}
}

func TestTheFolderSourceCarriesTheStateGuard(t *testing.T) {
	r := newFolderRig(t)
	if NewFolderSource(r.state, r.statePath).Guard() == nil {
		t.Fatal("the source guards nothing")
	}
}

func TestTheNodesFileRoutesHoldAnUpdateBack(t *testing.T) {
	r := newFolderRig(t)
	for _, path := range []string{"/files/1/2/put", "/folders/users/1/f/read"} {
		board := &activityBoard{}
		mounts, err := NodeOptions{Account: cliowner.Account{User: 1, Identity: "0123456789abcdef0123456789abcdef"}, Folders: NewFolderSource(r.state, r.statePath), Turns: http.NotFoundHandler(), activity: board}.workerMounts()
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		for _, mount := range mounts {
			mount(mux)
		}
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, nil))
		if !board.busy() {
			t.Errorf("%s is a transfer no update waits for", path)
		}
	}
}
