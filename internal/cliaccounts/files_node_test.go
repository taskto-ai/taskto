//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/knowledge"
)

func (n *realNode) filesDir(t *testing.T, conversation int64) string {
	t.Helper()
	pairing, err := os.ReadFile(filepath.Join(n.state, "pairing-id"))
	if err != nil {
		t.Fatal(err)
	}
	work, err := filepath.EvalSymlinks(n.work)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(work, string(pairing), "c"+strconv.FormatInt(conversation, 10), "files")
}

func TestATurnOnAComputerPreparesAndFinishesItsFilesThere(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	ff := newFakeFiles()
	ff.prepare = clifiles.Prepared{Available: true}
	e.svc.SetFiles(ff)
	conv := e.conversation(e.owner)
	events := e.turn(conv, turnBody{Turn: "f1", CLI: "claude", Model: "default", Prompt: "hello"})
	if d := done(events); !strings.Contains(d.Text, "files/ in your working directory") {
		t.Fatalf("the CLI's prompt = %q", d.Text)
	}
	turns := ff.turns()
	if len(turns) != 1 || turns[0].Node != n.id || turns[0].User != e.owner.id || turns[0].Conversation != conv {
		t.Fatalf("prepared for %+v, the computer is %d", turns, n.id)
	}
	if turn := <-ff.finished; turn.Conversation != conv {
		t.Fatalf("finished %+v", turn)
	}
}

func TestATurnOnTheServerIsPreparedOnTheServer(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	ff := newFakeFiles()
	ff.prepare = clifiles.Prepared{Available: true}
	e.svc.SetFiles(ff)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "f2", CLI: "claude", Model: "default", Prompt: "hello"})
	if turns := ff.turns(); len(turns) != 1 || turns[0].Node != 0 {
		t.Fatalf("prepared for %+v", turns)
	}
}

func TestTheComputerOfTheFilesIsTheOwnersAndOnlyWhileItIsReachable(t *testing.T) {
	e := newTurnEnv(t)
	mine := e.realNode(e.owner.id, clitest.Scenario{})
	theirs := e.realNode(e.other.id, clitest.Scenario{})
	places := e.svc.NodeFiles()
	ctx := context.Background()
	w, acct, err := places.Node(ctx, e.owner.id, e.ws, mine.id)
	if err != nil || w == nil || acct.User != e.owner.id || acct.Identity != e.identity(e.owner.id) {
		t.Fatalf("my computer: %v %+v %v", w, acct, err)
	}
	if _, _, err := places.Node(ctx, e.owner.id, e.ws, theirs.id); !errors.Is(err, clifiles.ErrNodeGone) {
		t.Fatalf("another person's computer: %v", err)
	}
	if _, _, err := places.Node(ctx, e.other.id, e.ws, mine.id); !errors.Is(err, clifiles.ErrNodeGone) {
		t.Fatalf("my computer asked for by another person: %v", err)
	}
	if _, _, err := places.Node(ctx, e.owner.id, e.ws, mine.id+100); !errors.Is(err, clifiles.ErrNodeGone) {
		t.Fatalf("a computer that doesn't exist: %v", err)
	}
	e.link().drop(mine.id)
	if _, _, err := places.Node(ctx, e.owner.id, e.ws, mine.id); !errors.Is(err, clifiles.ErrNodeOffline) {
		t.Fatalf("an offline computer: %v", err)
	}
	e.link().set(mine.id, mine.remote())
	if _, _, err := places.Node(ctx, e.owner.id, e.ws+100, mine.id); !errors.Is(err, clifiles.ErrNodeOffline) {
		t.Fatalf("a workspace the computer doesn't serve: %v", err)
	}
	if _, err := e.db.Exec(`UPDATE nodes SET removed_at = 1 WHERE id = ?`, mine.id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := places.Node(ctx, e.owner.id, e.ws, mine.id); !errors.Is(err, clifiles.ErrNodeGone) {
		t.Fatalf("a removed computer: %v", err)
	}
}

type notShared struct{}

func (notShared) OthersCanRead(context.Context, int64) (bool, error) { return false, nil }

func (notShared) MayReadPrivateSpace(context.Context, int64) error { return nil }

func TestAComputerTurnGetsThePersonsFilesAndWhatTheAgentChangedIsSaved(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	kb := knowledge.New(t.TempDir(), knowledge.Options{})
	checker := access.New(e.db, nil)
	var private int64
	if err := e.db.QueryRow(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, e.ws, e.owner.id).Scan(&private); err != nil {
		t.Fatal(err)
	}
	sp, err := checker.Check(context.Background(), e.owner.id, private)
	if err != nil {
		t.Fatal(err)
	}
	author := knowledge.Author{Name: "Owner", Email: "owner@example.com"}
	if _, err := kb.Put(context.Background(), sp, "notes.md", []byte("one"), "", author, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := kb.Put(context.Background(), sp, "secret.md", []byte("hidden"), "", author, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO agent_private_paths (space_id, generation, path, is_folder) VALUES (?, ?, 'secret.md', 0)`, sp.ID, sp.Generation); err != nil {
		t.Fatal(err)
	}
	files := clifiles.New(clifiles.Options{
		DB: e.db, Spaces: checker, Knowledge: kb, Conversations: notShared{}, Nodes: e.svc.NodeFiles(), Policy: agentpolicy.New(e.db), Account: e.svc.Account,
	})
	t.Cleanup(files.Close)
	e.svc.SetFiles(files)
	conv := e.conversation(e.owner)
	events := e.turn(conv, turnBody{Turn: "n1", CLI: "claude", Model: "default", Prompt: "hello"})
	if d := done(events); !strings.Contains(d.Text, "files/ in your working directory") {
		t.Fatalf("the CLI's prompt = %q", d.Text)
	}
	dir := n.filesDir(t, conv)
	if b, err := os.ReadFile(filepath.Join(dir, "My files", "notes.md")); err != nil || string(b) != "one" {
		t.Fatalf("the file on the computer: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "My files", "secret.md")); err == nil {
		t.Fatal("a private file reached the computer")
	}
	if err := os.WriteFile(filepath.Join(dir, "My files", "notes.md"), []byte("one, edited by the agent"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "My files", "secret.md"), []byte("planted"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := files.Finish(context.Background(), clifiles.Turn{Conversation: conv, User: e.owner.id, Workspace: e.ws, Agent: "Claude Code"})
	if len(sum.Changes) == 0 {
		t.Fatalf("nothing was saved: %+v", sum)
	}
	doc, err := kb.Read(context.Background(), sp, "notes.md", "")
	if err != nil || string(doc.Content) != "one, edited by the agent" {
		t.Fatalf("notes.md = %q %v", doc.Content, err)
	}
	if doc, err := kb.Read(context.Background(), sp, "secret.md", ""); err != nil || string(doc.Content) != "hidden" {
		t.Fatalf("secret.md = %q %v", doc.Content, err)
	}
	e.link().drop(n.id)
	if err := os.WriteFile(filepath.Join(dir, "My files", "notes.md"), []byte("edited while offline"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := files.Release(context.Background(), conv, true); err == nil {
		t.Fatal("a folder on a computer that can't be reached was released")
	}
	e.link().set(n.id, n.remote())
	if err := files.Release(context.Background(), conv, true); err != nil {
		t.Fatalf("release: %v", err)
	}
	if doc, err := kb.Read(context.Background(), sp, "notes.md", ""); err != nil || string(doc.Content) != "edited while offline" {
		t.Fatalf("notes.md = %q %v", doc.Content, err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("the folder is still on the computer")
	}
}

func TestAComputerTurnGetsALargeFileByResumableUploadAndItsHashIsChecked(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	kb := knowledge.New(t.TempDir(), knowledge.Options{})
	checker := access.New(e.db, nil)
	var private int64
	if err := e.db.QueryRow(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, e.ws, e.owner.id).Scan(&private); err != nil {
		t.Fatal(err)
	}
	sp, err := checker.Check(context.Background(), e.owner.id, private)
	if err != nil {
		t.Fatal(err)
	}
	author := knowledge.Author{Name: "Owner", Email: "owner@example.com"}
	large := strings.Repeat("0123456789abcdef", 1000)
	for name, body := range map[string]string{"large.md": large, "small.md": "tiny"} {
		if _, err := kb.Put(context.Background(), sp, name, []byte(body), "", author, ""); err != nil {
			t.Fatal(err)
		}
	}
	files := clifiles.New(clifiles.Options{
		DB: e.db, Spaces: checker, Knowledge: kb, Conversations: notShared{}, Nodes: e.svc.NodeFiles(), Policy: agentpolicy.New(e.db), Account: e.svc.Account,
		UploadAbove: 1000, UploadPause: -1,
	})
	t.Cleanup(files.Close)
	e.svc.SetFiles(files)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "u1", CLI: "claude", Model: "default", Prompt: "hello"})
	dir := n.filesDir(t, conv)
	if b, err := os.ReadFile(filepath.Join(dir, "My files", "large.md")); err != nil || string(b) != large {
		t.Fatalf("the large file on the computer: %d bytes, %v", len(b), err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "My files", "small.md")); err != nil || string(b) != "tiny" {
		t.Fatalf("the small file on the computer: %q %v", b, err)
	}
	partial := filepath.Join(filepath.Dir(dir), ".partial")
	if entries, _ := os.ReadDir(partial); len(entries) != 0 {
		t.Fatalf("partial files are left: %v", entries)
	}
	sum := files.Finish(context.Background(), clifiles.Turn{Conversation: conv, User: e.owner.id, Workspace: e.ws, Agent: "Claude Code"})
	if len(sum.Changes) != 0 {
		t.Fatalf("a turn with no edits saved %+v", sum.Changes)
	}
}
