package nodes

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestSetupInstaller(t *testing.T) {
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		t.Skip("requires isolated root fixture")
	}
	base, err := os.MkdirTemp("/", "taskto-setup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	home := filepath.Join(base, "home")
	if err = os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Chown(home, 1236, 1237); err != nil {
		t.Fatal(err)
	}
	passwd := filepath.Join(base, "passwd")
	records := fmt.Sprintf("person:x:1236:1237::%s:/bin/sh\ntaskto-node:x:1234:1235::/nonexistent:/bin/false\n", home)
	if err = os.WriteFile(passwd, []byte(records), 0600); err != nil {
		t.Fatal(err)
	}
	metadata := filepath.Join(base, "etc", "node", "supervisor.json")
	gate := filepath.Join(base, "var", "node-gate")
	if err = setupInstallerAt("missing", passwd, metadata, gate); err == nil {
		t.Fatal("missing account accepted")
	}
	if _, err = os.Stat(filepath.Dir(metadata)); !os.IsNotExist(err) {
		t.Fatal("invalid selection wrote directories")
	}
	if err = os.MkdirAll(filepath.Dir(gate), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(home, gate); err != nil {
		t.Fatal(err)
	}
	if err = setupInstallerAt("person", passwd, metadata, gate); err == nil {
		t.Fatal("symlink accepted")
	}
	if err = os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = setupInstallerAt("person", passwd, metadata, gate); err != nil {
			t.Fatal(err)
		}
	}
	witness := filepath.Join(filepath.Dir(metadata), filepath.Base(accountWitnessPath))
	if _, err = verifyInstalledAccountsAt(metadata, witness, passwd); err != nil {
		t.Fatalf("a valid account after a real setup cannot start: %v", err)
	}
	var st unix.Stat_t
	if err = unix.Stat(gate, &st); err != nil || st.Uid != 1234 || st.Gid != 1235 || st.Mode&07777 != 0700 {
		t.Fatalf("gate state: %+v %v", st, err)
	}
	if err = os.WriteFile(passwd, []byte(fmt.Sprintf("person:x:1238:1237::%s:/bin/sh\ntaskto-node:x:1234:1235::/nonexistent:/bin/false\n", home)), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chown(home, 1238, 1237); err != nil {
		t.Fatal(err)
	}
	if err = setupInstallerAt("person", passwd, metadata, gate); err == nil {
		t.Fatal("conflicting metadata accepted")
	}
}
