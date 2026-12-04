package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

type witnessFixture struct {
	dir, home, passwd, metadata, witness, good string
}

func newWitnessFixture(t *testing.T) *witnessFixture {
	t.Helper()
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		t.Skip("requires isolated root fixture")
	}
	dir, err := os.MkdirTemp("/", "taskto-witness-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &witnessFixture{dir: dir, home: filepath.Join(dir, "home"), passwd: filepath.Join(dir, "passwd"), metadata: filepath.Join(dir, "supervisor.json"), witness: filepath.Join(dir, "accounts.json")}
	f.makeHome(t)
	f.good = fmt.Sprintf("person:x:102:103::%s:/bin/sh\ntaskto-node:x:100:101::/nonexistent:/bin/false\n", f.home)
	f.write(t, f.good)
	if err := provisionInstallerAccountsAt("person", f.passwd, f.metadata); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *witnessFixture) makeHome(t *testing.T) {
	t.Helper()
	if err := os.Mkdir(f.home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(f.home, 102, 103); err != nil {
		t.Fatal(err)
	}
}

func (f *witnessFixture) write(t *testing.T, records string) {
	t.Helper()
	if err := os.WriteFile(f.passwd, []byte(records), 0600); err != nil {
		t.Fatal(err)
	}
}

func (f *witnessFixture) verify() error {
	_, err := verifyInstalledAccountsAt(f.metadata, f.witness, f.passwd)
	return err
}

func TestAnInstalledAccountThatIsNotTheOneInstalledIsRefused(t *testing.T) {
	f := newWitnessFixture(t)
	if err := f.verify(); err != nil {
		t.Fatalf("the accounts as installed: %v", err)
	}
	for name, records := range map[string]string{
		"the person's login has other ids":   strings.Replace(f.good, "102:103", "104:103", 1),
		"the person's login has another gid": strings.Replace(f.good, "102:103", "102:104", 1),
		"the person's home moved":            strings.Replace(f.good, f.home, f.dir, 1),
		"the person's login is gone":         strings.Replace(f.good, "person:", "other:", 1),
		"the gate account has other ids":     strings.Replace(f.good, "100:101", "105:101", 1),
		"the gate account has another gid":   strings.Replace(f.good, "100:101", "100:106", 1),
		"the gate account is gone":           strings.Replace(f.good, "taskto-node:", "other-node:", 1),
	} {
		t.Run(name, func(t *testing.T) {
			f.write(t, records)
			defer f.write(t, f.good)
			if err := f.verify(); !errors.Is(err, errAccountReplaced) {
				t.Fatalf("%v", err)
			}
		})
	}
	f.write(t, f.good)
	if err := f.verify(); err != nil {
		t.Fatalf("the accounts as installed, again: %v", err)
	}
}

func TestAPersonsHomeThatWasMadeAgainIsNotTheSameAccount(t *testing.T) {
	f := newWitnessFixture(t)
	if err := os.Remove(f.home); err != nil {
		t.Fatal(err)
	}
	f.makeHome(t)
	if err := f.verify(); !errors.Is(err, errAccountReplaced) {
		t.Fatalf("a home made again at the same ids and path: %v", err)
	}
}

func TestOnlyTheHomesInodeAndBirthTimeTellAHomeFromAnother(t *testing.T) {
	f := newWitnessFixture(t)
	real := statxHome
	t.Cleanup(func() { statxHome = real })
	changed := func(edit func(st *unix.Statx_t)) {
		statxHome = func(fd int, path string, flags, mask int, st *unix.Statx_t) error {
			err := real(fd, path, flags, mask, st)
			edit(st)
			return err
		}
	}
	changed(func(st *unix.Statx_t) { st.Dev_major++; st.Dev_minor += 3 })
	if err := f.verify(); err != nil {
		t.Fatalf("a home whose device number alone changed (a remount): %v", err)
	}
	for name, edit := range map[string]func(st *unix.Statx_t){
		"another inode":            func(st *unix.Statx_t) { st.Ino++ },
		"another birth second":     func(st *unix.Statx_t) { st.Btime.Sec++ },
		"another birth nanosecond": func(st *unix.Statx_t) { st.Btime.Nsec++ },
	} {
		t.Run(name, func(t *testing.T) {
			changed(func(st *unix.Statx_t) { st.Dev_minor += 3; edit(st) })
			if err := f.verify(); !errors.Is(err, errAccountReplaced) {
				t.Fatalf("%v", err)
			}
		})
	}
}

func TestADirectoryWithTheSameInodeAndBirthTimeInAnotherSubvolumeIsNotTheSameHome(t *testing.T) {
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		t.Skip("requires isolated root fixture")
	}
	dir, err := os.MkdirTemp("/", "taskto-subvolume-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	real := subvolumeOfHome
	t.Cleanup(func() { subvolumeOfHome = real })
	subvolume := uint64(5)
	subvolumeOfHome = func(int) (uint64, error) { return subvolume, nil }
	f := &witnessFixture{dir: dir, home: filepath.Join(dir, "home"), passwd: filepath.Join(dir, "passwd"), metadata: filepath.Join(dir, "supervisor.json"), witness: filepath.Join(dir, "accounts.json")}
	f.makeHome(t)
	f.good = fmt.Sprintf("person:x:102:103::%s:/bin/sh\ntaskto-node:x:100:101::/nonexistent:/bin/false\n", f.home)
	f.write(t, f.good)
	if err := provisionInstallerAccountsAt("person", f.passwd, f.metadata); err != nil {
		t.Fatal(err)
	}
	if err := f.verify(); err != nil {
		t.Fatalf("the home in its own subvolume: %v", err)
	}
	subvolume = 6
	if err := f.verify(); !errors.Is(err, errAccountReplaced) {
		t.Fatalf("the same inode and birth time in another subvolume: %v", err)
	}
	subvolume = 5
	subvolumeOfHome = func(int) (uint64, error) { return 0, errors.New("unreadable") }
	if err := f.verify(); !errors.Is(err, errAccountReplaced) {
		t.Fatalf("a subvolume that cannot be read: %v", err)
	}
}

func TestAnAccountKeptWithItsHomeAndItsRecordsIsTheSameAccount(t *testing.T) {
	f := newWitnessFixture(t)
	f.write(t, strings.Replace(f.good, "/bin/sh", "/bin/zsh", 1))
	if err := f.verify(); err != nil {
		t.Fatalf("a changed shell is not a replacement: %v", err)
	}
}

func TestTheWitnessFilesAreStrictAndMustBeThere(t *testing.T) {
	f := newWitnessFixture(t)
	good, err := os.ReadFile(f.witness)
	if err != nil {
		t.Fatal(err)
	}
	text := string(good)
	for name, content := range map[string]string{
		"empty":         "",
		"a space":       strings.Replace(text, ":", ": ", 1),
		"an extra key":  strings.Replace(text, "{", `{"extra":1,`, 1),
		"a missing key": strings.Replace(text, `"home_ino"`, `"x"`, 1),
		"zero inode":    strings.Replace(text, fmt.Sprintf(`"home_ino":%d`, mustWitness(t, f).HomeIno), `"home_ino":0`, 1),
		"gate login":    strings.Replace(text, `"person"`, `"taskto-node"`, 1),
		"two objects":   text + text,
		"trailing text": text + "x",
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(f.witness, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			if err := f.verify(); !errors.Is(err, errAccountReplaced) {
				t.Fatalf("%v", err)
			}
		})
	}
	if err := os.Remove(f.witness); err != nil {
		t.Fatal(err)
	}
	if err := f.verify(); !errors.Is(err, errAccountReplaced) {
		t.Fatalf("an installation with no witness: %v", err)
	}
}

func mustWitness(t *testing.T, f *witnessFixture) accountWitness {
	t.Helper()
	data, err := os.ReadFile(f.witness)
	if err != nil {
		t.Fatal(err)
	}
	w, err := decodeAccountWitness(data)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestAnInstallWithoutABirthTimeIsRefusedAndWritesNothing(t *testing.T) {
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		t.Skip("requires isolated root fixture")
	}
	f := newWitnessFixture(t)
	real := statxHome
	t.Cleanup(func() { statxHome = real })
	statxHome = func(fd int, path string, flags, mask int, st *unix.Statx_t) error {
		err := real(fd, path, flags, mask, st)
		st.Mask &^= unix.STATX_BTIME
		return err
	}
	other := filepath.Join(f.dir, "second")
	if err := os.Mkdir(other, 0755); err != nil {
		t.Fatal(err)
	}
	if err := provisionInstallerAccountsAt("person", f.passwd, filepath.Join(other, "supervisor.json")); !errors.Is(err, errNoBirthTime) {
		t.Fatalf("%v", err)
	}
	if entries, _ := os.ReadDir(other); len(entries) != 0 {
		t.Fatalf("a refused install wrote %d files", len(entries))
	}
	if err := f.verify(); !errors.Is(err, errAccountReplaced) {
		t.Fatalf("a launch on a filesystem that stopped reporting the birth time: %v", err)
	}
	setupBase := filepath.Join(f.dir, "setup")
	setupMetadata := filepath.Join(setupBase, "etc", "node", "supervisor.json")
	setupGate := filepath.Join(setupBase, "var", "node-gate")
	if err := setupInstallerAt("person", f.passwd, setupMetadata, setupGate); !errors.Is(err, errNoBirthTime) {
		t.Fatalf("a setup on a filesystem with no birth time: %v", err)
	}
	if _, err := os.Lstat(setupBase); !os.IsNotExist(err) {
		t.Fatalf("a refused setup wrote state: %v", err)
	}
}

func TestEveryLifecycleIsVerifiedBeforeAnythingStarts(t *testing.T) {
	launch := supervisorMetadata{GateUID: 100, GateGID: 101, NodeUID: 102, NodeGID: 103, NodeHome: "/home/person"}
	replaced := false
	var starts int
	errVerify := errors.New("verification failed")
	run := verifiedLifecycle(func() (supervisorMetadata, error) {
		if replaced {
			return launch, errVerify
		}
		return launch, nil
	}, 100, 101, 102, 103, "/home/person", func(context.Context) error { starts++; return nil })
	if err := run(t.Context()); err != nil || starts != 1 {
		t.Fatalf("the first lifecycle: %v, %d starts", err, starts)
	}
	replaced = true
	if err := run(t.Context()); !errors.Is(err, errVerify) || starts != 1 {
		t.Fatalf("a lifecycle after a replacement: %v, %d starts", err, starts)
	}
	replaced = false
	for name, ids := range map[string][5]any{
		"another node uid": {uint32(100), uint32(101), uint32(1), uint32(103), "/home/person"},
		"another node gid": {uint32(100), uint32(101), uint32(102), uint32(1), "/home/person"},
		"another gate uid": {uint32(1), uint32(101), uint32(102), uint32(103), "/home/person"},
		"another gate gid": {uint32(100), uint32(1), uint32(102), uint32(103), "/home/person"},
		"another home":     {uint32(100), uint32(101), uint32(102), uint32(103), "/home/other"},
	} {
		starts = 0
		mismatched := verifiedLifecycle(func() (supervisorMetadata, error) { return launch, nil }, ids[0].(uint32), ids[1].(uint32), ids[2].(uint32), ids[3].(uint32), ids[4].(string), func(context.Context) error { starts++; return nil })
		if err := mismatched(t.Context()); err == nil || starts != 0 {
			t.Errorf("%s: %v, %d starts", name, err, starts)
		}
	}
}

func TestTheDecoderRefusesWhatIsNotAWitnessOnItsOwn(t *testing.T) {
	valid := accountWitness{NodeLogin: "person", HomeIno: 8, BirthSec: 9, BirthNsec: 10}
	encode := func(w accountWitness) []byte {
		data, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if _, err := decodeAccountWitness(encode(valid)); err != nil {
		t.Fatalf("a valid witness: %v", err)
	}
	for name, mutate := range map[string]func(*accountWitness){
		"zero inode":       func(w *accountWitness) { w.HomeIno = 0 },
		"the gate's login": func(w *accountWitness) { w.NodeLogin = installerGateAccount },
		"zero birth time":  func(w *accountWitness) { w.BirthSec = 0 },
		"negative birth":   func(w *accountWitness) { w.BirthSec = -1 },
		"empty login":      func(w *accountWitness) { w.NodeLogin = "" },
		"numeric login":    func(w *accountWitness) { w.NodeLogin = "1000" },
		"login with space": func(w *accountWitness) { w.NodeLogin = "a b" },
	} {
		t.Run(name, func(t *testing.T) {
			w := valid
			mutate(&w)
			if _, err := decodeAccountWitness(encode(w)); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}
