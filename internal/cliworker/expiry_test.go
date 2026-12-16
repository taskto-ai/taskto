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
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		if err := link(others[1], target); err != nil {
			t.Fatal(err)
		}
		if err := h.w.Expire(ctx, acct(1), conv, x); err == nil {
			t.Fatal("accepted link")
		}
		checkExpiryFixture(t, target, false)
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
