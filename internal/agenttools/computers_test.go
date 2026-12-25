package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodefolders"
)

const (
	computerIdentity = "0123456789abcdef0123456789abcdef"
	computerFolder   = "00000000000000b2"
	computerOther    = "00000000000000c3"
)

type computerSource struct{ folders []nodefolders.Folder }

func (s computerSource) Folders() ([]nodefolders.Folder, error) { return s.folders, nil }

func (computerSource) Guard() *nodefolders.Guard { return nil }

type computerRoundTrip struct{ h http.Handler }

func (c computerRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set(nodefolders.IdentityHeader, computerIdentity)
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

type computerProbe struct {
	client   *nodefolders.Client
	folders  []ComputerFolder
	asked    []string
	withdraw error
}

func (p *computerProbe) ComputerFolders(_ context.Context, user, workspace int64) ([]ComputerFolder, error) {
	if user != 5 || workspace != 3 {
		return nil, nil
	}
	return p.folders, nil
}

func (p *computerProbe) FolderAccess(_ context.Context, user, workspace, node int64, folder string, write bool) (*nodefolders.Client, error) {
	p.asked = append(p.asked, strings.Join([]string{strconv.FormatInt(user, 10), strconv.FormatInt(workspace, 10), strconv.FormatInt(node, 10), folder, map[bool]string{true: "write", false: "read"}[write]}, ":"))
	if p.withdraw != nil {
		return nil, p.withdraw
	}
	if user != 5 || workspace != 3 || node != 9 || folder != computerFolder {
		return nil, nodefolders.ErrWithdrawn
	}
	if write && !p.folders[0].Write {
		return nil, nodefolders.ErrReadOnly
	}
	return p.client, nil
}

func newComputerTools(t *testing.T, write bool) (*Service, *computerProbe, string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h, err := nodefolders.NewNodeHandler(computerSource{folders: []nodefolders.Folder{{ID: computerFolder, Label: "Projects", Path: dir, Write: write}}}, cliowner.Account{User: 5, Identity: computerIdentity})
	if err != nil {
		t.Fatal(err)
	}
	probe := &computerProbe{
		client:  nodefolders.NewClient(&http.Client{Transport: computerRoundTrip{h}}, 5),
		folders: []ComputerFolder{{Computer: 9, ComputerName: "laptop", Folder: computerFolder, Label: "Projects", Write: write, Online: true}},
	}
	return New(Options{Computers: probe, Policy: policytest.Allowing{}}), probe, dir
}

func callComputer(s *Service, user int64, name string, args any) (map[string]any, error) {
	body, _ := json.Marshal(args)
	out, err := s.Call(context.Background(), Caller{Workspace: 3, User: user, OnComputer: true, Computer: 9}, name, body)
	if err != nil {
		return nil, err
	}
	var got map[string]any
	return got, json.Unmarshal(out, &got)
}

func refusedWith(err error, status int) bool {
	var r *Refusal
	return errors.As(err, &r) && r.Status == status
}

func TestTheComputerToolsListReadAndWriteInsideASharedFolder(t *testing.T) {
	s, _, dir := newComputerTools(t, true)
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := callComputer(s, 5, "list_computer_folders", map[string]any{})
	folders, _ := got["folders"].([]any)
	if err != nil || len(folders) != 1 || folders[0].(map[string]any)["folder"] != computerFolder || folders[0].(map[string]any)["computer"] != float64(9) {
		t.Fatalf("folders %v, %v", got, err)
	}
	target := map[string]any{"computer": 9, "folder": computerFolder}
	got, err = callComputer(s, 5, "list_computer_files", map[string]any{"computer": 9, "folder": computerFolder, "path": "src"})
	entries, _ := got["entries"].([]any)
	if err != nil || len(entries) != 1 || entries[0].(map[string]any)["name"] != "main.go" || strings.Contains(toJSON(got), dir) {
		t.Fatalf("files %v, %v", got, err)
	}
	got, err = callComputer(s, 5, "read_computer_file", map[string]any{"computer": 9, "folder": computerFolder, "path": "src/main.go"})
	if err != nil || got["content"] != "package main\n" || got["size"] != float64(13) || got["next_offset"] != nil {
		t.Fatalf("read %v, %v", got, err)
	}
	got, err = callComputer(s, 5, "write_computer_file", map[string]any{"computer": target["computer"], "folder": computerFolder, "path": "notes/plan.md", "content": "# plan\n"})
	if err != nil || got["path"] != "notes/plan.md" || got["size"] != float64(7) {
		t.Fatalf("write %v, %v", got, err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "notes", "plan.md")); string(data) != "# plan\n" {
		t.Fatalf("the file holds %q", data)
	}
	if _, err := callComputer(s, 5, "write_computer_file", map[string]any{"computer": 9, "folder": computerFolder, "path": "notes/plan.md", "content": "again"}); !refusedWith(err, http.StatusConflict) {
		t.Fatalf("a write over a file without overwrite: %v", err)
	}
	if _, err := callComputer(s, 5, "write_computer_file", map[string]any{"computer": 9, "folder": computerFolder, "path": "notes/plan.md", "content": "again", "overwrite": true}); err != nil {
		t.Fatal(err)
	}
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestALongFileIsReadInPiecesAtCharacterBoundaries(t *testing.T) {
	s, _, dir := newComputerTools(t, false)
	text := strings.Repeat("é", 20000)
	if err := os.WriteFile(filepath.Join(dir, "long.txt"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	var read string
	offset := float64(0)
	for range 5 {
		got, err := callComputer(s, 5, "read_computer_file", map[string]any{"computer": 9, "folder": computerFolder, "path": "long.txt", "offset": offset})
		if err != nil {
			t.Fatal(err)
		}
		read += got["content"].(string)
		next, more := got["next_offset"].(float64)
		if !more {
			break
		}
		offset = next
	}
	if read != text {
		t.Fatalf("the pieces make %d bytes of %d", len(read), len(text))
	}
	if err := os.WriteFile(filepath.Join(dir, "bin"), []byte{0, 1, 2, 0xff, 0xfe}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := callComputer(s, 5, "read_computer_file", map[string]any{"computer": 9, "folder": computerFolder, "path": "bin"}); !refusedWith(err, http.StatusBadRequest) {
		t.Fatalf("a binary file: %v", err)
	}
}

func TestAPathOutsideTheSharedFolderIsRefusedByEveryComputerTool(t *testing.T) {
	s, _, dir := newComputerTools(t, true)
	outside := filepath.Join(filepath.Dir(dir), "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		t.Skip("links need privileges here")
	}
	for _, path := range []string{"../outside.txt", "/etc/passwd", outside, "a/../../outside.txt", "link.txt"} {
		for _, call := range []struct {
			tool string
			args map[string]any
		}{
			{"list_computer_files", map[string]any{"path": path}},
			{"read_computer_file", map[string]any{"path": path}},
			{"write_computer_file", map[string]any{"path": path, "content": "x", "overwrite": true}},
		} {
			call.args["computer"], call.args["folder"] = 9, computerFolder
			if _, err := callComputer(s, 5, call.tool, call.args); err == nil {
				t.Errorf("%s of %q was accepted", call.tool, path)
			}
		}
	}
	if data, _ := os.ReadFile(outside); string(data) != "secret" {
		t.Fatalf("a file outside the folder changed: %q", data)
	}
}

func TestTheComputerToolsNeverReachAFolderThatIsNotTheCallers(t *testing.T) {
	s, probe, _ := newComputerTools(t, true)
	for name, args := range map[string]map[string]any{
		"another computer": {"computer": 10, "folder": computerFolder},
		"another folder":   {"computer": 9, "folder": computerOther},
		"a bad folder id":  {"computer": 9, "folder": "../x"},
		"no computer":      {"folder": computerFolder},
	} {
		for _, tool := range []string{"list_computer_files", "read_computer_file", "write_computer_file"} {
			a := map[string]any{"path": "a.txt", "content": "x"}
			for k, v := range args {
				a[k] = v
			}
			_, err := callComputer(s, 5, tool, a)
			writeElsewhere := tool == "write_computer_file" && (name == "another computer" || name == "no computer")
			refused := refusedWith(err, http.StatusNotFound) || refusedWith(err, http.StatusBadRequest) || (writeElsewhere && refusedWith(err, http.StatusForbidden))
			if !refused {
				t.Errorf("%s, %s: %v", name, tool, err)
			}
		}
	}
	if _, err := callComputer(s, 6, "list_computer_files", map[string]any{"computer": 9, "folder": computerFolder}); !refusedWith(err, http.StatusNotFound) {
		t.Fatalf("another person: %v", err)
	}
	got, err := callComputer(s, 6, "list_computer_folders", map[string]any{})
	if err != nil || len(got["folders"].([]any)) != 0 {
		t.Fatalf("another person's list %v, %v", got, err)
	}
	probe.withdraw = nodefolders.ErrWithdrawn
	if _, err := callComputer(s, 5, "read_computer_file", map[string]any{"computer": 9, "folder": computerFolder, "path": "a.txt"}); !refusedWith(err, http.StatusNotFound) {
		t.Fatalf("a folder that was withdrawn: %v", err)
	}
}

func TestAWriteToAFolderSharedReadOnlyIsRefusedBeforeTheComputerIsAsked(t *testing.T) {
	s, probe, dir := newComputerTools(t, false)
	if _, err := callComputer(s, 5, "write_computer_file", map[string]any{"computer": 9, "folder": computerFolder, "path": "a.txt", "content": "x"}); !refusedWith(err, http.StatusForbidden) {
		t.Fatalf("write: %v", err)
	}
	if len(probe.asked) != 1 || !strings.HasSuffix(probe.asked[0], ":write") {
		t.Fatalf("the access asked for %v", probe.asked)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); err == nil {
		t.Fatal("the write went through")
	}
	if _, err := callComputer(s, 5, "list_computer_files", map[string]any{"computer": 9, "folder": computerFolder}); err != nil {
		t.Fatalf("a read-only folder is listed: %v", err)
	}
}

func TestTheComputerToolsNeedPairedComputers(t *testing.T) {
	off := New(Options{Policy: policytest.Allowing{}})
	target := map[string]any{"computer": 9, "folder": computerFolder}
	for tool, args := range map[string]map[string]any{
		"list_computer_folders": {},
		"list_computer_files":   target,
		"read_computer_file":    {"computer": 9, "folder": computerFolder, "path": "a"},
		"write_computer_file":   {"computer": 9, "folder": computerFolder, "path": "a", "content": "x"},
	} {
		if _, err := callComputer(off, 5, tool, args); !refusedWith(err, http.StatusConflict) {
			t.Errorf("%s with paired computers off: %v", tool, err)
		}
	}
}

func TestWritingToAComputerNeedsTheOwnersApprovalWhereItIsAsked(t *testing.T) {
	var seen int
	for _, d := range Definitions() {
		switch d.Name {
		case "list_computer_folders", "list_computer_files", "read_computer_file":
			if !d.ReadOnly {
				t.Errorf("%s is not read-only", d.Name)
			}
			seen++
		case "write_computer_file":
			if d.ReadOnly {
				t.Error("write_computer_file is read-only, so no approval would be asked")
			}
			seen++
		}
	}
	if seen != 4 {
		t.Fatalf("found %d of the computer tools", seen)
	}
	if def, ok := ComputerTool("write_computer_file"); !ok || def.ReadOnly {
		t.Fatalf("a computer's turn is offered %+v, %v", def, ok)
	}
}

func TestTheWriteToAComputerIsOnlyOfferedWhereTheOwnerIsAsked(t *testing.T) {
	for _, d := range Definitions() {
		switch d.Name {
		case "write_computer_file":
			if !d.ComputerOnly || !d.OnComputers() {
				t.Errorf("write_computer_file is %+v", d)
			}
			for _, browser := range []bool{false, true} {
				for _, tokens := range []bool{false, true} {
					if d.Offered(browser, tokens) {
						t.Errorf("write_computer_file is offered with browser %v and tokens %v", browser, tokens)
					}
				}
			}
		case "list_computer_folders", "list_computer_files", "read_computer_file":
			if d.ComputerOnly || !d.Offered(true, false) {
				t.Errorf("%s is %+v", d.Name, d)
			}
		}
	}
}

func TestAWriteToAComputerOutsideAComputersTurnIsRefusedAndRunsNothing(t *testing.T) {
	s, probe, dir := newComputerTools(t, true)
	body, _ := json.Marshal(map[string]any{"computer": 9, "folder": computerFolder, "path": "a.txt", "content": "x"})
	for name, c := range map[string]Caller{
		"the built-in agent": {Workspace: 3, User: 5, Conversation: 11},
		"an access token":    {Workspace: 3, User: 5, Token: "tt_token"},
	} {
		if _, err := s.Call(context.Background(), c, "write_computer_file", body); !refusedWith(err, http.StatusForbidden) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(probe.asked) != 0 {
		t.Fatalf("the computer was asked for %v", probe.asked)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); err == nil {
		t.Fatal("the write went through")
	}
}

func TestAWriteGoesOnlyToTheComputerTheConversationRunsOn(t *testing.T) {
	s, probe, dir := newComputerTools(t, true)
	body, _ := json.Marshal(map[string]any{"computer": 9, "folder": computerFolder, "path": "elsewhere.txt", "content": "x"})
	for name, caller := range map[string]Caller{
		"another computer": {Workspace: 3, User: 5, OnComputer: true, Computer: 10},
		"no computer":      {Workspace: 3, User: 5, OnComputer: true},
	} {
		if _, err := s.Call(context.Background(), caller, "write_computer_file", body); !refusedWith(err, http.StatusForbidden) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(probe.asked) != 0 {
		t.Fatalf("a refused write still asked for the folder: %v", probe.asked)
	}
	if _, err := os.Stat(filepath.Join(dir, "elsewhere.txt")); err == nil {
		t.Fatal("a write on another computer's turn landed")
	}
	if _, err := s.Call(context.Background(), Caller{Workspace: 3, User: 5, OnComputer: true, Computer: 10}, "read_computer_file", mustJSON(map[string]any{"computer": 9, "folder": computerFolder, "path": "elsewhere.txt"})); refusedWith(err, http.StatusForbidden) {
		t.Fatalf("a read of another computer's folder is refused as a write is: %v", err)
	}
}

func mustJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func TestAForeignUploadAreaIsToldToTheAgentAndNothingIsWritten(t *testing.T) {
	s, _, dir := newComputerTools(t, true)
	if err := os.MkdirAll(filepath.Join(dir, nodefolders.ReservedDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, nodefolders.ReservedDir, "mine.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := callComputer(s, 5, "write_computer_file", map[string]any{"computer": 9, "folder": computerFolder, "path": "a.txt", "content": "x"}); !refusedWith(err, http.StatusConflict) {
		t.Fatalf("a write beside a foreign upload area: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, nodefolders.ReservedDir, "mine.txt")); string(data) != "mine" {
		t.Fatalf("the owner's file holds %q", data)
	}
}

func TestAPausedComputerIsNamedToTheAgent(t *testing.T) {
	for refusal, code := range map[error]apierr.Code{nodefolders.ErrPaused: apierr.CodeNodePaused, nodefolders.ErrUnsafeAccount: apierr.CodeNodeAccountUnsafe} {
		var r *Refusal
		if err := computerRefusal(refusal); !errors.As(err, &r) || r.Status != http.StatusConflict || r.Code != code {
			t.Fatalf("%v", err)
		}
	}
}
