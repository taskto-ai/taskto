package restoreverify

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/serverkey"
)

const (
	workspaceID = 1
	spaceID     = 1
)

type world struct {
	dir string
	db  *sql.DB
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	w := &world{dir: t.TempDir()}
	var err error
	if w.db, err = db.Open(ctx, filepath.Join(w.dir, db.FileName)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.db.Close() })
	if _, err := dbtest.Migrate(ctx, w.db); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	w.exec(`INSERT INTO users (email, name, password_hash) VALUES ('owner@example.com', 'Owner', 'x')`)
	w.exec(`INSERT INTO workspaces (name) VALUES ('One')`)
	w.exec(`INSERT INTO spaces (workspace_id, kind, name) VALUES (1, 'shared', 'Team')`)
	board := w.scalar(`INSERT INTO boards (space_id, kind, name) VALUES (1, 'team', 'Board') RETURNING id`)
	for i := range 3 {
		w.exec(`INSERT INTO cards (board_id, title, col, rank) VALUES (?, 'Card', 'todo', ?)`, board, fmt.Sprintf("a%d", i))
	}

	seal := func(plain string, ad string) []byte {
		sealed, err := key.Seal([]byte(plain), []byte(ad))
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	w.exec(`INSERT INTO provider_accounts (id, workspace_id, name, display_name, kind, base_url, api_key, models)
		VALUES (1, 1, 'main', 'Main', 'openai-compatible', 'https://models.example.com/v1', ?, '[]')`,
		seal("sk-synthetic", "taskto provider_accounts 1 api_key"))
	publicID := strings.Repeat("a", 32)
	w.exec(`INSERT INTO integrations (id, workspace_id, public_id, provider, name, display_name, mode, max_amount_minor, currencies)
		VALUES (1, 1, ?, 'stripe', 'pay', 'Pay', 'test', 1000, '["EUR"]')`, publicID)
	w.exec(`INSERT INTO integration_secrets (integration_id, name, sealed, set_at) VALUES (1, 'api_key', ?, '2026-12-01T00:00:00Z')`,
		seal("sk_test_synthetic", fmt.Sprintf("taskto integration:1:%s:1:api_key", publicID)))
	w.exec(`INSERT INTO scim_tokens (workspace_id, token_id, sealed, created_at) VALUES (1, ?, ?, '2026-12-01T00:00:00Z')`,
		strings.Repeat("b", 16), seal("synthetic-token", "scim-token\x001"))

	sp := access.Space{ID: spaceID, WorkspaceID: workspaceID, Kind: access.Shared, Generation: 1, Access: access.Write}
	store := knowledge.New(w.dir, knowledge.Options{})
	by := knowledge.Author{Name: "Owner", Email: "owner@example.com"}
	for _, f := range []struct{ name, body string }{
		{"notes/welcome.md", "# Welcome\n\nsynthetic content\n"},
		{"notes/second.md", strings.Repeat("second synthetic page\n", 20)},
		{"clips/clip.mp4", strings.Repeat("synthetic video bytes ", 100)},
	} {
		if _, err := store.Put(context.Background(), sp, f.name, []byte(f.body), "", by, "add"); err != nil {
			t.Fatal(err)
		}
	}
	images := filepath.Join(access.SpaceDir(w.dir, workspaceID, spaceID), access.ManagedDir, "whiteboard-images")
	if err := os.MkdirAll(images, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		id, body := fmt.Sprintf("%032x", i+1), []byte("synthetic picture")
		if err := os.WriteFile(filepath.Join(images, id), body, 0o600); err != nil {
			t.Fatal(err)
		}
		w.exec(`INSERT INTO whiteboard_images (space_id, generation, id, state, content_type, size, width, height, sha256, created_at)
			VALUES (1, 1, ?, 'ready', 'image/png', ?, 1, 1, ?, '2026-12-01T00:00:00.000Z')`, id, len(body), strings.Repeat("c", 64))
	}
	w.exec(`INSERT INTO whiteboard_image_links (space_id, path, image_id, kept) VALUES (1, 'a.whiteboard.json', ?, 1)`, fmt.Sprintf("%032x", 1))
	w.exec(`INSERT INTO document_removals (space_id, space_generation, path) VALUES (1, 1, 'gone.md')`)
	doc := w.scalar(`INSERT INTO search_docs (space_id, path, version, markdown, title) VALUES (1, 'notes/welcome.md', 'v', 1, 'Welcome') RETURNING id`)
	w.exec(`INSERT INTO search_fts (rowid, path, title, body) VALUES (?, 'notes/welcome.md', 'Welcome', 'synthetic content')`, doc)
	return w
}

func (w *world) exec(query string, args ...any) {
	if _, err := w.db.Exec(query, args...); err != nil {
		panic(fmt.Sprintf("%s: %v", query, err))
	}
}

func (w *world) scalar(query string, args ...any) int64 {
	var n int64
	if err := w.db.QueryRow(query, args...).Scan(&n); err != nil {
		panic(fmt.Sprintf("%s: %v", query, err))
	}
	return n
}

func (w *world) archive(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if _, err := backup.Create(context.Background(), w.dir, "test", &buf, backup.Options{Uncompressed: true}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func tamper(t *testing.T, archive []byte, change func(name string, content []byte) []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	tr := tar.NewReader(bytes.NewReader(archive))
	tw := tar.NewWriter(&out)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg {
			content = change(hdr.Name, content)
		}
		h := *hdr
		h.Size = int64(len(content))
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func editDatabase(t *testing.T, content []byte, statements ...string) []byte {
	t.Helper()
	p := filepath.Join(t.TempDir(), "edit.db")
	if err := os.WriteFile(p, content, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := sql.Open("sqlite", "file:"+p)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range statements {
		if _, err := d.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func serverDatabase(change func(*testing.T, []byte) []byte, t *testing.T) func(string, []byte) []byte {
	return func(name string, content []byte) []byte {
		if name == db.FileName {
			return change(t, content)
		}
		return content
	}
}

func restore(t *testing.T, archive []byte, opts Options) (Report, string) {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "restored")
	v := New(opts)
	if _, err := backup.RestoreWith(context.Background(), bytes.NewReader(archive), dst, v.Hook()); err != nil {
		t.Fatalf("RestoreWith: %v", err)
	}
	rep, ran := v.Report()
	if !ran {
		t.Fatal("the verification did not run")
	}
	return rep, dst
}

func result(t *testing.T, rep Report, code Code) Result {
	t.Helper()
	s, ok := rep.Step(code)
	if !ok {
		t.Fatalf("no step %s in %+v", code, rep.Steps)
	}
	return s.Result
}

func onlyFailing(t *testing.T, rep Report, want ...Code) {
	t.Helper()
	failing := map[Code]bool{}
	for _, s := range rep.Steps {
		if s.Result == Fail {
			failing[s.Code] = true
		}
	}
	if len(failing) != len(want) {
		t.Fatalf("failing steps = %v, want %v (report %+v)", failing, want, rep.Steps)
	}
	for _, c := range want {
		if !failing[c] {
			t.Fatalf("failing steps = %v, want %v", failing, want)
		}
	}
	if rep.OK {
		t.Fatal("the report is ok with a failing step")
	}
}

func TestACleanRestorePassesEveryStep(t *testing.T) {
	rep, _ := restore(t, newWorld(t).archive(t), Options{})
	if !rep.OK {
		t.Fatalf("report %+v", rep.Steps)
	}
	for i, code := range Codes[:len(Codes)-1] {
		if rep.Steps[i].Code != code {
			t.Fatalf("step %d is %s, want %s", i, rep.Steps[i].Code, code)
		}
	}
	for _, code := range []Code{CodeExtract, CodeIntegrity, CodeForeignKeys, CodeSchemaVersion, CodeSealedValues, CodeRowCounts, CodeRepositories, CodeLargeObjects, CodeBoardImages, CodeSearchIndex} {
		if got := result(t, rep, code); got != Pass {
			t.Fatalf("%s = %s", code, got)
		}
	}
	sealed, _ := rep.Step(CodeSealedValues)
	if sealed.Counts["opened"] != 3 || sealed.Counts["unreadable"] != 0 || sealed.Counts["families_without_values"] != 1 {
		t.Fatalf("sealed counts %v", sealed.Counts)
	}
	if large, _ := rep.Step(CodeLargeObjects); large.Counts["pointers"] != 1 {
		t.Fatalf("large counts %v", large.Counts)
	}
	if images, _ := rep.Step(CodeBoardImages); images.Counts["images"] != 2 {
		t.Fatalf("image counts %v", images.Counts)
	}
	if repos, _ := rep.Step(CodeRepositories); repos.Counts["blobs"] < 3 {
		t.Fatalf("repository counts %v", repos.Counts)
	}
}

func TestTheReportHoldsNoNamePathOrContent(t *testing.T) {
	w := newWorld(t)
	rep, dst := restore(t, w.archive(t), Options{})
	var buf bytes.Buffer
	if err := rep.Write(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, leak := range []string{dst, w.dir, "owner@example.com", "welcome", "synthetic", "taskto.db", "server.key", "sk-"} {
		if strings.Contains(out, leak) {
			t.Fatalf("the report contains %q: %s", leak, out)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	for key := range decoded {
		switch key {
		case "format", "ok", "total_ms", "steps", "warnings":
		default:
			t.Fatalf("unexpected report field %q", key)
		}
	}
}

func TestACorruptedBlobFailsTheRepositoriesStep(t *testing.T) {
	w := newWorld(t)
	blob := plumbing.ComputeHash(plumbing.BlobObject, []byte(strings.Repeat("second synthetic page\n", 20))).String()
	victim := filepath.Join(access.SpaceDir(w.dir, workspaceID, spaceID), ".git", "objects", blob[:2], blob[2:])
	if _, err := os.Stat(victim); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(victim, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim, []byte("not a git object"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, _ := restore(t, w.archive(t), Options{})
	onlyFailing(t, rep, CodeRepositories)
}

func TestALargeObjectThatDoesNotMatchItsPointerFailsTheLargeObjectsStep(t *testing.T) {
	w := newWorld(t)
	lfs := filepath.Join(access.SpaceDir(w.dir, workspaceID, spaceID), ".git", "lfs", "objects")
	var victim string
	_ = filepath.WalkDir(lfs, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			victim = p
		}
		return nil
	})
	if victim == "" {
		t.Fatal("no large object")
	}
	if err := os.WriteFile(victim, []byte("changed bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, _ := restore(t, w.archive(t), Options{})
	onlyFailing(t, rep, CodeLargeObjects)
}

func TestAnImageThatIsLostOrCutShortFailsTheWhiteboardImagesStep(t *testing.T) {
	for _, tc := range []struct {
		name  string
		id    int
		spoil func(string) error
		count string
		fails bool
	}{
		{"lost", 1, os.Remove, "missing", true},
		{"cut short", 1, func(p string) error { return os.Truncate(p, 3) }, "wrong_size", true},
		{"lost, and shown by no board", 2, os.Remove, "unneeded", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			if err := tc.spoil(filepath.Join(access.SpaceDir(w.dir, workspaceID, spaceID), access.ManagedDir, "whiteboard-images", fmt.Sprintf("%032x", tc.id))); err != nil {
				t.Fatal(err)
			}
			rep, _ := restore(t, w.archive(t), Options{})
			if tc.fails {
				onlyFailing(t, rep, CodeBoardImages)
			} else if !rep.OK {
				t.Fatalf("report %+v", rep.Steps)
			}
			if step, _ := rep.Step(CodeBoardImages); step.Counts[tc.count] != 1 {
				t.Fatalf("counts %v", step.Counts)
			}
		})
	}
}

func TestAnArchiveFromBeforeTheImagesSkipsTheirStep(t *testing.T) {
	archive := tamper(t, newWorld(t).archive(t), serverDatabase(func(t *testing.T, content []byte) []byte {
		return editDatabase(t, content, `DROP TABLE whiteboard_image_links`, `DROP TABLE whiteboard_images`)
	}, t))
	rep, _ := restore(t, archive, Options{})
	if got := result(t, rep, CodeBoardImages); got != Skipped {
		t.Fatalf("whiteboard images = %s", got)
	}
}

func TestATruncatedTableFailsTheRowCountsStep(t *testing.T) {
	w := newWorld(t)
	archive := tamper(t, w.archive(t), serverDatabase(func(t *testing.T, content []byte) []byte {
		return editDatabase(t, content, `DELETE FROM document_removals`)
	}, t))
	rep, _ := restore(t, archive, Options{})
	onlyFailing(t, rep, CodeRowCounts)
	if got := result(t, rep, CodeIntegrity); got != Pass {
		t.Fatalf("integrity = %s", got)
	}
}

func TestAnArchiveWithoutRowCountsSkipsTheirComparison(t *testing.T) {
	w := newWorld(t)
	archive := tamper(t, w.archive(t), func(name string, content []byte) []byte {
		if strings.HasSuffix(name, "backup-end.json") {
			var trailer map[string]any
			if err := json.Unmarshal(content, &trailer); err != nil {
				t.Fatal(err)
			}
			delete(trailer, "tables")
			out, _ := json.Marshal(trailer)
			return out
		}
		return content
	})
	rep, _ := restore(t, archive, Options{})
	if !rep.OK {
		t.Fatalf("report %+v", rep.Steps)
	}
	if got := result(t, rep, CodeRowCounts); got != Skipped {
		t.Fatalf("row counts = %s", got)
	}
}

func TestADatabaseFromANewerVersionFailsTheSchemaVersionStep(t *testing.T) {
	w := newWorld(t)
	archive := tamper(t, w.archive(t), serverDatabase(func(t *testing.T, content []byte) []byte {
		return editDatabase(t, content, `INSERT INTO schema_migrations (version, name, checksum) VALUES (99999, '99999_future.sql', 'x')`)
	}, t))
	rep, _ := restore(t, archive, Options{})
	if got := result(t, rep, CodeSchemaVersion); got != Fail {
		t.Fatalf("schema version = %s", got)
	}
	if rep.OK {
		t.Fatal("the report is ok")
	}
}

func TestAForeignKeyViolationFailsTheForeignKeysStep(t *testing.T) {
	w := newWorld(t)
	archive := tamper(t, w.archive(t), serverDatabase(func(t *testing.T, content []byte) []byte {
		return editDatabase(t, content, `PRAGMA foreign_keys = OFF`, `INSERT INTO cards (board_id, title, col, rank) VALUES (9999, 'Orphan', 'todo', 'z')`)
	}, t))
	rep, _ := restore(t, archive, Options{})
	if got := result(t, rep, CodeForeignKeys); got != Fail {
		t.Fatalf("foreign keys = %s", got)
	}
	if rep.OK {
		t.Fatal("the report is ok")
	}
}

func TestAnotherKeyReportsTheSealedValuesUnreadableAndFailsOnlyWhenRequired(t *testing.T) {
	w := newWorld(t)
	archive := tamper(t, w.archive(t), func(name string, content []byte) []byte {
		if name == serverkey.FileName {
			return bytes.Repeat([]byte{7}, len(content))
		}
		return content
	})
	rep, _ := restore(t, archive, Options{})
	sealed, _ := rep.Step(CodeSealedValues)
	if sealed.Result != Unreadable || sealed.Counts["opened"] != 0 || sealed.Counts["unreadable"] != 3 {
		t.Fatalf("sealed step %+v", sealed)
	}
	if !rep.OK {
		t.Fatalf("an unreadable value failed the report without -require-sealed: %+v", rep.Steps)
	}
	rep, _ = restore(t, archive, Options{RequireSealed: true})
	if rep.OK {
		t.Fatal("RequireSealed did not fail the report")
	}
}

func TestAMissingKeyReportsTheSealedValuesUnreadable(t *testing.T) {
	w := newWorld(t)
	archive := tamper(t, w.archive(t), func(name string, content []byte) []byte {
		if name == serverkey.FileName {
			return []byte("short")
		}
		return content
	})
	rep, _ := restore(t, archive, Options{RequireSealed: true})
	if got := result(t, rep, CodeSealedValues); got != Unreadable || rep.OK {
		t.Fatalf("sealed = %s, ok = %v", got, rep.OK)
	}
}

func TestTheSampleBoundsTheRepositoriesChecked(t *testing.T) {
	w := newWorld(t)
	for i := range 5 {
		w.exec(`INSERT INTO spaces (workspace_id, kind, name) VALUES (1, 'shared', ?)`, fmt.Sprintf("Extra %d", i))
	}
	rep, _ := restore(t, w.archive(t), Options{Sample: 3})
	if repos, _ := rep.Step(CodeRepositories); repos.Counts["sampled"] != 3 {
		t.Fatalf("sampled %v", repos.Counts)
	}
	rep, _ = restore(t, w.archive(t), Options{})
	if repos, _ := rep.Step(CodeRepositories); repos.Counts["sampled"] != 6 {
		t.Fatalf("sampled %v", repos.Counts)
	}
}

func treeDigest(t *testing.T, dir string) string {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := sha256.New()
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s|%v\n", p, d.IsDir())
		if d.Type().IsRegular() {
			b, err := root.ReadFile(p)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%x\n", sha256.Sum256(b))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func TestTheVerifierChangesNothingInTheRestoredData(t *testing.T) {
	w := newWorld(t)
	archive := w.archive(t)
	dst := filepath.Join(t.TempDir(), "restored")
	v := New(Options{})
	var before, after string
	hook := func(ctx context.Context, e backup.Extracted) error {
		before = treeDigest(t, e.DataDir)
		err := v.Hook()(ctx, e)
		after = treeDigest(t, e.DataDir)
		return err
	}
	if _, err := backup.RestoreWith(context.Background(), bytes.NewReader(archive), dst, hook); err != nil {
		t.Fatal(err)
	}
	if before == "" || before != after {
		t.Fatal("the verification changed the restored data")
	}
	if rep, _ := v.Report(); !rep.OK {
		t.Fatalf("report %+v", rep.Steps)
	}
}

func TestAnEmptyIndexSkipsTheSearchStep(t *testing.T) {
	w := newWorld(t)
	w.exec(`DELETE FROM search_docs`)
	w.exec(`DELETE FROM whiteboard_images`)
	rep, _ := restore(t, w.archive(t), Options{})
	if got := result(t, rep, CodeSearchIndex); got != Skipped {
		t.Fatalf("search = %s", got)
	}
}

func TestADroppedSearchIndexSkipsTheSearchStepAndFailsTheRowCounts(t *testing.T) {
	w := newWorld(t)
	archive := tamper(t, w.archive(t), serverDatabase(func(t *testing.T, content []byte) []byte {
		return editDatabase(t, content, `DROP TABLE search_fts`)
	}, t))
	rep, _ := restore(t, archive, Options{})
	if got := result(t, rep, CodeSearchIndex); got != Skipped {
		t.Fatalf("search = %s", got)
	}
	onlyFailing(t, rep, CodeRowCounts)
}

func TestADatabaseMissingFromTheRecordedCountsIsSkippedNeverPassed(t *testing.T) {
	w := newWorld(t)
	archive := tamper(t, w.archive(t), func(name string, content []byte) []byte {
		if !strings.HasSuffix(name, "backup-end.json") {
			return content
		}
		var trailer struct {
			Entries int                         `json:"entries"`
			Tables  map[string]map[string]int64 `json:"tables"`
		}
		if err := json.Unmarshal(content, &trailer); err != nil {
			t.Fatal(err)
		}
		if _, ok := trailer.Tables[db.FileName]; !ok {
			t.Fatalf("no counts for %s in %s", db.FileName, content)
		}
		delete(trailer.Tables, db.FileName)
		if trailer.Tables == nil {
			trailer.Tables = map[string]map[string]int64{}
		}
		out, err := json.Marshal(trailer)
		if err != nil {
			t.Fatal(err)
		}
		return out
	})
	rep, _ := restore(t, archive, Options{})
	step, _ := rep.Step(CodeRowCounts)
	if step.Result != Skipped || step.Counts["uncounted_databases"] != 1 || step.Counts["mismatched"] != 0 {
		t.Fatalf("row counts %+v", step)
	}
	if !rep.OK {
		t.Fatalf("report %+v", rep.Steps)
	}
}

func TestAMismatchOutranksAnUncountedDatabase(t *testing.T) {
	want := map[string]map[string]int64{"present.db": {"t": 5}}
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "present.db")
	d, err := sql.Open("sqlite", "file:"+p)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	got, counts := compareCounts(ctx, want, []string{"present.db", "other.db"}, []*sql.DB{d, d}, true)
	if got != Fail || counts["mismatched"] != 1 || counts["uncounted_databases"] != 1 {
		t.Fatalf("result %s counts %v", got, counts)
	}
}

func TestAnArchiveFromAnOlderSchemaIsAbsentNotUnreadableOrFailed(t *testing.T) {
	w := newWorld(t)
	for _, q := range []string{
		`DROP TABLE scim_tokens`,
		`DROP TABLE integration_secrets`,
		`DROP TABLE sso_providers`,
		`DROP TABLE search_fts`,
		`DROP TABLE search_docs`,
	} {
		w.exec(q)
	}
	rep, _ := restore(t, w.archive(t), Options{RequireSealed: true})
	if !rep.OK {
		t.Fatalf("report %+v", rep.Steps)
	}
	sealed, _ := rep.Step(CodeSealedValues)
	if sealed.Result != Pass || sealed.Counts["opened"] != 1 || sealed.Counts["unreadable"] != 0 || sealed.Counts["families_without_values"] != 3 {
		t.Fatalf("sealed step %+v", sealed)
	}
	if got := result(t, rep, CodeSearchIndex); got != Skipped {
		t.Fatalf("search = %s", got)
	}
}

func TestAnOlderSchemaWithNoSealedTablesSkipsTheSealedStep(t *testing.T) {
	w := newWorld(t)
	for _, q := range []string{
		`DROP TABLE scim_tokens`,
		`DROP TABLE integration_secrets`,
		`DROP TABLE sso_providers`,
		`DELETE FROM provider_accounts`,
	} {
		w.exec(q)
	}
	rep, _ := restore(t, w.archive(t), Options{RequireSealed: true})
	if !rep.OK {
		t.Fatalf("report %+v", rep.Steps)
	}
	if got := result(t, rep, CodeSealedValues); got != Skipped {
		t.Fatalf("sealed = %s", got)
	}
}

func TestASpaceWithIndexedDocumentsButNoDirectoryFailsTheRepositoriesStep(t *testing.T) {
	w := newWorld(t)
	if err := os.RemoveAll(access.SpaceDir(w.dir, workspaceID, spaceID)); err != nil {
		t.Fatal(err)
	}
	rep, _ := restore(t, w.archive(t), Options{})
	onlyFailing(t, rep, CodeRepositories, CodeBoardImages)
	step, _ := rep.Step(CodeRepositories)
	if step.Counts["missing"] != 1 || step.Counts["absent"] != 0 {
		t.Fatalf("repositories %+v", step)
	}
}

func TestASpaceWithNothingIndexedAndNoDirectoryStaysAbsent(t *testing.T) {
	w := newWorld(t)
	if err := os.RemoveAll(access.SpaceDir(w.dir, workspaceID, spaceID)); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM search_docs`)
	w.exec(`DELETE FROM whiteboard_images`)
	rep, _ := restore(t, w.archive(t), Options{})
	if !rep.OK {
		t.Fatalf("report %+v", rep.Steps)
	}
	step, _ := rep.Step(CodeRepositories)
	if step.Result != Pass || step.Counts["absent"] != 1 || step.Counts["missing"] != 0 {
		t.Fatalf("repositories %+v", step)
	}
}

func TestAWriteThroughTheVerifiersConnectionIsRefused(t *testing.T) {
	w := newWorld(t)
	if err := w.db.Close(); err != nil {
		t.Fatal(err)
	}
	ro, err := openReadOnly(filepath.Join(w.dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	var users int
	if err := ro.QueryRow(`SELECT count(*) FROM users`).Scan(&users); err != nil || users != 1 {
		t.Fatalf("read = %d, %v", users, err)
	}
	for _, q := range []string{
		`INSERT INTO users (email, name, password_hash) VALUES ('x@example.com', 'X', 'x')`,
		`DELETE FROM users`,
		`CREATE TABLE verifier_scratch (id INTEGER)`,
		`PRAGMA user_version = 7`,
	} {
		if _, err := ro.Exec(q); err == nil {
			t.Fatalf("%s was accepted on the read-only connection", q)
		}
	}
	if err := ro.QueryRow(`SELECT count(*) FROM users`).Scan(&users); err != nil || users != 1 {
		t.Fatalf("after the refused writes users = %d, %v", users, err)
	}
}

func TestAnIntegrityProblemInADatabaseIsFound(t *testing.T) {
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "x.db")
	d, err := sql.Open("sqlite", "file:"+p)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`,
		`CREATE INDEX t_v ON t (v)`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2000) INSERT INTO t (v) SELECT 'value ' || i FROM n`,
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	intact, err := openReadOnly(p)
	if err != nil {
		t.Fatal(err)
	}
	if !integrityOK(ctx, intact) {
		t.Fatal("an intact database failed its integrity check")
	}
	if err := intact.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	for i := 4096 * 3; i < 4096*4 && i < len(raw); i++ {
		raw[i] = 0xff
	}
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	damaged, err := openReadOnly(p)
	if err != nil {
		t.Fatal(err)
	}
	defer damaged.Close()
	if integrityOK(ctx, damaged) {
		t.Fatal("a damaged database passed its integrity check")
	}
}
