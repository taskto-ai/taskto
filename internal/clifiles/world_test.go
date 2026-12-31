package clifiles_test

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/knowledge"
)

var bg = context.Background()

type diskFile struct {
	body  string
	mtime int64
}

type fakeWorker struct {
	mu         sync.Mutex
	disk       map[int64]map[string]*diskFile
	clock      int64
	putErr     error
	adopts     []bool
	collectErr error
	truncated  bool
	skipped    []cliworker.Skipped
	removed    []int64
	putRemoves [][]string
	onCollect  func()
	collectLag time.Duration
	running    map[int64]bool
}

func newFakeWorker() *fakeWorker {
	return &fakeWorker{disk: map[int64]map[string]*diskFile{}, clock: 1_000_000}
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func (f *fakeWorker) FilesPut(_ context.Context, a cliowner.Account, conversation int64, _ cliworker.FileLimits, remove []string, r io.Reader) (cliworker.PutResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.adopts = append(f.adopts, a.CopyAdopt)
	if f.putErr != nil {
		_, _ = io.Copy(io.Discard, r)
		return cliworker.PutResult{}, f.putErr
	}
	if f.disk[conversation] == nil {
		if a.CopyAdopt {
			return cliworker.PutResult{}, cliworker.ErrFilesMissing
		}
		f.disk[conversation] = map[string]*diskFile{}
	}
	files := f.disk[conversation]
	f.putRemoves = append(f.putRemoves, remove)
	for _, p := range remove {
		for k := range files {
			if k == p || strings.HasPrefix(k, p+"/") {
				delete(files, k)
			}
		}
	}
	res := cliworker.PutResult{Written: []cliworker.FileState{}}
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return res, nil
		}
		if err != nil {
			return res, err
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return res, err
		}
		name := strings.TrimPrefix(hdr.Name, "f/")
		f.clock++
		files[name] = &diskFile{body: string(body), mtime: f.clock}
		res.Written = append(res.Written, cliworker.FileState{Path: name, Size: int64(len(body)), SHA256: sum(string(body)), MTime: f.clock})
	}
}

func (f *fakeWorker) FilesCollect(ctx context.Context, a cliowner.Account, conversation int64, _ cliworker.FileLimits, manifest []cliworker.FileState, out io.Writer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a.CopyIdle && f.running[conversation] {
		return cliworker.ErrBusy
	}
	if f.onCollect != nil {
		f.onCollect()
	}
	if f.collectLag > 0 {
		select {
		case <-time.After(f.collectLag):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if f.collectErr != nil {
		return f.collectErr
	}
	files, ok := f.disk[conversation]
	if !ok {
		return cliworker.ErrFilesMissing
	}
	known := map[string]cliworker.FileState{}
	for _, m := range manifest {
		known[m.Path] = m
	}
	tw := tar.NewWriter(out)
	for _, name := range slices.Sorted(keys(files)) {
		if slices.ContainsFunc(f.skipped, func(s cliworker.Skipped) bool { return s.Path == name }) {
			continue
		}
		file := files[name]
		if m, ok := known[name]; ok && m.SHA256 == sum(file.body) {
			continue
		}
		hdr := &tar.Header{Name: "f/" + name, Typeflag: tar.TypeReg, Size: int64(len(file.body)), Mode: 0o600, ModTime: time.Unix(0, file.mtime), Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, file.body); err != nil {
			return err
		}
	}
	report := cliworker.CollectReport{Gone: []string{}, Skipped: f.skipped, Truncated: f.truncated}
	if report.Skipped == nil {
		report.Skipped = []cliworker.Skipped{}
	}
	for p := range known {
		if _, ok := files[p]; !ok {
			report.Gone = append(report.Gone, p)
		}
	}
	slices.Sort(report.Gone)
	body, err := json.Marshal(report)
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: "r", Typeflag: tar.TypeReg, Size: int64(len(body)), Mode: 0o600}); err != nil {
		return err
	}
	if _, err := tw.Write(body); err != nil {
		return err
	}
	return tw.Close()
}

func (f *fakeWorker) FilesRemove(_ context.Context, a cliowner.Account, conversation int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a.CopyIdle && f.running[conversation] {
		return false, cliworker.ErrBusy
	}
	_, ok := f.disk[conversation]
	delete(f.disk, conversation)
	f.removed = append(f.removed, conversation)
	return ok, nil
}

func keys[K comparable, V any](m map[K]V) func(func(K) bool) {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func (f *fakeWorker) edit(conversation int64, path, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.disk[conversation] == nil {
		f.disk[conversation] = map[string]*diskFile{}
	}
	f.clock++
	f.disk[conversation][path] = &diskFile{body: body, mtime: f.clock}
}

func (f *fakeWorker) drop(conversation int64, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.disk[conversation], path)
}

func (f *fakeWorker) paths(conversation int64) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(keys(f.disk[conversation]))
}

type convs struct{ db *sql.DB }

func (c convs) OthersCanRead(ctx context.Context, id int64) (bool, error) {
	var found bool
	err := c.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?)`, id).Scan(&found)
	return found, err
}

func (c convs) MayReadPrivateSpace(ctx context.Context, id int64) error {
	return conversations.NotePrivateReads(ctx, c.db, id, conversations.PrivateReadsPossible)
}

type world struct {
	t       *testing.T
	db      *sql.DB
	hooks   *db.Hooks
	kb      *knowledge.Store
	checker *access.Checker
	fw      *fakeWorker
	svc     *clifiles.Service
	policy  *agentpolicy.Service
	opts    clifiles.Options
	now     time.Time
	ws      int64
	alice   int64
	bob     int64
	team    int64
	reports int64
	conv    int64
}

var agentIDs int64

func newWorld(t *testing.T, tweak func(*clifiles.Options)) *world {
	t.Helper()
	dir := t.TempDir()
	hooks := &db.Hooks{}
	sqlDB, err := db.OpenHooked(bg, filepath.Join(dir, db.FileName), hooks)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(bg, sqlDB); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: sqlDB, hooks: hooks, kb: knowledge.New(dir, knowledge.Options{}), checker: access.New(sqlDB, nil), fw: newFakeWorker(), now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	w.alice = w.insert(`INSERT INTO users (email, name, password_hash) VALUES ('alice@example.com', 'Alice', 'x') RETURNING id`)
	w.bob = w.insert(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	w.ws = w.insert(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin'), (?, ?, 'member')`, w.ws, w.alice, w.ws, w.bob)
	w.team = w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, w.ws)
	w.reports = w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Reports') RETURNING id`, w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor'), (?, ?, 'viewer'), (?, ?, 'editor')`, w.team, w.alice, w.reports, w.alice, w.reports, w.bob)
	w.conv = w.conversation(w.alice)
	w.policy = agentpolicy.New(sqlDB)
	opts := clifiles.Options{
		DB: sqlDB, Spaces: w.checker, Knowledge: w.kb, Conversations: convs{sqlDB}, Worker: w.fw, Policy: w.policy,
		Account: func(_ context.Context, user int64) (cliowner.Account, error) {
			return cliowner.Account{User: user, Identity: strings.Repeat("ab", 16)}, nil
		},
		Author: func(ctx context.Context, user int64) (knowledge.Author, error) {
			var a knowledge.Author
			err := sqlDB.QueryRowContext(ctx, `SELECT name, email FROM users WHERE id = ?`, user).Scan(&a.Name, &a.Email)
			return a, err
		},
		Now: func() time.Time { return w.now },
	}
	if tweak != nil {
		tweak(&opts)
	}
	w.opts = opts
	w.svc = clifiles.New(opts)
	return w
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.Exec(q, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) insert(q string, args ...any) int64 {
	w.t.Helper()
	var id int64
	if err := w.db.QueryRow(q, args...).Scan(&id); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *world) conversation(owner int64) int64 {
	agentIDs++
	return w.insert(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES ((SELECT id FROM next_conversation), ?, ?, ?) RETURNING id`, w.ws, owner, agentIDs)
}

func (w *world) space(user, id int64) access.Space {
	w.t.Helper()
	sp, err := w.checker.Check(bg, user, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return sp
}

var editor = knowledge.Author{Name: "Eve", Email: "eve@example.com"}

func (w *world) put(user, id int64, name, content string) string {
	w.t.Helper()
	sp := w.space(user, id)
	sp.Access = access.Write
	base := ""
	if doc, err := w.kb.Read(bg, sp, name, ""); err == nil {
		base = doc.Version
	}
	res, err := w.kb.Put(bg, sp, name, []byte(content), base, editor, "")
	if err != nil {
		w.t.Fatal(err)
	}
	return res.Doc.Version
}

func (w *world) content(user, id int64, name string) (string, bool) {
	w.t.Helper()
	doc, err := w.kb.Read(bg, w.space(user, id), name, "")
	if err != nil {
		return "", false
	}
	return string(doc.Content), true
}

func (w *world) mark(user, id int64, path string) {
	w.t.Helper()
	sp := w.space(user, id)
	w.exec(`INSERT INTO agent_private_paths (space_id, generation, path, is_folder) VALUES (?, ?, ?, 0)`, sp.ID, sp.Generation, path)
}

func (w *world) turn() clifiles.Turn {
	return clifiles.Turn{Conversation: w.conv, User: w.alice, Workspace: w.ws, Agent: "Claude Code"}
}

func (w *world) seed(user, space int64, folder string) {
	w.t.Helper()
	sp := w.space(user, space)
	head, err := w.kb.Head(bg, sp)
	if err != nil {
		w.t.Fatal(err)
	}
	row := w.insert(`INSERT INTO cli_file_copies (conversation_id, space_id, generation, folder, base_commit, ready) VALUES (?, ?, ?, ?, ?, 1) RETURNING id`,
		w.conv, sp.ID, sp.Generation, folder, head)
	page, err := w.kb.List(bg, sp, "", "", 1000)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, e := range page.Docs {
		doc, err := w.kb.Read(bg, sp, e.Path, "")
		if err != nil {
			w.t.Fatal(err)
		}
		w.fw.edit(w.conv, folder+"/"+e.Path, string(doc.Content))
		w.exec(`INSERT INTO cli_file_manifest (copy_id, path, version, sha256, size, mtime) VALUES (?, ?, ?, ?, ?, ?)`,
			row, e.Path, e.Version, sum(string(doc.Content)), len(doc.Content), w.fw.disk[w.conv][folder+"/"+e.Path].mtime)
	}
}

func (w *world) prepare() clifiles.Prepared {
	w.t.Helper()
	return w.svc.Prepare(bg, w.turn())
}

func (w *world) rowCount(conversation int64) int {
	var n int
	if err := w.db.QueryRow(`SELECT count(*) FROM cli_file_copies WHERE conversation_id = ?`, conversation).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func changeOf(t *testing.T, s cliworker.FilesSummary, path string) cliworker.FilesChange {
	t.Helper()
	for _, c := range s.Changes {
		if c.Path == path {
			return c
		}
	}
	t.Fatalf("no change for %s in %+v", path, s.Changes)
	return cliworker.FilesChange{}
}

func (f *fakeWorker) read(conversation int64, path string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	file, ok := f.disk[conversation][path]
	if !ok {
		return "", false
	}
	return file.body, true
}

func (w *world) private(user int64) int64 {
	return w.insert(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, w.ws, user)
}

func (w *world) deny(spaces ...int64) {
	w.t.Helper()
	policytest.PutDeniedSpaces(w.t, w.db, w.policy, w.ws, w.alice, spaces...)
}

func (w *world) rebuild(policy agentpolicy.Admitter) *clifiles.Service {
	opts := w.opts
	opts.Policy = policy
	return clifiles.New(opts)
}

func (w *world) scan(dest any, q string, args ...any) {
	w.t.Helper()
	if err := w.db.QueryRow(q, args...).Scan(dest); err != nil {
		w.t.Fatal(err)
	}
}
