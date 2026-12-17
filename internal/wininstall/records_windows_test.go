package wininstall

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) (Records, Person) {
	t.Helper()
	sid, err := winsec.UserSID(windows.GetCurrentProcessToken())
	must(t, err)
	dir, err := os.Open(t.TempDir())
	must(t, err)
	defer dir.Close()
	var path [32768]uint16
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(dir.Fd()), &path[0], uint32(len(path)), 0)
	must(t, err)
	root := strings.TrimPrefix(windows.UTF16ToString(path[:n]), `\\?\`)
	policy := winsec.Private{Owner: sid}
	must(t, policy.EnsureDir(root+`\profile`))
	witness, err := winsec.Profile(root+`\profile`, sid)
	if err != nil {
		t.Fatal("read profile identity", err)
	}
	return Records{dir: root + `\records`, policy: policy}, Person{"S-1-5-21-1-2-3-1001", witness}
}

func TestRecoveryByCommentThenOnlyBySID(t *testing.T) {
	r, p := fixture(t)
	intent, err := r.Begin()
	must(t, err)
	if _, err := r.Begin(); !errors.Is(err, ErrConflict) {
		t.Fatal("claimed an existing install", err)
	}
	account := Account{"S-1-5-21-1-2-3-1002", "foreign"}
	if err := r.Record(account, p); !errors.Is(err, ErrConflict) {
		t.Fatal("claimed foreign account", err)
	}
	account.Comment = intent.ID
	after, accounts, err := r.Read()
	must(t, err)
	if !after.Owns(account) || accounts != (Accounts{}) {
		t.Fatal("lost the intent")
	}
	must(t, r.Record(account, p))
	account.Comment = ""
	must(t, r.Record(account, p))
	after, accounts, err = r.Read()
	must(t, err)
	if !after.Owns(account) || after.Phase != "recorded" || accounts.Person != p {
		t.Fatal("lost recorded owner")
	}
	replaced := Account{"S-1-5-21-1-2-3-1003", intent.ID}
	if after.Owns(replaced) || r.Record(replaced, p) == nil || r.Complete(replaced, p) == nil {
		t.Fatal("account with copied comment took ownership")
	}
	if r.Complete(account, p) == nil {
		t.Fatal("finished before gate preparation")
	}
	must(t, r.prepared(account, p))
	must(t, r.Complete(account, p))
	after, accounts, err = r.Read()
	must(t, err)
	if after.Phase != "done" || !after.Owns(account) || accounts.GateSID != account.SID {
		t.Fatal("incomplete")
	}
	if _, err := r.Begin(); !errors.Is(err, ErrConflict) {
		t.Fatal("second install", err)
	}
}

func TestProfileReplacementAndInterruptedRecord(t *testing.T) {
	r, p := fixture(t)
	i, err := r.Begin()
	must(t, err)
	account := Account{"S-1-5-21-1-2-3-1002", i.ID}
	i.GateSID = account.SID
	i.Phase = "recorded"
	must(t, r.save(intentFile, i, true))
	must(t, r.Record(account, p))
	must(t, r.prepared(account, p))
	must(t, os.Rename(p.Profile.Path, p.Profile.Path+".old"))
	must(t, r.policy.EnsureDir(p.Profile.Path))
	w, err := winsec.Profile(p.Profile.Path, r.policy.Owner)
	must(t, err)
	if p.Profile.File == w.File {
		t.Fatal("file identity was reused")
	}
	changed := p
	changed.Profile = w
	if r.Record(account, changed) == nil || r.Complete(account, changed) == nil {
		t.Fatal("new profile at same path")
	}
	changed = p
	changed.SID = account.SID
	if r.Complete(account, changed) == nil {
		t.Fatal("same gate and user")
	}
	if err := os.Symlink(p.Profile.Path, p.Profile.Path+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err := winsec.Profile(p.Profile.Path+".link", r.policy.Owner); err == nil {
		t.Fatal("linked profile")
	}
}

func TestRecordCorruption(t *testing.T) {
	r, _ := fixture(t)
	i, err := r.Begin()
	must(t, err)
	for _, bad := range []string{"{}", "null", strings.Repeat("x", recordLimit+1), `{"ID":"` + i.ID + `","ID":"` + i.ID + `","Name":"taskto-node","Phase":"account","GateSID":""}`} {
		must(t, r.policy.Replace(r.dir, intentFile, []byte(bad)))
		if _, _, err := r.Read(); !errors.Is(err, ErrState) {
			t.Fatal("corrupt intent", err)
		}
	}
	i.Phase = "done"
	i.GateSID = "S-1-5-21-1-2-3-1002"
	must(t, r.save(intentFile, i, true))
	if _, _, err := r.Read(); !errors.Is(err, ErrState) {
		t.Fatal("missing accounts", err)
	}
}

func TestRedirectedTerminalDoesNotRun(t *testing.T) {
	old := windows.Stdin
	windows.Stdin = windows.InvalidHandle
	defer func() { windows.Stdin = old }()
	if err := Exclusive(func() error { t.Fatal("ran without terminal"); return nil }); !errors.Is(err, ErrAdmin) {
		t.Fatal(err)
	}
}

func TestFreshInstallCreatesParentOnlyAtBegin(t *testing.T) {
	f, _ := fixture(t)
	root := filepath.Dir(f.dir)
	r, err := machineAt(root, f.policy.Owner)
	must(t, err)
	intent, _, err := r.Read()
	must(t, err)
	if _, err := os.Stat(r.parent); !errors.Is(err, os.ErrNotExist) || intent != (Intent{}) {
		t.Fatal("preflight changed the machine", err)
	}
	first, err := r.Begin()
	must(t, err)
	must(t, winsec.CheckOwnedDir(r.parent, f.policy.Owner))
	must(t, f.policy.CheckDir(r.dir))
	again, err := machineAt(root, f.policy.Owner)
	must(t, err)
	loaded, _, err := again.Read()
	must(t, err)
	if loaded != first {
		t.Fatal("lost installation intent")
	}
}

func TestInstallDoesNotAdoptRedirectedParent(t *testing.T) {
	f, _ := fixture(t)
	root := filepath.Dir(f.dir)
	r, err := machineAt(root, f.policy.Owner)
	must(t, err)
	must(t, os.Symlink(filepath.Join(root, "profile"), r.parent))
	if _, err := r.Begin(); !errors.Is(err, ErrState) {
		t.Fatal("accepted redirected parent", err)
	}
	if _, err := machineAt(root, f.policy.Owner); !errors.Is(err, ErrState) {
		t.Fatal("preflight accepted redirected parent", err)
	}
}

func TestTheRecordsDirectoryGoesOnlyWhenNothingElseIsInIt(t *testing.T) {
	r, _ := fixture(t)
	must(t, r.removeDir())
	must(t, r.policy.EnsureDir(r.dir))
	must(t, r.policy.WriteNew(r.dir, "foreign.txt", []byte("not ours")))
	if err := r.removeDir(); !errors.Is(err, ErrConflict) {
		t.Fatal("removed a directory with a foreign file", err)
	}
	must(t, r.policy.Remove(r.dir, "foreign.txt"))
	must(t, r.removeDir())
	if _, err := os.Stat(r.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("kept an empty directory", err)
	}
	must(t, r.removeDir())
}
