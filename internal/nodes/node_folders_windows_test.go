package nodes

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/nodefolders"
)

type identified struct{ next http.RoundTripper }

func (i identified) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set(IdentityHeader, testAccount.Identity)
	return i.next.RoundTrip(req)
}

func sharedDirectory(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWindowsFolderCommandsKeepTheList(t *testing.T) {
	state := windowsUserState(t)
	shared := sharedDirectory(t)
	added, err := AddNodeFolder(state, shared, "Work", true)
	if err != nil || added.Label != "Work" || !added.Write || added.Path != shared {
		t.Fatalf("add: %v, %v", added, err)
	}
	if _, err := AddNodeFolder(state, shared, "Again", false); err == nil {
		t.Fatal("the same folder was shared twice")
	}
	listed, err := ListNodeFolders(state)
	if err != nil || len(listed) != 1 || listed[0] != added {
		t.Fatalf("list: %v, %v", listed, err)
	}
	if err := RemoveNodeFolder(state, added.ID); err != nil {
		t.Fatal(err)
	}
	if listed, _ := ListNodeFolders(state); len(listed) != 0 {
		t.Fatalf("the folder is still listed: %v", listed)
	}
	if err := RemoveNodeFolder(state, added.ID); err == nil {
		t.Fatal("a removed folder was removed again")
	}
}

func TestWindowsFolderThatTouchesTheStateIsRefused(t *testing.T) {
	state := windowsUserState(t)
	home := filepath.Dir(filepath.Dir(state.Path))
	junction := filepath.Join(home, "alias")
	if out, err := exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", junction, state.Path).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	for name, path := range map[string]string{"the state": state.Path, "above the state": home, "inside the state": filepath.Join(state.Path, "logs"), "a junction to the state": junction} {
		if _, err := AddNodeFolder(state, path, "x"+filepath.Base(path), true); err == nil {
			t.Errorf("%s was shared", name)
		}
	}
	if listed, _ := ListNodeFolders(state); len(listed) != 0 {
		t.Fatalf("the list holds %v", listed)
	}
}

func TestWindowsSessionServesSharedFolders(t *testing.T) {
	s := testWindowsSession(t)
	state := &NodeState{Path: filepath.Dir(s.dir), owner: s.policy.Owner}
	shared := sharedDirectory(t)
	if err := os.WriteFile(filepath.Join(shared, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	added, err := AddNodeFolder(state, shared, "Work", true)
	if err != nil {
		t.Fatal(err)
	}
	h := sessionHarness(t, s)
	conn := h.tunnel(1)
	client := nodefolders.NewClient(&http.Client{Transport: identified{h2Client(t, conn)}}, testAccount.User)
	ctx := context.Background()
	if folders, err := client.Folders(ctx); err != nil || len(folders) != 1 || folders[0].ID != added.ID || !folders[0].Write {
		t.Fatalf("folders: %v, %v", folders, err)
	}
	if got, err := client.Read(ctx, added.ID, "a.txt", 0, 10); err != nil || string(got.Data) != "hello" {
		t.Fatalf("read: %q, %v", got.Data, err)
	}
	if _, err := client.Upload(ctx, added.ID, "b.txt", false, bytes.NewReader([]byte("new")), 3); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(shared, "b.txt")); err != nil || string(got) != "new" {
		t.Fatalf("written: %q, %v", got, err)
	}
	if err := RemoveNodeFolder(state, added.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := client.List(ctx, added.ID, ""); !errors.Is(err, nodefolders.ErrFolderGone) {
		t.Fatalf("a removed folder: %v", err)
	}
}
