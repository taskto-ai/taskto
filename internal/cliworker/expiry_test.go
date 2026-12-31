//go:build unix

package cliworker_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

const testTranscript = "bbfca98b-2d6e-4126-9b12-f2be0cba921e"

func putExpiryFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func checkExpiryFixture(t *testing.T, path string, removed bool) {
	t.Helper()
	_, err := os.Lstat(path)
	if (removed && !errors.Is(err, os.ErrNotExist)) || (!removed && err != nil) {
		t.Errorf("expected %s removed=%t, stat error %v", path, removed, err)
	}
}

func TestExpiryTargetsOnlyTheMarkedCopyOnTheCurrentWorker(t *testing.T) {
	f := newFiles(t)
	r := serve(t, f.h)
	ctx := t.Context()
	a := acct(1)
	a.CopyKey = strings.Repeat("a", 32)
	x := cliworker.Expiry{CopyKey: a.CopyKey}
	if _, err := r.FilesPut(ctx, a, conv, cliworker.DefaultFileLimits(), nil, tarOf(t, map[string]string{"a.md": "private"})); err != nil {
		t.Fatal(err)
	}
	if got := f.collect(t, nil); len(got.files) != 1 || len(got.report.Skipped) != 0 {
		t.Fatalf("marker reached collection: %+v", got)
	}
	outside := filepath.Join(t.TempDir(), "document")
	unrelated := filepath.Join(filepath.Dir(f.files), "my-work.md")
	other := filepath.Join(f.h.home(2).Conversation(conv), "files", "a.md")
	for _, p := range []string{outside, unrelated, other} {
		putExpiryFixture(t, p, "keep")
	}
	if err := os.Symlink(outside, filepath.Join(f.files, "link")); err != nil {
		t.Fatal(err)
	}
	stale := acct(1)
	stale.Boot = strings.Repeat("c", 32)
	if err := r.Expire(ctx, stale, conv, x); err == nil {
		t.Fatal("stale boot accepted")
	}
	stale = acct(1)
	stale.User = 2
	if err := r.Expire(ctx, stale, conv, x); err == nil {
		t.Fatal("identity mismatch accepted")
	}
	if err := r.Expire(ctx, acct(1), conv, cliworker.Expiry{CopyKey: strings.Repeat("b", 32)}); err != nil {
		t.Fatal(err)
	}
	checkExpiryFixture(t, filepath.Join(f.files, "a.md"), false)
	for range 2 {
		if err := r.Expire(ctx, acct(1), conv, x); err != nil {
			t.Fatal(err)
		}
	}
	checkExpiryFixture(t, f.files, true)
	for _, p := range []string{outside, unrelated, other} {
		checkExpiryFixture(t, p, false)
	}
	putExpiryFixture(t, filepath.Join(f.files, "replacement"), "keep")
	if err := r.Expire(ctx, acct(1), conv, x); err != nil {
		t.Fatal(err)
	}
	checkExpiryFixture(t, filepath.Join(f.files, "replacement"), false)
}

func TestExpiryRequiresMatchingTranscriptMetadataAndRefusesLinks(t *testing.T) {
	h := newHarness(t, nil)
	d := h.home(1)
	ctx := t.Context()
	x := cliworker.Expiry{CLI: cliworker.Codex, Slot: "2", Session: testTranscript}
	config := d.ConfigOf(x.CLI, x.Slot)
	dir := filepath.Join(config, "sessions", "2026", "12", "15")
	name := "rollout-2026-12-15T02-03-04-" + x.Session + ".jsonl"
	target := filepath.Join(dir, name)
	body := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q}}`, x.Session, d.Conversation(conv))
	others := []string{
		filepath.Join(d.Config(cliworker.Codex), "sessions", "2026", "12", "15", name),
		filepath.Join(config, "auth.json"), filepath.Join(dir, "notes-"+x.Session+".jsonl"),
		filepath.Join(dir, strings.Replace(name, "bbfc", "aaaa", 1)),
	}
	for _, p := range others {
		putExpiryFixture(t, p, body)
	}
	for _, bad := range []string{strings.Replace(body, "bbfc", "aaaa", 1), strings.Replace(body, "c7", "c8", 1), "{}", "invalid", strings.Repeat(" ", 1<<20) + body} {
		putExpiryFixture(t, target, bad)
		if err := h.w.Expire(ctx, acct(1), conv, x); err != nil {
			t.Fatal(err)
		}
		checkExpiryFixture(t, target, false)
	}
	putExpiryFixture(t, target, strings.Replace(body, "c7", "c7-apart", 1))
	if err := h.w.Expire(ctx, acct(1), conv, x); err != nil {
		t.Fatal(err)
	}
	checkExpiryFixture(t, target, true)
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		if err := link(others[1], target); err != nil {
			t.Fatal(err)
		}
		if err := h.w.Expire(ctx, acct(1), conv, x); err != nil {
			t.Fatal(err)
		}
		checkExpiryFixture(t, target, false)
		checkExpiryFixture(t, others[1], false)
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
	}
	putExpiryFixture(t, target, body)
	for range 2 {
		if err := h.w.Expire(ctx, acct(1), conv, x); err != nil {
			t.Fatal(err)
		}
	}
	checkExpiryFixture(t, target, true)
	for _, p := range others {
		checkExpiryFixture(t, p, false)
	}
}

func TestExpiryWillNotFollowWorkOrConfigLinks(t *testing.T) {
	h := newHarness(t, nil)
	d := h.home(1)
	key := strings.Repeat("f", 32)
	root := t.TempDir()
	if err := os.MkdirAll(d.Root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"work", "config"} {
		if err := os.Symlink(root, filepath.Join(d.Root, name)); err != nil {
			t.Fatal(err)
		}
	}
	copyPath := filepath.Join(root, "c7", "files", ".taskto")
	putExpiryFixture(t, copyPath, key)
	transcript := filepath.Join(root, "claude", "projects", "somewhere", testTranscript+".jsonl")
	putExpiryFixture(t, transcript, fmt.Sprintf(`{"type":"user","cwd":%q,"sessionId":%q}`, d.Conversation(conv), testTranscript))
	for _, x := range []cliworker.Expiry{{CopyKey: key}, {CLI: cliworker.Claude, Session: testTranscript}, {CLI: cliworker.Claude, Session: "../../auth"}, {CLI: cliworker.Codex, Session: testTranscript, Slot: "../claude"}, {}} {
		if err := h.w.Expire(t.Context(), acct(1), conv, x); err == nil {
			t.Fatal("accepted unsafe expiry")
		}
	}
	checkExpiryFixture(t, copyPath, false)
	checkExpiryFixture(t, transcript, false)
}

func TestExpiryOnAPairedComputerChecksTheOwnerAndWaitsForIdle(t *testing.T) {
	f := newNodeFiles(t)
	ctx := t.Context()
	a := nacct(1)
	a.CopyKey = strings.Repeat("e", 32)
	x := cliworker.Expiry{CopyKey: a.CopyKey}
	if _, err := f.n.client.FilesPut(ctx, a, conv, cliworker.DefaultFileLimits(), nil, tarOf(t, map[string]string{"mine": "fixture"})); err != nil {
		t.Fatal(err)
	}
	if err := f.n.client.Expire(ctx, nacct(2), conv, x); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatalf("foreign owner accepted: %v", err)
	}
	for _, body := range []string{`{}`, `{"copy_key":"` + a.CopyKey + `","path":"files"}`, `{"copy_key":"` + a.CopyKey + `"} {}`, `{"copy_key":"` + a.CopyKey + `","copy_key":""}`} {
		if rec := f.n.do("POST", "/files/1/7/expire", "", strings.NewReader(body), a.Identity); rec.Code != 400 {
			t.Fatalf("bad request accepted: %d", rec.Code)
		}
	}
	startWaiting(t, f.n)
	if err := f.n.client.Expire(ctx, nacct(1), conv, x); !errors.Is(err, cliworker.ErrBusy) {
		t.Fatalf("active turn: %v", err)
	}
	checkExpiryFixture(t, filepath.Join(f.files, "mine"), false)
}

func TestExpiryRequiresAnExplicitAcknowledgement(t *testing.T) {
	for _, body := range []string{`{}`, `{"done":false}`, `{"done":true,"more":1}`, `{"done":true}{}`, `{"done":false,"done":true}`} {
		n := newFakeNode(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) })
		if err := n.remote.Expire(t.Context(), nacct(1), conv, cliworker.Expiry{CopyKey: strings.Repeat("a", 32)}); !errors.Is(err, cliworker.ErrBadReply) {
			t.Fatalf("reply %q: %v", body, err)
		}
	}
}

func TestFilesPutNeverTakesOverACopyItDidNotCreate(t *testing.T) {
	key := strings.Repeat("a", 32)
	otherKey := strings.Repeat("b", 32)
	for name, c := range map[string]struct {
		marker string
		adopt  bool
		moved  bool
		refuse bool
	}{
		"unmarked":                   {},
		"marked by another key":      {marker: otherKey},
		"adopted when unmarked":      {adopt: true},
		"marked by another and kept": {marker: otherKey, adopt: true, refuse: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFiles(t)
			r := serve(t, f.h)
			ctx := t.Context()
			a := acct(1)
			a.CopyKey = key
			a.CopyAdopt = c.adopt
			stale := filepath.Join(f.files, "stale.md")
			putExpiryFixture(t, stale, "keep")
			if c.marker != "" {
				putExpiryFixture(t, filepath.Join(f.files, ".taskto"), c.marker)
			}
			_, err := r.FilesPut(ctx, a, conv, cliworker.DefaultFileLimits(), nil, tarOf(t, map[string]string{"a.md": "new"}))
			if c.refuse {
				if !errors.Is(err, cliworker.ErrFilesForeign) {
					t.Fatalf("a folder of another conversation was taken over: %v", err)
				}
				checkExpiryFixture(t, stale, false)
				checkExpiryFixture(t, filepath.Join(f.files, "a.md"), true)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Expire(ctx, acct(1), conv, cliworker.Expiry{CopyKey: key}); err != nil {
				t.Fatal(err)
			}
			checkExpiryFixture(t, f.files, true)
			if c.adopt {
				checkExpiryFixture(t, stale, true)
				return
			}
			kept, err := filepath.Glob(filepath.Join(filepath.Dir(f.files), "files.unowned-*", "stale.md"))
			if err != nil || len(kept) != 1 {
				t.Fatalf("the folder that wasn't this conversation's was not set aside: %v %v", kept, err)
			}
			if b, err := os.ReadFile(kept[0]); err != nil || string(b) != "keep" {
				t.Fatalf("set-aside content: %q %v", b, err)
			}
		})
	}
}

func TestFilesPutNeverMakesAnEmptyFolderInPlaceOfOneThatIsGone(t *testing.T) {
	f := newFiles(t)
	r := serve(t, f.h)
	a := acct(1)
	a.CopyKey = strings.Repeat("a", 32)
	put := func(adopt bool) error {
		a.CopyAdopt = adopt
		_, err := r.FilesPut(t.Context(), a, conv, cliworker.DefaultFileLimits(), nil, tarOf(t, map[string]string{"a.md": "new"}))
		return err
	}
	if err := put(false); err != nil {
		t.Fatal(err)
	}
	if err := put(true); err != nil {
		t.Fatalf("a folder that is there was refused: %v", err)
	}
	if err := os.RemoveAll(f.files); err != nil {
		t.Fatal(err)
	}
	if err := put(true); !errors.Is(err, cliworker.ErrFilesMissing) {
		t.Fatalf("part of a folder that is gone was sent: %v", err)
	}
	checkExpiryFixture(t, f.files, true)
}

func TestFilesPutWithOneRemovalAndNoFileTakesOnlyThatFolder(t *testing.T) {
	f := newFiles(t)
	r := serve(t, f.h)
	a := acct(1)
	a.CopyKey = strings.Repeat("a", 32)
	if _, err := r.FilesPut(t.Context(), a, conv, cliworker.DefaultFileLimits(), nil, tarOf(t, map[string]string{"Team/a.md": "a", "Reports/plan.md": "plan"})); err != nil {
		t.Fatal(err)
	}
	a.CopyAdopt = true
	if _, err := r.FilesPut(t.Context(), a, conv, cliworker.DefaultFileLimits(), []string{"Reports"}, tarOf(t, nil)); err != nil {
		t.Fatal(err)
	}
	checkExpiryFixture(t, filepath.Join(f.files, "Reports"), true)
	checkExpiryFixture(t, filepath.Join(f.files, "Team", "a.md"), false)
}

func TestFilesPutStampsAFolderItCreatedAndKeepsItsOwnMarker(t *testing.T) {
	f := newFiles(t)
	r := serve(t, f.h)
	ctx := t.Context()
	a := acct(1)
	a.CopyKey = strings.Repeat("a", 32)
	for range 2 {
		if _, err := r.FilesPut(ctx, a, conv, cliworker.DefaultFileLimits(), nil, tarOf(t, map[string]string{"a.md": "new"})); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(f.files, ".taskto")); err != nil || string(b) != a.CopyKey {
		t.Fatalf("marker: %q %v", b, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(f.files), "files.unowned-*")); len(left) != 0 {
		t.Fatalf("a folder of this conversation was set aside: %v", left)
	}
}

func TestExpiryOnAPairedComputerNeverTakesOverAnUnmarkedFolder(t *testing.T) {
	f := newNodeFiles(t)
	ctx := t.Context()
	a := nacct(1)
	a.CopyKey = strings.Repeat("e", 32)
	stale := filepath.Join(f.files, "stale.md")
	putExpiryFixture(t, stale, "keep")
	if _, err := f.n.client.FilesPut(ctx, a, conv, cliworker.DefaultFileLimits(), nil, tarOf(t, map[string]string{"mine": "fixture"})); err != nil {
		t.Fatal(err)
	}
	if err := f.n.client.Expire(ctx, nacct(1), conv, cliworker.Expiry{CopyKey: a.CopyKey}); err != nil {
		t.Fatal(err)
	}
	kept, err := filepath.Glob(filepath.Join(filepath.Dir(f.files), "files.unowned-*", "stale.md"))
	if err != nil || len(kept) != 1 {
		t.Fatalf("the unmarked folder was not set aside: %v %v", kept, err)
	}
}

func TestExpiryContinuesPastUnsafeTranscriptsToTheGenuineOne(t *testing.T) {
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex} {
		t.Run(string(cli), func(t *testing.T) {
			h := newHarness(t, nil)
			d := h.home(1)
			x := cliworker.Expiry{CLI: cli, Slot: "2", Session: testTranscript}
			config := d.ConfigOf(cli, x.Slot)
			outside := filepath.Join(t.TempDir(), "document")
			putExpiryFixture(t, outside, "keep")
			var unsafe, genuine string
			var body string
			if cli == cliworker.Claude {
				name := x.Session + ".jsonl"
				body = fmt.Sprintf(`{"type":"user","cwd":%q,"sessionId":%q}`, d.Conversation(conv), x.Session)
				unsafe = filepath.Join(config, "projects", "a-project", name)
				genuine = filepath.Join(config, "projects", "c-project", name)
			} else {
				name := "rollout-2026-12-15T02-03-04-" + x.Session + ".jsonl"
				body = fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q}}`, x.Session, d.Conversation(conv))
				unsafe = filepath.Join(config, "sessions", "2026", "12", "14", name)
				genuine = filepath.Join(config, "sessions", "2026", "12", "15", name)
			}
			if err := os.MkdirAll(filepath.Dir(unsafe), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, unsafe); err != nil {
				t.Fatal(err)
			}
			putExpiryFixture(t, genuine, body)
			for range 2 {
				if err := h.w.Expire(t.Context(), acct(1), conv, x); err != nil {
					t.Fatal(err)
				}
			}
			checkExpiryFixture(t, genuine, true)
			checkExpiryFixture(t, outside, false)
			if _, err := os.Lstat(unsafe); err != nil {
				t.Fatalf("an unsafe entry was unlinked: %v", err)
			}
		})
	}
}
