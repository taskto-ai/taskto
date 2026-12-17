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
}

func (l *folderList) Folders() ([]nodefolders.Folder, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]nodefolders.Folder(nil), l.folders...), nil
}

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
	gate, nodeSide := tcpPair(t)
	go func() { _ = serveNodeLink(nodeSide, mux) }()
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
	base := t.TempDir()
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
	body := fmt.Sprintf(`{"folder":%q,"password":%q}`, folder, password)
	return s.request("POST", s.path(""), body, user, "192.0.2.1:1").Code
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
