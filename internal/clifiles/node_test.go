package clifiles_test

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

type nodeEntry struct {
	owner  int64
	worker clifiles.Worker
	err    error
}

type nodeAsk struct{ user, workspace, node int64 }

type fakeNodes struct {
	mu    sync.Mutex
	nodes map[int64]*nodeEntry
	asked []nodeAsk
}

func (f *fakeNodes) Node(_ context.Context, user, workspace, node int64) (clifiles.Worker, cliowner.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, nodeAsk{user, workspace, node})
	e, ok := f.nodes[node]
	if !ok || e.owner != user {
		return nil, cliowner.Account{}, clifiles.ErrNodeGone
	}
	if e.err != nil {
		return nil, cliowner.Account{}, e.err
	}
	return e.worker, cliowner.Account{User: user, Identity: strings.Repeat("cd", 16)}, nil
}

func (f *fakeNodes) set(node int64, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nodes[node].err = err
}

func (f *fakeNodes) askedFor() []nodeAsk {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]nodeAsk(nil), f.asked...)
}

const (
	aliceNode int64 = 5
	bobNode   int64 = 6
)

type nodeWorld struct {
	*world
	nodes *fakeNodes
	alice *fakeWorker
	bob   *fakeWorker
}

func newNodeWorld(t *testing.T, tweaks ...func(*clifiles.Options)) *nodeWorld {
	t.Helper()
	nw := &nodeWorld{nodes: &fakeNodes{nodes: map[int64]*nodeEntry{}}, alice: newFakeWorker(), bob: newFakeWorker()}
	nw.world = newWorld(t, func(o *clifiles.Options) {
		o.Nodes = nw.nodes
		for _, tweak := range tweaks {
			tweak(o)
		}
	})
	for node, owner := range map[int64]int64{aliceNode: nw.world.alice, bobNode: nw.world.bob} {
		nw.exec(`INSERT INTO nodes (id, user_id, identity, credential_hash, name, os, version, address, phrase, expires_at, confirmed_at)
			VALUES (?, ?, ?, ?, 'laptop', 'linux', '1', 'x', 'one two three', 0, 1)`, node, owner, strings.Repeat("cd", 16), []byte(fmt.Sprintf("hash-%d", node)))
	}
	nw.nodes.nodes[aliceNode] = &nodeEntry{owner: nw.world.alice, worker: nw.alice}
	nw.nodes.nodes[bobNode] = &nodeEntry{owner: nw.world.bob, worker: nw.bob}
	return nw
}

func (w *nodeWorld) onNode() clifiles.Turn {
	t := w.turn()
	t.Node = aliceNode
	return t
}

func (w *nodeWorld) nodeOf(conversation int64) []int64 {
	w.t.Helper()
	rs, err := w.db.Query(`SELECT coalesce(node_id, 0) FROM cli_file_copies WHERE conversation_id = ? ORDER BY id`, conversation)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rs.Close()
	var out []int64
	for rs.Next() {
		var n int64
		if err := rs.Scan(&n); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

func (w *nodeWorld) seedOn(fw *fakeWorker, node int64, space int64, folder string) {
	w.t.Helper()
	sp := w.space(w.world.alice, space)
	head, err := w.kb.Head(bg, sp)
	if err != nil {
		w.t.Fatal(err)
	}
	row := w.insert(`INSERT INTO cli_file_copies (conversation_id, space_id, generation, folder, base_commit, ready, node_id) VALUES (?, ?, ?, ?, ?, 1, nullif(?, 0)) RETURNING id`,
		w.conv, sp.ID, sp.Generation, folder, head, node)
	page, err := w.kb.List(bg, sp, "", "", 1000)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, e := range page.Docs {
		doc, err := w.kb.Read(bg, sp, e.Path, "")
		if err != nil {
			w.t.Fatal(err)
		}
		fw.edit(w.conv, folder+"/"+e.Path, string(doc.Content))
		w.exec(`INSERT INTO cli_file_manifest (copy_id, path, version, sha256, size, mtime) VALUES (?, ?, ?, ?, ?, ?)`,
			row, e.Path, e.Version, sum(string(doc.Content)), len(doc.Content), fw.disk[w.conv][folder+"/"+e.Path].mtime)
	}
}

func TestANodeTurnGetsTheFilesOnTheNodeAndItsChangesAreSaved(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "one")
	p := w.svc.Prepare(bg, w.onNode())
	if !p.Available || p.Summary.Unavailable != "" {
		t.Fatalf("prepared = %+v", p)
	}
	if got := w.alice.paths(w.conv); len(got) != 1 || got[0] != "Team/a.md" {
		t.Fatalf("the node's folder = %v", got)
	}
	if len(w.fw.paths(w.conv)) != 0 || len(w.bob.paths(w.conv)) != 0 {
		t.Fatalf("the server's worker has %v, another person's node %v", w.fw.paths(w.conv), w.bob.paths(w.conv))
	}
	if rows := w.nodeOf(w.conv); len(rows) == 0 || rows[0] != aliceNode {
		t.Fatalf("rows are on nodes %v", rows)
	}
	w.alice.edit(w.conv, "Team/a.md", "one edited")
	w.alice.edit(w.conv, "Team/new.md", "new")
	sum := w.svc.Finish(bg, w.turn())
	if c := changeOf(t, sum, "a.md"); c.Outcome != "saved" {
		t.Fatalf("a.md: %+v", c)
	}
	if got, _ := w.content(w.world.alice, w.team, "a.md"); got != "one edited" {
		t.Fatalf("a.md = %q", got)
	}
	if got, _ := w.content(w.world.alice, w.team, "new.md"); got != "new" {
		t.Fatalf("new.md = %q", got)
	}
	for _, ask := range w.nodes.askedFor() {
		if ask.user != w.world.alice || ask.workspace != w.ws || ask.node != aliceNode {
			t.Errorf("a node was asked for %+v", ask)
		}
	}
}

func TestANodeTurnKeepsEveryCheckOfAServerTurn(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "one")
	w.put(w.world.alice, w.team, "secret.md", "hidden")
	w.mark(w.world.alice, w.team, "secret.md")
	w.svc.Prepare(bg, w.onNode())
	if got := w.alice.paths(w.conv); len(got) != 1 || got[0] != "Team/a.md" {
		t.Fatalf("a private file reached the node: %v", got)
	}
	w.alice.edit(w.conv, "Team/secret.md", "planted")
	w.alice.edit(w.conv, "Team/a.md", "edited")
	w.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.team, w.world.alice)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, w.team, w.world.alice)
	sum := w.svc.Finish(bg, w.turn())
	if c := changeOf(t, sum, "a.md"); c.Outcome != "refused" || c.Code != clifiles.CodeReadOnly {
		t.Fatalf("a.md in a space the owner only reads: %+v", c)
	}
	if got, _ := w.content(w.world.alice, w.team, "a.md"); got != "one" {
		t.Fatalf("a.md = %q", got)
	}
	if got, _ := w.content(w.world.alice, w.team, "secret.md"); got != "hidden" {
		t.Fatalf("secret.md = %q", got)
	}
}

func TestANodeTurnOfAConversationAnotherPersonCanReadGetsNoFiles(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "one")
	w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, w.conv, w.world.bob)
	p := w.svc.Prepare(bg, w.onNode())
	if p.Available || p.Summary.Unavailable != clifiles.ReasonShared {
		t.Fatalf("prepared = %+v", p)
	}
	if len(w.alice.paths(w.conv)) != 0 || len(w.nodes.askedFor()) != 0 {
		t.Fatal("the node was used for a shared conversation")
	}
}

func TestAPersonsTurnNeverReachesAnotherPersonsNode(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "one")
	turn := w.turn()
	turn.Node = bobNode
	p := w.svc.Prepare(bg, turn)
	if p.Available || p.Summary.Unavailable != clifiles.ReasonComputer {
		t.Fatalf("prepared = %+v", p)
	}
	if len(w.bob.paths(w.conv)) != 0 || len(w.alice.paths(w.conv)) != 0 || w.rowCount(w.conv) != 0 {
		t.Fatalf("a folder was made: bob's node %v, rows %d", w.bob.paths(w.conv), w.rowCount(w.conv))
	}
	for _, ask := range w.nodes.askedFor() {
		if ask.user != w.world.alice {
			t.Errorf("a node was asked for %+v", ask)
		}
	}
	w.exec(`INSERT INTO cli_file_copies (conversation_id, space_id, generation, folder, base_commit, ready, node_id) VALUES (?, ?, 1, 'Team', 'x', 1, ?)`, w.conv, w.team, bobNode)
	w.bob.edit(w.conv, "Team/a.md", "planted")
	if err := w.svc.Release(bg, w.conv, true); err != nil {
		t.Fatalf("release: %v", err)
	}
	if got, _ := w.content(w.world.alice, w.team, "a.md"); got != "one" {
		t.Fatalf("another person's node saved into alice's space: %q", got)
	}
	if len(w.bob.removed) != 0 {
		t.Fatal("another person's node was asked to remove a folder")
	}
}

func TestAnOfflineNodeRunsTheTurnWithoutFilesAndKeepsUnsavedWork(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "one")
	w.nodes.set(aliceNode, clifiles.ErrNodeOffline)
	p := w.svc.Prepare(bg, w.onNode())
	if p.Available || p.Summary.Unavailable != clifiles.ReasonComputer || w.rowCount(w.conv) != 0 {
		t.Fatalf("a first turn on an offline node: %+v, %d rows", p, w.rowCount(w.conv))
	}
	w.nodes.set(aliceNode, nil)
	w.svc.Prepare(bg, w.onNode())
	w.alice.edit(w.conv, "Team/a.md", "edited offline")
	w.nodes.set(aliceNode, clifiles.ErrNodeOffline)
	if sum := w.svc.Finish(bg, w.turn()); sum.Unavailable != clifiles.ReasonCollect {
		t.Fatalf("finish while offline: %+v", sum)
	}
	if p := w.svc.Prepare(bg, w.onNode()); p.Available || p.Summary.Unavailable != clifiles.ReasonCollect {
		t.Fatalf("prepare while offline: %+v", p)
	}
	if err := w.svc.Release(bg, w.conv, true); err == nil {
		t.Fatal("a folder on an offline node was released")
	}
	if rows := w.rowCount(w.conv); rows == 0 {
		t.Fatal("the rows of an offline node were dropped")
	}
	if got, _ := w.content(w.world.alice, w.team, "a.md"); got != "one" {
		t.Fatalf("a.md = %q", got)
	}
	if got, _ := w.alice.read(w.conv, "Team/a.md"); got != "edited offline" {
		t.Fatalf("the node's file = %q", got)
	}
	w.nodes.set(aliceNode, nil)
	sum := w.svc.Finish(bg, w.turn())
	if c := changeOf(t, sum, "a.md"); c.Outcome != "saved" {
		t.Fatalf("the save when it is back: %+v", sum)
	}
	if got, _ := w.content(w.world.alice, w.team, "a.md"); got != "edited offline" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestANodeThatIsGoneDropsItsRowsAndTheNextTurnStartsAgain(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "one")
	w.svc.Prepare(bg, w.onNode())
	w.nodes.set(aliceNode, clifiles.ErrNodeGone)
	if sum := w.svc.Finish(bg, w.turn()); sum.Unavailable != "" {
		t.Fatalf("finish: %+v", sum)
	}
	if w.rowCount(w.conv) != 0 {
		t.Fatal("rows of a computer that is gone were kept")
	}
	if err := w.svc.Release(bg, w.conv, true); err != nil {
		t.Fatal(err)
	}
}

func TestANodeTooOldForTheRoutesRunsTheTurnWithoutFiles(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "one")
	w.alice.putErr = cliworker.ErrNotFound
	p := w.svc.Prepare(bg, w.onNode())
	if p.Available || p.Summary.Unavailable != clifiles.ReasonComputer {
		t.Fatalf("prepared = %+v", p)
	}
	w.alice.putErr = fmt.Errorf("%w: gone", cliworker.ErrUnreachable)
	if p := w.svc.Prepare(bg, w.onNode()); p.Available || p.Summary.Unavailable != clifiles.ReasonComputer {
		t.Fatalf("an unreachable node: %+v", p)
	}
	w.fw.putErr = fmt.Errorf("%w: gone", cliworker.ErrUnreachable)
	if p := w.svc.Prepare(bg, w.turn()); p.Available || p.Summary.Unavailable != clifiles.ReasonFailed {
		t.Fatalf("an unreachable server worker: %+v", p)
	}
}

func TestAFolderMovesBetweenTheServerAndANodeAfterSavingItsChanges(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "one")
	w.seed(w.world.alice, w.team, "Team")
	w.fw.edit(w.conv, "Team/a.md", "edited on the server")
	p := w.svc.Prepare(bg, w.onNode())
	if !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got, _ := w.content(w.world.alice, w.team, "a.md"); got != "edited on the server" {
		t.Fatalf("the server folder's change was not saved: %q", got)
	}
	if len(w.fw.paths(w.conv)) != 0 || len(w.fw.removed) == 0 {
		t.Fatalf("the server's folder was kept: %v", w.fw.paths(w.conv))
	}
	if got, _ := w.alice.read(w.conv, "Team/a.md"); got != "edited on the server" {
		t.Fatalf("the node's file = %q", got)
	}
	w.alice.edit(w.conv, "Team/a.md", "edited on the node")
	if p := w.svc.Prepare(bg, w.turn()); !p.Available {
		t.Fatalf("back on the server: %+v", p)
	}
	if got, _ := w.content(w.world.alice, w.team, "a.md"); got != "edited on the node" {
		t.Fatalf("the node folder's change was not saved: %q", got)
	}
	if len(w.alice.paths(w.conv)) != 0 {
		t.Fatalf("the node's folder was kept: %v", w.alice.paths(w.conv))
	}
	if got, _ := w.fw.read(w.conv, "Team/a.md"); got != "edited on the node" {
		t.Fatalf("the server's file = %q", got)
	}
	if rows := w.nodeOf(w.conv); len(rows) == 0 || rows[0] != 0 {
		t.Fatalf("rows are on nodes %v", rows)
	}
}

func TestAFolderOnAnOfflineNodeIsNotMovedAndItsWorkIsKept(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "one")
	w.seedOn(w.alice, aliceNode, w.team, "Team")
	w.alice.edit(w.conv, "Team/a.md", "unsaved")
	w.nodes.set(aliceNode, clifiles.ErrNodeOffline)
	p := w.svc.Prepare(bg, w.turn())
	if p.Available || p.Summary.Unavailable != clifiles.ReasonCollect {
		t.Fatalf("prepared = %+v", p)
	}
	if len(w.fw.paths(w.conv)) != 0 {
		t.Fatalf("the server got a second folder: %v", w.fw.paths(w.conv))
	}
	if rows := w.nodeOf(w.conv); len(rows) != 1 || rows[0] != aliceNode {
		t.Fatalf("rows are on nodes %v", rows)
	}
	if got, _ := w.alice.read(w.conv, "Team/a.md"); got != "unsaved" {
		t.Fatalf("the node's file = %q", got)
	}
}

func TestReleaseAndTheCleanupReachTheNode(t *testing.T) {
	w := newNodeWorld(t)
	sch := w.scheduler()
	w.put(w.world.alice, w.team, "a.md", "a")
	w.svc.Prepare(bg, w.onNode())
	if w.jobs() != 1 {
		t.Fatalf("jobs = %d", w.jobs())
	}
	w.alice.edit(w.conv, "Team/a.md", "edited")
	w.now = w.now.Add(8 * 24 * time.Hour)
	sch.RunDue(bg)
	w.svc.Close()
	if got, _ := w.content(w.world.alice, w.team, "a.md"); got != "edited" {
		t.Fatalf("a.md = %q", got)
	}
	if len(w.alice.removed) == 0 || len(w.fw.removed) != 0 || w.rowCount(w.conv) != 0 || w.jobs() != 0 {
		t.Fatalf("node removals %v, server removals %v, rows %d, jobs %d", w.alice.removed, w.fw.removed, w.rowCount(w.conv), w.jobs())
	}
	w.svc.Prepare(bg, w.onNode())
	w.svc.ReleaseAsync(w.conv)
	w.svc.Close()
	if w.rowCount(w.conv) != 0 || len(w.alice.paths(w.conv)) != 0 {
		t.Fatal("an archive did not reach the node")
	}
}

func TestTheOldestFolderOnANodeIsTrimmed(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "a")
	other := make([]int64, 3)
	for i := range other {
		other[i] = w.conversation(w.world.alice)
		w.exec(`INSERT INTO cli_file_copies (conversation_id, space_id, generation, folder, base_commit, ready, node_id, last_used) VALUES (?, ?, 1, 'Team', 'x', 1, ?, ?)`,
			other[i], w.team, aliceNode, fmt.Sprintf("2026-11-0%dT00:00:00.000Z", i+1))
		w.alice.edit(other[i], "Team/a.md", "a")
	}
	w.svc.Prepare(bg, w.onNode())
	if len(w.alice.paths(other[0])) != 0 {
		t.Fatalf("the oldest folder is still on the node: %v", w.alice.paths(other[0]))
	}
	if len(w.alice.paths(other[2])) == 0 {
		t.Fatal("a newer folder was removed")
	}
}

func rawStream(t *testing.T, entries ...struct{ name, body string }) func(io.Writer) error {
	t.Helper()
	return func(out io.Writer) error {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		for _, e := range entries {
			if err := tw.WriteHeader(&tar.Header{Name: e.name, Typeflag: tar.TypeReg, Size: int64(len(e.body)), Mode: 0o600}); err != nil {
				return err
			}
			if _, err := io.WriteString(tw, e.body); err != nil {
				return err
			}
		}
		if err := tw.Close(); err != nil {
			return err
		}
		_, err := out.Write(buf.Bytes())
		return err
	}
}

type rawNode struct {
	*fakeWorker
	stream func(io.Writer) error
}

func (r rawNode) FilesCollect(_ context.Context, _ cliowner.Account, _ int64, _ cliworker.FileLimits, _ []cliworker.FileState, out io.Writer) error {
	return r.stream(out)
}

func TestAHostileNodesStreamIsRefusedAndNothingIsSaved(t *testing.T) {
	report := struct{ name, body string }{"r", `{"gone":[],"skipped":[]}`}
	entry := func(name, body string) struct{ name, body string } { return struct{ name, body string }{name, body} }
	for name, stream := range map[string][]struct{ name, body string }{
		"a parent path": {entry("f/Team/../../x.md", "x"), report},
		"git":           {entry("f/Team/.git/config", "x"), report},
		"a duplicate":   {entry("f/Team/a.md", "x"), entry("f/Team/a.md", "y"), report},
		"no prefix":     {entry("Team/a.md", "x"), report},
		"a long name":   {entry("f/Team/"+strings.Repeat("n", 300), "x"), report},
		"over the file": {entry("f/Team/a.md", strings.Repeat("x", 1000)), report},
		"no report":     {entry("f/Team/a.md", "x")},
		"sent and gone": {entry("f/Team/a.md", "x"), {"r", `{"gone":["Team/a.md"],"skipped":[]}`}},
	} {
		w := newNodeWorld(t)
		w.put(w.world.alice, w.team, "a.md", "one")
		w.svc.Prepare(bg, w.onNode())
		lim := cliworker.DefaultFileLimits()
		lim.File = 100
		w.svc = rebuild(w, lim, rawNode{w.alice, rawStream(t, stream...)})
		sum := w.svc.Finish(bg, w.turn())
		if sum.Unavailable != clifiles.ReasonCollect {
			t.Errorf("%s: finish = %+v", name, sum)
		}
		if got, _ := w.content(w.world.alice, w.team, "a.md"); got != "one" {
			t.Errorf("%s: a.md = %q", name, got)
		}
		if _, ok := w.content(w.world.alice, w.team, "x.md"); ok {
			t.Errorf("%s: a file outside was saved", name)
		}
		if w.rowCount(w.conv) == 0 {
			t.Errorf("%s: the rows were dropped", name)
		}
	}
}

func rebuild(w *nodeWorld, lim cliworker.FileLimits, hostile clifiles.Worker) *clifiles.Service {
	w.nodes.nodes[aliceNode].worker = hostile
	return clifiles.New(clifiles.Options{
		DB: w.db, Spaces: w.checker, Knowledge: w.kb, Conversations: convs{w.db}, Worker: w.fw, Nodes: w.nodes, Policy: w.policy, Limits: lim,
		Account: func(_ context.Context, user int64) (cliowner.Account, error) {
			return cliowner.Account{User: user, Identity: strings.Repeat("ab", 16)}, nil
		},
		Now: func() time.Time { return w.now },
	})
}

func TestAHostileNodeCannotNameAFileOfAnotherFolderOrAPrivateOne(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "one")
	w.put(w.world.alice, w.team, "secret.md", "hidden")
	w.mark(w.world.alice, w.team, "secret.md")
	w.svc.Prepare(bg, w.onNode())
	stream := rawStream(t,
		struct{ name, body string }{"f/Team/secret.md", "overwritten"},
		struct{ name, body string }{"f/Nowhere/x.md", "nowhere"},
		struct{ name, body string }{"r", `{"gone":[],"skipped":[]}`},
	)
	w.svc = rebuild(w, cliworker.DefaultFileLimits(), rawNode{w.alice, stream})
	sum := w.svc.Finish(bg, w.turn())
	if c := changeOf(t, sum, "secret.md"); c.Code != clifiles.CodePrivate {
		t.Errorf("secret.md: %+v", c)
	}
	if c := changeOf(t, sum, "Nowhere/x.md"); c.Code != clifiles.CodeOutside {
		t.Errorf("Nowhere: %+v", c)
	}
	if got, _ := w.content(w.world.alice, w.team, "secret.md"); got != "hidden" {
		t.Errorf("secret.md = %q", got)
	}
}
