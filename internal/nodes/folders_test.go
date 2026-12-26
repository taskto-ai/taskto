package nodes

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodefolders"
)

type folderList struct {
	mu      sync.Mutex
	folders []nodefolders.Folder
	calls   int
	hook    func(call int)
}

func (l *folderList) Folders() ([]nodefolders.Folder, error) {
	l.mu.Lock()
	l.calls++
	call, hook := l.calls, l.hook
	out := append([]nodefolders.Folder(nil), l.folders...)
	l.mu.Unlock()
	if hook != nil {
		hook(call)
	}
	return out, nil
}

func (l *folderList) pauseAt(call int) (reached <-chan struct{}, release func()) {
	arrived, hold := make(chan struct{}), make(chan struct{})
	l.mu.Lock()
	l.calls = 0
	l.hook = func(n int) {
		if n == call {
			close(arrived)
			<-hold
		}
	}
	l.mu.Unlock()
	return arrived, func() { close(hold) }
}

func (l *folderList) Guard() *nodefolders.Guard { return nil }

func (l *folderList) set(folders ...nodefolders.Folder) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.folders = folders
}

const (
	readWriteFolder = "00000000000000b2"
	readOnlyFolder  = "00000000000000a1"
)

func joinFolderTunnel(t *testing.T, s *Service, d *sql.DB, user, node int64, source nodefolders.Source) *Reservation {
	t.Helper()
	identity := userIdentity(t, d, user)
	h, err := nodefolders.NewNodeHandler(source, cliowner.Account{User: user, Identity: identity})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/folders/", h)
	return joinTunnel(t, s, d, user, node, mux)
}

func joinTunnel(t *testing.T, s *Service, d *sql.DB, user, node int64, handler http.Handler) *Reservation {
	t.Helper()
	identity := userIdentity(t, d, user)
	gate, nodeSide := tcpPair(t)
	go func() { _ = serveNodeLink(nodeSide, handler) }()
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{Protocols: protocols, DialContext: func(context.Context, string, string) (net.Conn, error) { return gate, nil }}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, err := transport.NewClientConn(ctx, "http", "node:80")
	if err != nil {
		t.Fatal(err)
	}
	res, _, err := s.reg.ReserveFor(node, user, identity, s.reg.Current(node))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Join(gate) || !res.SetClient(client) {
		t.Fatal("the reservation refused the tunnel")
	}
	return res
}

type sharing struct {
	*fixture
	node   int64
	shared string
	list   *folderList
}

func newSharing(t *testing.T) *sharing {
	t.Helper()
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	if w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), `{"password":"`+testPassword+`","workspaces":[1]}`, 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("confirm: %d", w.Code)
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(base, "shared")
	readOnly := filepath.Join(base, "readonly")
	for _, dir := range []string{shared, readOnly} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	list := &folderList{}
	list.set(
		nodefolders.Folder{ID: readWriteFolder, Label: "Projects", Path: shared, Write: true},
		nodefolders.Folder{ID: readOnlyFolder, Label: "Reference", Path: readOnly},
	)
	return &sharing{fixture: f, node: n.NodeID, shared: shared, list: list}
}

func (s *sharing) online(user int64) {
	s.t.Helper()
	joinFolderTunnel(s.t, s.s, s.raw, user, s.node, s.list)
}

func (s *sharing) path(suffix string) string {
	return fmt.Sprintf("/api/me/nodes/%d/folders%s", s.node, suffix)
}

func (s *sharing) share(user int, folder, password string) int {
	return s.shareAs(user, folder, folder == readWriteFolder, password).Code
}

func (s *sharing) shareAs(user int, folder string, write bool, password string) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"folder":%q,"write":%t,"password":%q}`, folder, write, password)
	return s.request("POST", s.path(""), body, user, "192.0.2.1:1")
}

func (s *sharing) rows() int { return s.count(`SELECT count(*) FROM node_folders`) }

func (s *sharing) events(action string) int {
	return s.count(`SELECT count(*) FROM audit_events WHERE action=?`, action)
}

func (s *sharing) listed(user int) NodeFolders {
	s.t.Helper()
	w := s.request("GET", s.path(""), "", user, "192.0.2.1:1")
	if w.Code != 200 {
		s.t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	var out NodeFolders
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		s.t.Fatal(err)
	}
	return out
}

func TestAFolderTheComputerOffersIsSharedOnlyWithThePasswordAndAuditedOnce(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	list := s.listed(1)
	if !list.Online || len(list.Folders) != 2 || list.Folders[0].State != FolderOffered || list.Folders[0].ID != readWriteFolder || !list.Folders[0].Write {
		t.Fatalf("offered %+v", list)
	}
	for _, password := range []string{"", "wrong"} {
		if code := s.share(1, readWriteFolder, password); code != 400 && code != 403 {
			t.Errorf("password %q: %d", password, code)
		}
	}
	if s.rows() != 0 || s.events("node_folder_shared") != 0 {
		t.Fatal("a refused share left a row or an audit event")
	}
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	if s.rows() != 1 || s.events("node_folder_shared") != 1 {
		t.Fatalf("rows %d, events %d", s.rows(), s.events("node_folder_shared"))
	}
	var details string
	if err := s.raw.QueryRow(`SELECT details FROM audit_events WHERE action='node_folder_shared'`).Scan(&details); err != nil || strings.Contains(details, "Projects") || strings.Contains(details, readWriteFolder) || !strings.Contains(details, `"writable":true`) {
		t.Fatalf("details %q, %v", details, err)
	}
	list = s.listed(1)
	if list.Folders[0].State != FolderShared || !list.Folders[0].Write || list.Folders[1].State != FolderOffered {
		t.Fatalf("shared %+v", list)
	}
	if code := s.share(1, readOnlyFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	if list = s.listed(1); list.Folders[1].State != FolderShared || list.Folders[1].Write {
		t.Fatalf("read-only %+v", list)
	}
}

func TestAFolderTheComputerDoesNotOfferCannotBeShared(t *testing.T) {
	s := newSharing(t)
	if code := s.share(1, readWriteFolder, testPassword); code != 409 {
		t.Fatalf("a computer that is off: %d", code)
	}
	s.online(1)
	for _, folder := range []string{"0000000000000099", "../x", "", "ABCDEFABCDEFABCD"} {
		if code := s.share(1, folder, testPassword); code != 404 {
			t.Errorf("folder %q: %d", folder, code)
		}
	}
	if s.rows() != 0 || s.events("node_folder_shared") != 0 {
		t.Fatal("a refused share left a row or an audit event")
	}
	if w := s.request("POST", s.path(""), `{"folder":"`+readWriteFolder+`","password":"`+testPassword+`","path":"/etc"}`, 1, "192.0.2.1:1"); w.Code != 400 {
		t.Fatalf("a body with a path: %d", w.Code)
	}
}

func TestAnotherPersonCannotListShareOrUnshareMyFolders(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	if w := s.request("GET", s.path(""), "", 2, "192.0.2.1:1"); w.Code != 404 {
		t.Fatalf("list: %d", w.Code)
	}
	if code := s.share(2, readOnlyFolder, testPassword); code != 404 {
		t.Fatalf("share: %d", code)
	}
	if w := s.request("DELETE", s.path("/"+readWriteFolder), "", 2, "192.0.2.1:1"); w.Code != 404 {
		t.Fatalf("unshare: %d", w.Code)
	}
	if w := s.request("GET", s.path(""), "", 0, "192.0.2.1:1"); w.Code != 401 {
		t.Fatalf("no session: %d", w.Code)
	}
	if s.rows() != 1 || s.events("node_folder_shared") != 1 || s.events("node_folder_unshared") != 0 {
		t.Fatal("another person changed the sharing")
	}
}

func TestUnsharingAFolderIsAuditedAndTheAgentIsRefusedAtOnce(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	client, err := s.s.FolderAccess(t.Context(), 1, 1, s.node, readWriteFolder, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.List(t.Context(), readWriteFolder, ""); err != nil {
		t.Fatal(err)
	}
	if w := s.request("DELETE", s.path("/"+readWriteFolder), "", 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("unshare: %d", w.Code)
	}
	if s.rows() != 0 || s.events("node_folder_unshared") != 1 {
		t.Fatalf("rows %d, events %d", s.rows(), s.events("node_folder_unshared"))
	}
	if _, err := client.List(t.Context(), readWriteFolder, ""); !errors.Is(err, nodefolders.ErrWithdrawn) {
		t.Fatalf("a client made before the removal: %v", err)
	}
	if _, err := s.s.FolderAccess(t.Context(), 1, 1, s.node, readWriteFolder, false); !errors.Is(err, nodefolders.ErrWithdrawn) {
		t.Fatalf("a new client: %v", err)
	}
	if w := s.request("DELETE", s.path("/"+readWriteFolder), "", 1, "192.0.2.1:1"); w.Code != 404 {
		t.Fatalf("unshare again: %d", w.Code)
	}
	if s.events("node_folder_unshared") != 1 {
		t.Fatal("a refused removal was audited")
	}
}

func TestTheAgentReadsAndWritesOnlyWhatTheOwnerSharedAndAllowed(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if err := os.WriteFile(filepath.Join(s.shared, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.s.FolderAccess(t.Context(), 1, 1, s.node, readWriteFolder, false); !errors.Is(err, nodefolders.ErrWithdrawn) {
		t.Fatalf("a folder that was only offered: %v", err)
	}
	for _, folder := range []string{readWriteFolder, readOnlyFolder} {
		if code := s.share(1, folder, testPassword); code != 204 {
			t.Fatalf("share: %d", code)
		}
	}
	rw, err := s.s.FolderAccess(t.Context(), 1, 1, s.node, readWriteFolder, true)
	if err != nil {
		t.Fatal(err)
	}
	if part, err := rw.Read(t.Context(), readWriteFolder, "a.txt", 0, 100); err != nil || string(part.Data) != "hello" {
		t.Fatalf("read %v, %v", part, err)
	}
	if _, err := rw.Upload(t.Context(), readWriteFolder, "b/new.txt", false, bytes.NewReader([]byte("new")), 3); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(s.shared, "b", "new.txt")); string(got) != "new" {
		t.Fatalf("the file holds %q", got)
	}
	if _, err := s.s.FolderAccess(t.Context(), 1, 1, s.node, readOnlyFolder, true); !errors.Is(err, nodefolders.ErrReadOnly) {
		t.Fatalf("a write to a folder shared read-only: %v", err)
	}
	mustExec(t, s.raw, `UPDATE node_folders SET writable=0 WHERE folder_id=?`, readWriteFolder)
	if _, err := rw.Upload(t.Context(), readWriteFolder, "c.txt", false, bytes.NewReader([]byte("c")), 1); !errors.Is(err, nodefolders.ErrWithdrawn) {
		t.Fatalf("a write after the owner took writing away: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.shared, "c.txt")); err == nil {
		t.Fatal("the write went through")
	}
}

func TestTheAgentNeverReachesAnotherPersonsComputerOrAnotherWorkspace(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	if _, err := s.s.FolderAccess(t.Context(), 2, 1, s.node, readWriteFolder, false); !errors.Is(err, nodefolders.ErrWithdrawn) {
		t.Fatalf("another person: %v", err)
	}
	if _, err := s.s.FolderAccess(t.Context(), 1, 2, s.node, readWriteFolder, false); !errors.Is(err, nodefolders.ErrWithdrawn) {
		t.Fatalf("a workspace the computer doesn't serve: %v", err)
	}
	if _, err := s.s.FolderAccess(t.Context(), 1, 1, s.node+1, readWriteFolder, false); !errors.Is(err, nodefolders.ErrWithdrawn) {
		t.Fatalf("another computer: %v", err)
	}
	if got, err := s.s.ComputerFolders(t.Context(), 2, 1); err != nil || len(got) != 0 {
		t.Fatalf("another person's list %v, %v", got, err)
	}
	if got, err := s.s.ComputerFolders(t.Context(), 1, 2); err != nil || len(got) != 0 {
		t.Fatalf("another workspace's list %v, %v", got, err)
	}
	got, err := s.s.ComputerFolders(t.Context(), 1, 1)
	if err != nil || len(got) != 1 || got[0].Folder != readWriteFolder || got[0].Computer != s.node || !got[0].Online || !got[0].Write || got[0].ComputerName == "" {
		t.Fatalf("the list %+v, %v", got, err)
	}
}

func TestAFolderTheComputerRemovedIsRefusedAndShownAsMissing(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	client, err := s.s.FolderAccess(t.Context(), 1, 1, s.node, readWriteFolder, false)
	if err != nil {
		t.Fatal(err)
	}
	s.list.set(nodefolders.Folder{ID: readOnlyFolder, Label: "Reference", Path: filepath.Join(filepath.Dir(s.shared), "readonly")})
	if _, err := client.List(t.Context(), readWriteFolder, ""); !errors.Is(err, nodefolders.ErrFolderGone) {
		t.Fatalf("a folder the computer no longer has: %v", err)
	}
	list := s.listed(1)
	if len(list.Folders) != 2 || list.Folders[0].State != FolderMissing || list.Folders[1].State != FolderOffered {
		t.Fatalf("listed %+v", list)
	}
}

func TestARemovedComputerLosesItsSharedFolders(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	if w := s.request("DELETE", fmt.Sprintf("/api/me/nodes/%d", s.node), "", 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("remove: %d", w.Code)
	}
	if s.rows() != 0 {
		t.Fatal("a removed computer kept its folders")
	}
	if _, err := s.s.FolderAccess(t.Context(), 1, 1, s.node, readWriteFolder, false); !errors.Is(err, nodefolders.ErrWithdrawn) {
		t.Fatalf("access after the removal: %v", err)
	}
}

func TestFolderRoutesAreSessionOnlyAndCSRFGuarded(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	for _, tc := range []struct{ method, path, body string }{
		{"POST", s.path(""), `{"folder":"` + readWriteFolder + `","password":"` + testPassword + `"}`},
		{"DELETE", s.path("/" + readWriteFolder), ""},
	} {
		w := s.request(tc.method, tc.path, tc.body, 1, "192.0.2.1:1", "Authorization", "Bearer ttp_anything")
		if w.Code == 204 || w.Code == 200 {
			t.Errorf("%s with a bearer token: %d", tc.method, w.Code)
		}
	}
	if s.rows() != 0 {
		t.Fatal("a bearer request shared a folder")
	}
}

func TestAFolderIsSharedOnlyInTheModeThePersonConfirmed(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if w := s.shareAs(1, readWriteFolder, false, testPassword); w.Code != 409 || !strings.Contains(w.Body.String(), "node_folder_changed") {
		t.Fatalf("a folder shown read-only that is read-write now: %d %s", w.Code, w.Body)
	}
	if w := s.shareAs(1, readOnlyFolder, true, testPassword); w.Code != 409 || !strings.Contains(w.Body.String(), "node_folder_changed") {
		t.Fatalf("a folder shown read-write that is read-only now: %d %s", w.Code, w.Body)
	}
	body := fmt.Sprintf(`{"folder":%q,"password":%q}`, readWriteFolder, testPassword)
	if w := s.request("POST", s.path(""), body, 1, "192.0.2.1:1"); w.Code != 400 {
		t.Fatalf("a share that says nothing of the mode: %d %s", w.Code, w.Body)
	}
	if s.rows() != 0 || s.events("node_folder_shared") != 0 {
		t.Fatal("a refused share left a row or an audit event")
	}
	if w := s.shareAs(1, readWriteFolder, true, testPassword); w.Code != 204 {
		t.Fatalf("the confirmed mode: %d %s", w.Code, w.Body)
	}
}

func TestTakingAwayTheLastWorkspaceGrantDropsTheSharedFolders(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	mustExec(t, s.raw, `INSERT INTO node_workspaces(node_id,user_id,workspace_id) VALUES(?,1,3)`, s.node)
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	mustExec(t, s.raw, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=3`, s.node)
	if s.rows() != 1 {
		t.Fatalf("a folder was dropped while a workspace was still served: %d rows", s.rows())
	}
	mustExec(t, s.raw, `DELETE FROM node_workspaces WHERE node_id=?`, s.node)
	if s.rows() != 0 {
		t.Fatalf("the last grant went and %d shared folders stayed", s.rows())
	}
	mustExec(t, s.raw, `INSERT INTO node_workspaces(node_id,user_id,workspace_id) VALUES(?,1,1)`, s.node)
	if s.rows() != 0 {
		t.Fatal("a restored grant brought the shares back")
	}
	if _, err := s.s.FolderAccess(t.Context(), 1, 1, s.node, readWriteFolder, false); !errors.Is(err, nodefolders.ErrWithdrawn) {
		t.Fatalf("access after the grant came back: %v", err)
	}
}

func (s *sharing) pausedWrite(path string) (done <-chan error, release func(), reached <-chan struct{}) {
	s.t.Helper()
	client, err := s.s.FolderAccess(s.t.Context(), 1, 1, s.node, readWriteFolder, true)
	if err != nil {
		s.t.Fatal(err)
	}
	reached, release = s.list.pauseAt(3)
	out := make(chan error, 1)
	go func() {
		_, err := client.Upload(s.t.Context(), readWriteFolder, path, false, bytes.NewReader([]byte("held")), 4)
		out <- err
	}()
	return out, release, reached
}

func TestUnsharingBetweenTheFinishAndTheCommitPublishesNothing(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	done, release, reached := s.pausedWrite("held.txt")
	<-reached
	if w := s.request("DELETE", s.path("/"+readWriteFolder), "", 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("unshare: %d", w.Code)
	}
	release()
	if err := <-done; !errors.Is(err, nodefolders.ErrWithdrawn) {
		t.Fatalf("a write whose share was removed meanwhile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.shared, "held.txt")); err == nil {
		t.Fatal("the file was published after the share was removed")
	}
}

func TestAFolderSharedAgainDuringAWriteDoesNotTakeTheOldWritePublished(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	done, release, reached := s.pausedWrite("again.txt")
	<-reached
	if w := s.request("DELETE", s.path("/"+readWriteFolder), "", 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("unshare: %d", w.Code)
	}
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share again: %d", code)
	}
	release()
	if err := <-done; !errors.Is(err, nodefolders.ErrWithdrawn) {
		t.Fatalf("a write begun under the old share: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.shared, "again.txt")); err == nil {
		t.Fatal("the old write was published under the new share")
	}
	fresh, err := s.s.FolderAccess(t.Context(), 1, 1, s.node, readWriteFolder, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.Upload(t.Context(), readWriteFolder, "again.txt", false, bytes.NewReader([]byte("held")), 4); err != nil {
		t.Fatalf("a write under the new share: %v", err)
	}
}

func TestUnsharingWaitsForAWriteThatIsBeingPublished(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	client, err := s.s.FolderAccess(t.Context(), 1, 1, s.node, readWriteFolder, true)
	if err != nil {
		t.Fatal(err)
	}
	reached, release := s.list.pauseAt(4)
	written := make(chan error, 1)
	go func() {
		_, err := client.Upload(t.Context(), readWriteFolder, "landing.txt", false, bytes.NewReader([]byte("held")), 4)
		written <- err
	}()
	<-reached
	unshared := make(chan error, 1)
	go func() { unshared <- s.s.Unshare(t.Context(), 1, s.node, readWriteFolder) }()
	select {
	case err := <-unshared:
		t.Fatalf("the unshare answered while a write was being published: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	if err := <-written; err != nil {
		t.Fatalf("the write that was already being published: %v", err)
	}
	if err := <-unshared; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.shared, "landing.txt")); err != nil {
		t.Fatalf("the file that was being published is not there: %v", err)
	}
	if _, err := client.Upload(t.Context(), readWriteFolder, "after.txt", false, bytes.NewReader([]byte("late")), 4); !errors.Is(err, nodefolders.ErrWithdrawn) {
		t.Fatalf("a write after the unshare answered: %v", err)
	}
}

func TestAWriteTheComputerStallsBeforePublishingIsCalledOffAndNeverLandsAfterTheUnshare(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	client, err := s.s.FolderAccess(t.Context(), 1, 1, s.node, readWriteFolder, true)
	if err != nil {
		t.Fatal(err)
	}
	reached, release := s.list.pauseAt(4)
	ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
	defer cancel()
	written := make(chan error, 1)
	go func() {
		_, err := client.Upload(ctx, readWriteFolder, "stalled.txt", false, bytes.NewReader([]byte("held")), 4)
		written <- err
	}()
	<-reached
	if err := <-written; err == nil {
		t.Fatal("a write the computer never answered was reported as done")
	}
	unshared := make(chan error, 1)
	go func() { unshared <- s.s.Unshare(t.Context(), 1, s.node, readWriteFolder) }()
	select {
	case err := <-unshared:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the unshare never answered")
	}
	release()
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(s.shared, "stalled.txt")); err == nil {
		t.Fatal("a stalled write was published after the unshare answered")
	}
}

func TestACommitIsCalledOffEvenWhenItsShareWasWithdrawnMeanwhile(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	client, err := s.s.FolderAccess(t.Context(), 1, 1, s.node, readWriteFolder, true)
	if err != nil {
		t.Fatal(err)
	}
	reached, release := s.list.pauseAt(4)
	ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
	defer cancel()
	written := make(chan error, 1)
	go func() {
		_, err := client.Upload(ctx, readWriteFolder, "withdrawn.txt", false, bytes.NewReader([]byte("held")), 4)
		written <- err
	}()
	<-reached
	mustExec(t, s.raw, `DELETE FROM node_workspaces WHERE node_id=?`, s.node)
	if err := <-written; err == nil {
		t.Fatal("a write the computer never answered was reported as done")
	}
	release()
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(s.shared, "withdrawn.txt")); err == nil {
		t.Fatal("a write published after its share was withdrawn")
	}
}

func TestSwitchingTheWorkspaceAComputerServesInOneSaveKeepsItsSharedFolders(t *testing.T) {
	s := newSharing(t)
	s.online(1)
	if code := s.share(1, readWriteFolder, testPassword); code != 204 {
		t.Fatalf("share: %d", code)
	}
	if w := s.put(1, s.node, s.withPassword(3)); w.Code != 204 {
		t.Fatalf("switch the grant from one workspace to another: %d %s", w.Code, w.Body)
	}
	if got := grants(t, s.s.db, s.node); len(got) != 1 || got[0] != 3 {
		t.Fatalf("grants %v", got)
	}
	if s.rows() != 1 {
		t.Fatalf("a switch of workspace dropped the shared folders: %d rows", s.rows())
	}
	if w := s.put(1, s.node, s.withPassword()); w.Code != 204 {
		t.Fatalf("take every grant away: %d %s", w.Code, w.Body)
	}
	if s.rows() != 0 {
		t.Fatalf("every grant went and %d shared folders stayed", s.rows())
	}
}
