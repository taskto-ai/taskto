//go:build linux

package cliworker_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

func TestIsolationFilesNeverReachAnotherUsersHome(t *testing.T) {
	h := newIsolated(t)
	h.introduce(t, 1, 2)
	ctx := context.Background()
	lim := cliworker.DefaultFileLimits()

	if _, err := h.w.FilesPut(ctx, acct(1), conv, lim, nil, tarOf(t, map[string]string{"mine.md": "user one's file"})); err != nil {
		t.Fatal(err)
	}
	oneFiles := filepath.Join(h.home(1).Conversation(conv), "files")
	login := filepath.Join(h.home(1).Config(cliworker.Claude), ".credentials.json")
	if err := os.WriteFile(login, []byte("user one's login"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(login, h.uid(1), h.uid(1)); err != nil {
		t.Fatal(err)
	}

	if _, err := h.w.FilesPut(ctx, acct(2), conv, lim, nil, tarOf(t, map[string]string{"own.md": "user two's file"})); err != nil {
		t.Fatal(err)
	}
	twoFiles := filepath.Join(h.home(2).Conversation(conv), "files")
	for _, p := range []string{oneFiles, filepath.Join(oneFiles, "mine.md"), twoFiles, filepath.Join(twoFiles, "own.md")} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		owner := h.uid(1)
		if p == twoFiles || p == filepath.Join(twoFiles, "own.md") {
			owner = h.uid(2)
		}
		if st := info.Sys().(*syscall.Stat_t); int(st.Uid) != owner {
			t.Errorf("%s is owned by %d, not by %d", p, st.Uid, owner)
		}
	}
	if info, _ := os.Stat(twoFiles); info.Mode().Perm() != 0o700 {
		t.Errorf("the folder's mode is %v", info.Mode().Perm())
	}

	for name, target := range map[string]string{"login": login, "home": h.home(1).Root} {
		if err := os.Symlink(target, filepath.Join(twoFiles, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(oneFiles, "mine.md"), filepath.Join(twoFiles, "hard")); err != nil {
		t.Fatalf("planting a hard link: %v", err)
	}

	var buf bytes.Buffer
	if err := h.w.FilesCollect(ctx, acct(2), conv, lim, nil, &buf); err != nil {
		t.Fatal(err)
	}
	collected, report, err := readCollected(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if len(collected) != 1 || collected["own.md"] != "user two's file" {
		t.Fatalf("user two's collect returned %v", collected)
	}
	reasons := map[string]cliworker.SkipReason{}
	for _, s := range report.Skipped {
		reasons[s.Path] = s.Reason
	}
	if reasons["login"] != cliworker.SkipLink || reasons["home"] != cliworker.SkipLink || reasons["hard"] != cliworker.SkipHardLinked {
		t.Fatalf("skipped = %+v", report.Skipped)
	}

	if _, err := h.w.FilesPut(ctx, acct(2), conv, lim, nil, tarOf(t, map[string]string{"home/pwn.md": "x", "login": "x"})); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(h.home(1).Root, "pwn.md")); err == nil {
		t.Fatal("user two's put wrote into user one's home")
	}
	if b, _ := os.ReadFile(login); string(b) != "user one's login" {
		t.Fatalf("user one's login was written: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(oneFiles, "mine.md")); string(b) != "user one's file" {
		t.Fatalf("user one's file was written: %q", b)
	}
}

func TestIsolationExpiryWorksWithTraverseOnlyAccessToTheHomesRoot(t *testing.T) {
	h := newIsolated(t)
	h.introduce(t, 1, 2)
	a := acct(1)
	a.CopyKey = cliworker.IdentityForTest(42)
	for _, owner := range []int64{1, 2} {
		user := acct(owner)
		user.CopyKey = a.CopyKey
		if _, err := h.w.FilesPut(t.Context(), user, conv, cliworker.DefaultFileLimits(), nil, tarOf(t, map[string]string{"a.md": "fixture"})); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.w.Expire(t.Context(), a, conv, cliworker.Expiry{CopyKey: a.CopyKey}); err != nil {
		t.Fatal(err)
	}
	checkExpiryFixture(t, filepath.Join(h.home(1).Conversation(conv), "files"), true)
	checkExpiryFixture(t, filepath.Join(h.home(2).Conversation(conv), "files", "a.md"), false)
}
