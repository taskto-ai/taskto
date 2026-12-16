//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSupervisorEntry(t *testing.T) {
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		t.Skip("requires root-owned fixture")
	}
	dir, err := os.MkdirTemp("/", "taskto-supervisor-entry-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "metadata")
	if err := os.WriteFile(path, []byte(validSupervisorMetadata), 0600); err != nil {
		t.Fatal(err)
	}
	lifecycleErr := errors.New("lifecycle failure")
	policyErr := errors.New("policy failure")
	ctx := context.Background()
	root := func() int { return 0 }
	nonroot := func() int { return 1 }
	for _, tc := range []struct {
		name, path string
		uid, euid  func() int
		policy     error
		want       error
		called     bool
	}{
		{"valid", path, root, root, nil, lifecycleErr, true},
		{"real uid", path, nonroot, root, nil, nil, false},
		{"effective uid", path, root, nonroot, nil, nil, false},
		{"missing", path + ".missing", root, root, nil, nil, false},
		{"policy", path, root, root, policyErr, policyErr, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			err := supervisorEntryAt(ctx, tc.path, tc.uid, tc.euid, func() error { return tc.policy }, func(got context.Context, nuid, ngid, guid, ggid uint32, home string) error {
				called = true
				if got != ctx || nuid != 102 || ngid != 103 || guid != 100 || ggid != 101 || home != "/home/person" {
					t.Fatal("incorrect lifecycle arguments")
				}
				return lifecycleErr
			})
			if called != tc.called || err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("called=%v err=%v", called, err)
			}
		})
	}
	if err := os.Chmod(path, 0620); err != nil {
		t.Fatal(err)
	}
	err = supervisorEntryAt(ctx, path, root, root, func() error { t.Fatal("preflight called with untrusted metadata"); return nil }, func(context.Context, uint32, uint32, uint32, uint32, string) error {
		t.Fatal("lifecycle called with untrusted metadata")
		return nil
	})
	if err == nil {
		t.Fatal("accepted untrusted metadata")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	called := false
	err = supervisorEntryAt(ctx, path, root, root, func() error { t.Fatal("preflight called with invalid metadata"); return nil }, func(context.Context, uint32, uint32, uint32, uint32, string) error { called = true; return nil })
	if err == nil || called {
		t.Fatalf("invalid metadata: called=%v err=%v", called, err)
	}
}
