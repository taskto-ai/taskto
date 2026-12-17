//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodefolders"
)

const diskFolder = "00000000000000b2"

type diskSource struct{ dir string }

func (d diskSource) Folders() ([]nodefolders.Folder, error) {
	return []nodefolders.Folder{{ID: diskFolder, Label: "Projects", Path: d.dir, Write: true}}, nil
}

func (diskSource) Guard() *nodefolders.Guard { return nil }

type diskRoundTrip struct {
	h        http.Handler
	identity string
}

func (d diskRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set(nodefolders.IdentityHeader, d.identity)
	rec := httptest.NewRecorder()
	d.h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

type computerDisk struct {
	dir       string
	user      int64
	workspace int64
	computer  int64
	client    *nodefolders.Client
}

func newComputerDisk(t *testing.T, user, workspace int64) *computerDisk {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	identity := "0123456789abcdef0123456789abcdef"
	h, err := nodefolders.NewNodeHandler(diskSource{dir: dir}, cliowner.Account{User: user, Identity: identity})
	if err != nil {
		t.Fatal(err)
	}
	return &computerDisk{dir: dir, user: user, workspace: workspace, computer: 7, client: nodefolders.NewClient(&http.Client{Transport: diskRoundTrip{h: h, identity: identity}}, user)}
}

func (d *computerDisk) ComputerFolders(_ context.Context, user, workspace int64) ([]agenttools.ComputerFolder, error) {
	if user != d.user || workspace != d.workspace {
		return nil, nil
	}
	return []agenttools.ComputerFolder{{Computer: d.computer, ComputerName: "laptop", Folder: diskFolder, Label: "Projects", Write: true, Online: true}}, nil
}

func (d *computerDisk) FolderAccess(_ context.Context, user, workspace, node int64, folder string, _ bool) (*nodefolders.Client, error) {
	if user != d.user || workspace != d.workspace || node != d.computer || folder != diskFolder {
		return nil, nodefolders.ErrWithdrawn
	}
	return d.client, nil
}

func computerCall(name string, args map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	return string(b)
}

func diskWrite(computer int64, path string) string {
	return computerCall("write_computer_file", map[string]any{"computer": computer, "folder": diskFolder, "path": path, "content": "from the agent\n"})
}

func TestAWriteToAComputersFolderWaitsForTheOwnersAllowAtTheNodeRoute(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	target := filepath.Join(c.disk.dir, "plan.md")
	call := diskWrite(c.n.id, "plan.md")
	id := c.ask(admit, call)
	if _, err := os.Stat(target); err == nil {
		t.Fatal("a write ran before the owner was asked")
	}
	if !ran(c.post(admit, computerCall("list_computer_folders", map[string]any{}))) || c.rows(c.execution) != 1 {
		t.Fatalf("a read of the computer's folders made %d questions", c.rows(c.execution))
	}
	if c.runWith(admit, call, id) {
		t.Fatal("a write ran on a question nobody answered")
	}
	if err := c.answer(id, true); err != nil {
		t.Fatal(err)
	}
	if c.runWith(admit, diskWrite(c.n.id, "other.md"), id) {
		t.Fatal("an Allow ran a write to another path")
	}
	if _, err := os.Stat(filepath.Join(c.disk.dir, "other.md")); err == nil {
		t.Fatal("the other path was written")
	}
	if !c.runWith(admit, call, id) {
		t.Fatal("the allowed write did not run")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "from the agent\n" {
		t.Fatalf("the file holds %q, %v", data, err)
	}
	if !ran(c.post(admit, computerCall("read_computer_file", map[string]any{"computer": c.n.id, "folder": diskFolder, "path": "plan.md"}))) {
		t.Fatal("the written file can't be read")
	}
	if c.runWith(admit, call, id) {
		t.Fatal("one Allow ran two writes")
	}
}

func TestADeniedWriteToAComputersFolderRunsNothing(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	call := diskWrite(c.n.id, "denied.md")
	id := c.ask(admit, call)
	if err := c.answer(id, false); err != nil {
		t.Fatal(err)
	}
	if c.runWith(admit, call, id) {
		t.Fatal("a denied write ran")
	}
	if _, err := os.Stat(filepath.Join(c.disk.dir, "denied.md")); err == nil {
		t.Fatal("a denied write left a file")
	}
}
