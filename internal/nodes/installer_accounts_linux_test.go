package nodes

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallerAccounts(t *testing.T) {
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		t.Skip("requires isolated root fixture")
	}
	dir, err := os.MkdirTemp("/", "taskto-accounts-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	home := filepath.Join(dir, "home")
	if err = os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Chown(home, 102, 103); err != nil {
		t.Fatal(err)
	}
	passwd := filepath.Join(dir, "passwd")
	metadata := filepath.Join(dir, "supervisor.json")
	good := fmt.Sprintf("person:x:102:103::%s:/bin/sh\ntaskto-node:x:100:101::/nonexistent:/bin/false\n", home)
	write := func(s string) {
		t.Helper()
		if e := os.WriteFile(passwd, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(good)
	for range 2 {
		if err = provisionInstallerAccountsAt("person", passwd, metadata); err != nil {
			t.Fatal(err)
		}
	}
	got, err := readSupervisorMetadataAt(metadata)
	if err != nil || got != (supervisorMetadata{100, 101, 102, 103, home}) {
		t.Fatalf("metadata: %+v %v", got, err)
	}
	cases := []struct{ name, records string }{
		{"missing", good}, {"102", good}, {"root", "root:x:0:0::/root:/bin/sh\n" + good},
		{"person", strings.Replace(good, "taskto-node:", "other:", 1)},
		{"person", strings.Replace(good, "102:103", "100:103", 1)},
		{"person", strings.Replace(good, "102:103", "102:101", 1)},
		{"person", strings.Replace(good, "102:103", "0:103", 1)},
		{"person", good + fmt.Sprintf("alias:x:102:104::%s:/bin/sh\n", home)},
		{"person", good + "person:x:200:201::/tmp:/bin/sh\n"},
		{"person", strings.Replace(good, home, "/missing", 1)},
	}
	for i, tc := range cases {
		write(tc.records)
		destination := filepath.Join(dir, fmt.Sprintf("invalid-%d.json", i))
		if e := provisionInstallerAccountsAt(tc.name, passwd, destination); e == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	write(strings.Replace(good, "100:101", "105:101", 1))
	if e := provisionInstallerAccountsAt("person", passwd, metadata); e == nil {
		t.Error("accepted conflicting metadata")
	}
	write(good)
	if err = os.Chmod(passwd, 0666); err != nil {
		t.Fatal(err)
	}
	if e := provisionInstallerAccountsAt("person", passwd, filepath.Join(dir, "writable.json")); e == nil {
		t.Error("accepted writable accounts")
	}
}
