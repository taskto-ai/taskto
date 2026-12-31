package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/lockfile"
)

type fixture struct {
	dir     string
	server  *sql.DB
	agent   *sql.DB
	files   map[string]string
	execBit string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	f := &fixture{dir: t.TempDir(), files: map[string]string{
		"server.key":                                      "fake-server-key-material",
		"workspaces/1/spaces/1/kb.git/HEAD":               "ref: refs/heads/main\n",
		"workspaces/1/spaces/1/kb.git/objects/ab/cdef":    "\x00\x01binary\xff",
		"workspaces/1/spaces/1/kb.git/hooks/post-receive": "#!/bin/sh\n",
		"workspaces/1/spaces/2/notes/empty.md":            "",
	}, execBit: "workspaces/1/spaces/1/kb.git/hooks/post-receive"}
	for name, content := range f.files {
		p := filepath.Join(f.dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		mode := fs.FileMode(0o600)
		if name == f.execBit {
			mode = 0o700
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(f.dir, "workspaces", "1", "spaces", "3"), 0o700); err != nil {
		t.Fatal(err)
	}

	var err error
	f.server, err = db.Open(ctx, filepath.Join(f.dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.server.Close() })
	if _, err := dbtest.Migrate(ctx, f.server); err != nil {
		t.Fatal(err)
	}
	if _, err := f.server.Exec(`INSERT INTO users (email, name, password_hash) VALUES ('owner@example.com', 'Owner', 'fake-hash')`); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(f.dir, "agent"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.agent, err = sql.Open("sqlite", "file:"+filepath.Join(f.dir, "agent", "agent.db")+
		"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	if err != nil {
		t.Fatal(err)
	}
	f.agent.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = f.agent.Close() })
	for _, q := range []string{
		`CREATE TABLE events (id INTEGER PRIMARY KEY, body TEXT NOT NULL)`,
		`INSERT INTO events (body) VALUES ('first'), ('second')`,
	} {
		if _, err := f.agent.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := os.Stat(filepath.Join(f.dir, "agent", "agent.db-wal")); err != nil || info.Size() == 0 {
		t.Fatalf("agent.db-wal = %v, %v: the fixture wants uncheckpointed writes", info, err)
	}

	sock := filepath.Join(f.dir, "agent", "run", "agent.sock")
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	if len(sock) < 100 {
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(f.dir, "workspaces", "1", "spaces", "2", "link")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agent/providers.json", "agent/.tmp-123", "agent/keys/ws1-local.key"} {
		p := filepath.Join(f.dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("fake-derived"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func backup(t *testing.T, dir string) (*bytes.Buffer, Result) {
	t.Helper()
	return backupWith(t, dir, Options{})
}

func backupWith(t *testing.T, dir string, opts Options) (*bytes.Buffer, Result) {
	t.Helper()
	var buf bytes.Buffer
	res, err := Create(context.Background(), dir, "v-test", &buf, opts)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return &buf, res
}

func entries(t *testing.T, archive []byte) []string {
	t.Helper()
	var r io.Reader = bytes.NewReader(archive)
	if bytes.HasPrefix(archive, gzipMagic) {
		gz, err := gzip.NewReader(r)
		if err != nil {
			t.Fatal(err)
		}
		r = gz
	}
	tr := tar.NewReader(r)
	var names []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, hdr.Name)
	}
}

func count(t *testing.T, sqlDB *sql.DB, query string) int {
	t.Helper()
	var n int
	if err := sqlDB.QueryRow(query).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func TestBackupRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	stale := filepath.Join(f.dir, tmpPrefix+"stale")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "snapshot.db"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive, res := backup(t, f.dir)

	if want := []string{"agent/agent.db", db.FileName}; !slices.Equal(res.Databases, want) {
		t.Fatalf("databases = %v, want %v", res.Databases, want)
	}
	if res.Files != len(f.files) || !slices.Equal(res.Skipped, []string{"workspaces/1/spaces/2/link"}) {
		t.Fatalf("files = %d, skipped = %v; want %d files and the link skipped", res.Files, res.Skipped, len(f.files))
	}
	if leftovers, _ := filepath.Glob(filepath.Join(f.dir, tmpPrefix+"*")); len(leftovers) != 1 {
		t.Fatalf("the backup left %v in the data directory", leftovers)
	}
	names := entries(t, archive.Bytes())
	if names[0] != manifestName || names[len(names)-1] != endName {
		t.Fatalf("entries = %q, want the manifest first and the end last", names)
	}
	for _, n := range names {
		if strings.HasPrefix(n, tmpPrefix) || strings.HasPrefix(n, "agent/keys") || strings.HasPrefix(n, "agent/.tmp-") ||
			n == "agent/providers.json" || strings.HasSuffix(n, "-wal") || strings.HasSuffix(n, "-shm") || strings.HasSuffix(n, ".sock") || strings.HasSuffix(n, "link") {
			t.Errorf("the archive has %s", n)
		}
	}

	if _, err := f.agent.Exec(`INSERT INTO events (body) VALUES ('after the backup')`); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "restored")
	m, err := Restore(ctx, archive, dst)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if m.Format != format || m.Version != "v-test" || m.Created.IsZero() {
		t.Fatalf("manifest = %+v", m)
	}
	for _, name := range []string{manifestName, endName, removalsName} {
		if _, err := os.Stat(filepath.Join(dst, name)); !os.IsNotExist(err) {
			t.Fatalf("%s was restored into the data directory (%v)", name, err)
		}
	}

	for name, content := range f.files {
		p := filepath.Join(dst, filepath.FromSlash(name))
		got, err := os.ReadFile(p)
		if err != nil || string(got) != content {
			t.Errorf("%s = %q (%v), want %q", name, got, err, content)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		want := fs.FileMode(0o600)
		if name == f.execBit {
			want = 0o700
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s mode = %v, want %v", name, info.Mode().Perm(), want)
		}
	}
	if info, err := os.Stat(filepath.Join(dst, "workspaces", "1", "spaces", "3")); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Errorf("the empty space directory = %v, %v; want an owner-only directory", info, err)
	}
	if info, err := os.Stat(dst); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("data directory = %v, %v; want owner-only", info, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "workspaces", "1", "spaces", "2", "link")); !os.IsNotExist(err) {
		t.Errorf("the symbolic link was restored (%v)", err)
	}

	server, err := db.Open(ctx, filepath.Join(dst, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if applied, err := dbtest.Migrate(ctx, server); err != nil || len(applied) != 0 {
		t.Fatalf("migrations on the restored database = %v, %v; want none to apply", applied, err)
	}
	if n := count(t, server, `SELECT count(*) FROM users WHERE email = 'owner@example.com'`); n != 1 {
		t.Fatalf("restored users = %d, want 1", n)
	}

	agent, err := sql.Open("sqlite", filepath.Join(dst, "agent", "agent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	if n := count(t, agent, `SELECT count(*) FROM events`); n != 2 {
		t.Fatalf("restored agent events = %d, want 2", n)
	}

	again, _ := backup(t, dst)
	if _, err := Restore(ctx, again, filepath.Join(t.TempDir(), "again")); err != nil {
		t.Fatalf("restore of a backup of a restore: %v", err)
	}
}

func TestBackupWhileWriting(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if _, err := f.server.Exec(`CREATE TABLE pairs (n INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	var wg sync.WaitGroup
	var writeErr error
	wg.Go(func() {
		for i := 0; !stop.Load(); i++ {
			tx, err := f.server.BeginTx(ctx, nil)
			if err == nil {
				_, err = tx.Exec(`INSERT INTO pairs (n) VALUES (?), (?)`, i, i)
			}
			if err == nil {
				err = tx.Commit()
			}
			if err != nil {
				writeErr = err
				return
			}
		}
	})
	var archives []*bytes.Buffer
	for range 3 {
		buf, _ := backup(t, f.dir)
		archives = append(archives, buf)
	}
	stop.Store(true)
	wg.Wait()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	for i, a := range archives {
		dst := filepath.Join(t.TempDir(), fmt.Sprint(i))
		if _, err := Restore(ctx, a, dst); err != nil {
			t.Fatalf("restore %d: %v", i, err)
		}
		server, err := sql.Open("sqlite", filepath.Join(dst, db.FileName))
		if err != nil {
			t.Fatal(err)
		}
		if n := count(t, server, `SELECT count(*) FROM pairs`); n%2 != 0 {
			t.Errorf("backup %d has %d rows: a transaction was torn", i, n)
		}
		_ = server.Close()
	}
}

func TestRestoreRefusesANonEmptyDirectory(t *testing.T) {
	f := newFixture(t)
	archive, _ := backup(t, f.dir)
	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(dst, "keep"), []byte("existing data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(context.Background(), archive, dst); err == nil || !strings.Contains(err.Error(), "isn't empty") {
		t.Fatalf("Restore into a non-empty directory = %v, want refused", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "keep")); string(got) != "existing data" {
		t.Fatal("the existing file changed")
	}
	if _, err := Restore(context.Background(), bytes.NewReader(archive.Bytes()), t.TempDir()); err != nil {
		t.Fatalf("Restore into an empty directory: %v", err)
	}
}

func TestBackupAndRestoreWithTheLock(t *testing.T) {
	f := newFixture(t)
	server, err := lockfile.DataDir(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	archive, _ := backup(t, f.dir)
	if names := entries(t, archive.Bytes()); slices.Contains(names, lockfile.DataDirName) {
		t.Fatalf("the backup has the lock file: %v", names)
	}

	dst := t.TempDir()
	other, err := lockfile.DataDir(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(context.Background(), bytes.NewReader(archive.Bytes()), dst); err == nil || !strings.Contains(err.Error(), "in use by another taskto process") {
		t.Fatalf("Restore into a locked directory = %v, want refused", err)
	}
	other.Close()
	if _, err := Restore(context.Background(), bytes.NewReader(archive.Bytes()), dst); err != nil {
		t.Fatalf("Restore into a directory with only a lock file left in it: %v", err)
	}
	again, err := lockfile.DataDir(dst)
	if err != nil {
		t.Fatalf("lock after the restore: %v", err)
	}
	again.Close()
}

type entry struct {
	name     string
	typeflag byte
	body     string
	linkname string
}

func archiveOf(t *testing.T, manifest *Manifest, es ...entry) []byte {
	t.Helper()
	if manifest != nil && manifest.Format >= 2 {
		es = append(es, endOf(len(es)))
	}
	return rawArchive(t, true, manifest, es...)
}

func endOf(n int) entry {
	raw, _ := json.Marshal(end{Entries: n})
	return entry{name: endName, typeflag: tar.TypeReg, body: string(raw)}
}

func rawArchive(t *testing.T, gzipped bool, manifest *Manifest, es ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	var w io.WriteCloser = nopCloser{&buf}
	if gzipped {
		w = gzip.NewWriter(&buf)
	}
	tw := tar.NewWriter(w)
	if manifest != nil {
		raw, _ := json.Marshal(manifest)
		es = append([]entry{{name: manifestName, typeflag: tar.TypeReg, body: string(raw)}}, es...)
	}
	for _, e := range es {
		hdr := &tar.Header{Name: e.name, Typeflag: e.typeflag, Mode: 0o600, Size: int64(len(e.body)), Linkname: e.linkname}
		if e.typeflag != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Size > 0 {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRestoreRefusesBadArchives(t *testing.T) {
	ok := &Manifest{Format: format, Version: "v-test"}
	file := func(name string) entry { return entry{name: name, typeflag: tar.TypeReg, body: "x"} }
	for name, tc := range map[string]struct {
		archive []byte
		wantErr string
	}{
		"not gzip":          {[]byte("plain text"), "not a taskto.ai backup"},
		"no manifest":       {archiveOf(t, nil, file("taskto.db")), "manifest is missing"},
		"newer format":      {archiveOf(t, &Manifest{Format: format + 1}), "isn't supported"},
		"parent path":       {archiveOf(t, ok, file("../escape")), "unexpected path"},
		"nested parent":     {archiveOf(t, ok, file("spaces/../../escape")), "unexpected path"},
		"absolute path":     {archiveOf(t, ok, file("/tmp/escape")), "unexpected path"},
		"unclean path":      {archiveOf(t, ok, file("spaces//x")), "unexpected path"},
		"a second manifest": {archiveOf(t, ok, file(manifestName)), "unexpected path"},
		"no end":            {rawArchive(t, true, ok, file("a")), "its end is missing"},
		"no end, plain":     {rawArchive(t, false, ok, file("a")), "its end is missing"},
		"end counts more":   {rawArchive(t, false, ok, file("a"), endOf(2)), "counts 2 entries, but 1 came"},
		"end counts fewer":  {rawArchive(t, false, ok, file("a"), file("b"), endOf(1)), "counts 1 entries, but 2 came"},
		"after the end":     {rawArchive(t, false, ok, file("a"), endOf(1), file("b")), "after its end"},
		"gzip, counts more": {rawArchive(t, true, ok, file("a"), endOf(2)), "counts 2 entries, but 1 came"},
		"gzip, after end":   {rawArchive(t, true, ok, file("a"), endOf(1), file("b")), "after its end"},
		"format 1 plain":    {rawArchive(t, false, &Manifest{Format: 1}, file("a")), "format 1 backup is gzipped"},
		"format 1 with end": {rawArchive(t, true, &Manifest{Format: 1}, file("a"), endOf(1)), "unexpected path"},
		"symlink":           {archiveOf(t, ok, entry{name: "link", typeflag: tar.TypeSymlink, linkname: "/etc"}), "neither a file nor a directory"},
		"hard link":         {archiveOf(t, ok, entry{name: "link", typeflag: tar.TypeLink, linkname: "x"}), "neither a file nor a directory"},
		"repeated file":     {archiveOf(t, ok, file("a"), file("a")), "exists"},
		"file then dir":     {archiveOf(t, ok, file("a"), file("a/b")), "exists"},
		"corrupt database": {archiveOf(t, ok, entry{name: "taskto.db", typeflag: tar.TypeReg,
			body: string(sqliteHeader) + strings.Repeat("\xff", 4096)}), "taskto.db"},
	} {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			_, err := Restore(context.Background(), bytes.NewReader(tc.archive), filepath.Join(parent, "data"))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Restore = %v, want an error containing %q", err, tc.wantErr)

			}
			if _, err := os.Lstat(filepath.Join(parent, "escape")); !os.IsNotExist(err) {
				t.Fatal("a file was written outside the data directory")
			}
		})
	}
}

func TestRestoreRefusesATruncatedArchive(t *testing.T) {
	f := newFixture(t)
	archive, _ := backup(t, f.dir)
	cut := archive.Bytes()[:archive.Len()-20]
	if _, err := Restore(context.Background(), bytes.NewReader(cut), filepath.Join(t.TempDir(), "data")); err == nil {
		t.Fatal("a truncated archive restored without an error")
	}
}

func TestCreateNeedsADirectory(t *testing.T) {
	if _, err := Create(context.Background(), filepath.Join(t.TempDir(), "missing"), "v", io.Discard, Options{}); err == nil {
		t.Fatal("Create of a missing data directory succeeded")
	}
}

func TestAFileNamedLikeTheManifestIsSkipped(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{manifestName, endName, removalsName} {
		if err := os.WriteFile(filepath.Join(f.dir, name), []byte("not ours"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	archive, res := backup(t, f.dir)
	for _, name := range []string{manifestName, endName, removalsName} {
		if !slices.Contains(res.Skipped, name) {
			t.Errorf("skipped = %v, want %s reported", res.Skipped, name)
		}
	}
	if _, err := Restore(context.Background(), archive, t.TempDir()); err != nil {
		t.Fatalf("the backup doesn't restore: %v", err)
	}
}

func TestPlainBackupRoundTrip(t *testing.T) {
	f := newFixture(t)
	archive, res := backupWith(t, f.dir, Options{Uncompressed: true})
	if bytes.HasPrefix(archive.Bytes(), gzipMagic) {
		t.Fatal("an uncompressed backup is gzipped")
	}
	if names := entries(t, archive.Bytes()); names[0] != manifestName || names[len(names)-1] != endName {
		t.Fatalf("entries = %q, want the manifest first and the end last", names)
	}
	dst := filepath.Join(t.TempDir(), "restored")
	m, err := Restore(context.Background(), archive, dst)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if m.Format != format {
		t.Fatalf("format = %d, want %d", m.Format, format)
	}
	for name, content := range f.files {
		if got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(name))); err != nil || string(got) != content {
			t.Errorf("%s = %q (%v), want %q", name, got, err, content)
		}
	}
	if len(res.Databases) != 2 {
		t.Fatalf("databases = %v, want 2", res.Databases)
	}
}

func TestRestoreRefusesATruncatedPlainArchive(t *testing.T) {
	f := newFixture(t)
	archive, _ := backupWith(t, f.dir, Options{Uncompressed: true})
	raw := archive.Bytes()
	cuts := []int{len(raw) - 1, len(raw) / 3}
	for n := 512; n < len(raw)-1024; n += 512 {
		cuts = append(cuts, n)
	}
	for _, n := range cuts {
		if _, err := Restore(context.Background(), bytes.NewReader(raw[:n]), filepath.Join(t.TempDir(), "data")); err == nil {
			t.Fatalf("an archive cut at %d of %d bytes restored without an error", n, len(raw))
		}
	}
}

func TestRestoreReadsFormat1(t *testing.T) {
	archive := rawArchive(t, true, &Manifest{Format: 1, Version: "v-old"},
		entry{name: "spaces/", typeflag: tar.TypeDir},
		entry{name: "spaces/a.md", typeflag: tar.TypeReg, body: "kept"})
	dst := filepath.Join(t.TempDir(), "data")
	if _, err := Restore(context.Background(), bytes.NewReader(archive), dst); err != nil {
		t.Fatalf("Restore of a format 1 backup: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "spaces", "a.md")); err != nil || string(got) != "kept" {
		t.Fatalf("spaces/a.md = %q, %v", got, err)
	}
}

func TestTheCacheIsLeftOut(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"cache/dictation/model.onnx", "workspaces/1/spaces/1/cache/kept.md"} {
		p := filepath.Join(f.dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	archive, res := backup(t, f.dir)
	names := entries(t, archive.Bytes())
	for _, n := range names {
		if n == "cache/" || strings.HasPrefix(n, "cache/") {
			t.Errorf("the backup has %s", n)
		}
	}
	if !slices.Contains(names, "workspaces/1/spaces/1/cache/kept.md") {
		t.Errorf("a space's own cache/ directory was left out: %v", names)
	}
	if slices.Contains(res.Skipped, cacheDir) {
		t.Errorf("skipped = %v: the cache is left out on purpose, not reported", res.Skipped)
	}
}

func TestAFailedRestoreLeavesTheDirectoryEmpty(t *testing.T) {
	f := newFixture(t)
	archive, _ := backupWith(t, f.dir, Options{Uncompressed: true})
	raw := archive.Bytes()
	dst := filepath.Join(t.TempDir(), "data")
	if _, err := Restore(context.Background(), bytes.NewReader(raw[:len(raw)*2/3]), dst); err == nil {
		t.Fatal("a cut archive restored")
	}
	left, err := os.ReadDir(dst)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range left {
		if e.Name() != lockfile.DataDirName {
			t.Errorf("the failed restore left %s", e.Name())
		}
	}
	if _, err := Restore(context.Background(), bytes.NewReader(raw), dst); err != nil {
		t.Fatalf("restore after a failed one: %v", err)
	}
}

func TestRestoreRefusesATruncatedFormat1Archive(t *testing.T) {
	archive := rawArchive(t, true, &Manifest{Format: 1}, entry{name: "a.md", typeflag: tar.TypeReg, body: "kept"})
	for _, cut := range []int{4, 8, 20} {
		if _, err := Restore(context.Background(), bytes.NewReader(archive[:len(archive)-cut]), filepath.Join(t.TempDir(), "data")); err == nil {
			t.Fatalf("a format 1 archive cut by %d bytes restored", cut)
		}
	}
}

func TestRestoreEndsEveryLogin(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	for _, q := range []string{
		`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ('s1', 1, '2999-01-01T00:00:00Z')`,
		`INSERT INTO desktop_sign_ins (session_id, code_mac, challenge, expires_at) VALUES (1, zeroblob(32), zeroblob(32), '2999-01-01T00:00:00Z')`,
		`INSERT INTO push_subscriptions (user_id, session_id, endpoint, p256dh, auth_sealed) VALUES (1, 1, 'https://push.example/1', x'01', x'02')`,
		`INSERT INTO workspaces (name) VALUES ('Home')`,
		`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash) VALUES (1, 1, 'laptop', 't1')`,
		`INSERT INTO assistant_starts (id, token_id, revision, state) VALUES (1, 1, 'r', 'pending')`,
		`INSERT INTO assistant_batches (id, token_id, revision, state) VALUES (1, 1, 'r', 'pending')`,
		`INSERT INTO password_resets (user_id, token_hash, expires_at) VALUES (1, 'r1', '2999-01-01T00:00:00Z')`,
		`INSERT INTO login_challenges (token_hash, user_id, expires_at) VALUES ('c1', 1, '2999-01-01T00:00:00Z')`,
		`INSERT INTO invites (workspace_id, token_hash, email, role, expires_at) VALUES (1, 'i1', 'a@example.com', 'member', '2999-01-01T00:00:00Z')`,
	} {
		if _, err := f.server.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	archive, _ := backup(t, f.dir)
	dst := filepath.Join(t.TempDir(), "restored")
	if _, err := Restore(ctx, archive, dst); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	server, err := db.Open(ctx, filepath.Join(dst, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	for _, table := range loginTables {
		if n := count(t, server, `SELECT count(*) FROM `+table.name); n != 0 {
			t.Errorf("%s has %d rows after the restore, want none", table.name, n)
		}
	}
	for table, want := range map[string]int{"users": 1, "workspaces": 1, "invites": 1} {
		if n := count(t, server, `SELECT count(*) FROM `+table); n != want {
			t.Errorf("%s has %d rows after the restore, want %d", table, n, want)
		}
	}
}

func TestEveryTableThatGoesWithALoginIsClearedWithIt(t *testing.T) {
	f := newFixture(t)
	cleared := map[string]bool{}
	for _, table := range loginTables {
		cleared[table.name] = true
	}
	for _, table := range credentialTables {
		cleared[table.name] = true
	}
	rows, err := f.server.Query(`SELECT m.name, f."table" FROM sqlite_master m, pragma_foreign_key_list(m.name) f WHERE m.type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var table, parent string
		if err := rows.Scan(&table, &parent); err != nil {
			t.Fatal(err)
		}
		if cleared[parent] && !cleared[table] {
			t.Errorf("a restore clears %s and leaves the rows of %s that name it", parent, table)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreMarksTheCLIWorkersHistoryUnknown(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if _, err := f.server.Exec(`INSERT INTO cli_worker_history (worker, since) VALUES ('local', '2026-01-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.server.Exec(`UPDATE users SET created_at = '2999-01-01T00:00:00.000Z'`); err != nil {
		t.Fatal(err)
	}
	archive, _ := backup(t, f.dir)
	dst := filepath.Join(t.TempDir(), "restored")
	if _, err := Restore(ctx, archive, dst); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	server, err := db.Open(ctx, filepath.Join(dst, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	var since string
	if err := server.QueryRow(`SELECT since FROM cli_worker_history WHERE worker = 'unknown'`).Scan(&since); err != nil {
		t.Fatalf("no unknown history after the restore: %v", err)
	}
	var created string
	if err := server.QueryRow(`SELECT max(created_at) FROM users`).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if created != "2999-01-01T00:00:00.000Z" {
		t.Fatalf("fixture: newest account made %s", created)
	}
	if since < created {
		t.Errorf("unknown since %s, before the backup's newest account (%s)", since, created)
	}
	if n := count(t, server, `SELECT count(*) FROM cli_worker_history WHERE worker = 'local'`); n != 1 {
		t.Error("the restore dropped the known history")
	}
}

func TestARestoreEndsWorkThatStartsWithoutItsOwner(t *testing.T) {
	f := newFixture(t)
	for _, q := range []string{
		`INSERT INTO workspaces (name) VALUES ('One')`,
		`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) SELECT w.id, u.id, 9, 'Chat' FROM workspaces w, users u LIMIT 1`,
		`INSERT INTO unattended_turns (kind, item, turn, conversation_id, workspace_id, user_id, account, login, cli, model, state, submission, created_at)
			SELECT 'errand', '1', 'c1-t1', id, workspace_id, owner_id, 'claude.1', 1, 'claude', 'default', 'claimed', 'sent', 1 FROM conversations LIMIT 1`,
	} {
		if _, err := f.server.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	archive, _ := backup(t, f.dir)
	const unknown = `SELECT count(*) FROM unattended_turns WHERE launches > 0 AND stop_reason = 'effects_unknown'`
	dst := t.TempDir()
	seen := 0
	if _, err := RestoreWith(t.Context(), bytes.NewReader(archive.Bytes()), dst, nil, func(ctx context.Context, tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, unknown).Scan(&seen); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE conversations SET title = 'ended by its feature'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if seen != 1 {
		t.Fatalf("the feature's step saw %d rows of work that may have run", seen)
	}
	restored, err := open(filepath.Join(dst, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { restored.Close() })
	if n := count(t, restored, unknown); n != 1 {
		t.Fatal("the restored work can start again")
	}
	if n := count(t, restored, `SELECT count(*) FROM conversations WHERE title = 'ended by its feature'`); n != 1 {
		t.Fatal("the feature's own step didn't run")
	}

	failing := t.TempDir()
	if _, err := RestoreWith(t.Context(), bytes.NewReader(archive.Bytes()), failing, nil, func(context.Context, *sql.Tx) error { return errors.New("no") }); err == nil {
		t.Fatal("a restore went on after a feature couldn't end its work")
	}
}

func TestARestoreReadsABackupFromBeforeUnattendedTurns(t *testing.T) {
	f := newFixture(t)
	if _, err := f.server.Exec(`DROP TABLE unattended_turns`); err != nil {
		t.Fatal(err)
	}
	archive, _ := backup(t, f.dir)
	if _, err := Restore(t.Context(), archive, t.TempDir()); err != nil {
		t.Fatal(err)
	}
}

func TestARestoreDoesNotTrustTheWorkersFoldersItWasMadeWith(t *testing.T) {
	f := newFixture(t)
	for _, q := range []string{
		`INSERT INTO workspaces (name) VALUES ('Home')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (1, 1, 1, 1)`,
		`INSERT INTO cli_file_copies (conversation_id, space_id, generation, folder, base_commit, ready) VALUES (1, 1, 1, 'Team', 'c', 1)`,
	} {
		if _, err := f.server.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	archive, _ := backup(t, f.dir)
	server := restoredServer(t, archive)
	if n := count(t, server, `SELECT count(*) FROM cli_file_copies`); n != 1 {
		t.Fatalf("%d rows after the restore: the folder on the worker would be forgotten", n)
	}
	if n := count(t, server, `SELECT count(*) FROM cli_file_copies WHERE ready <> 0`); n != 0 {
		t.Fatal("a restored row is ready: what the newer folder on the worker lacks would be deleted from the space")
	}
}

func TestARestoreKeepsTheIDsOfDeletedConversationsRetired(t *testing.T) {
	f := newFixture(t)
	for _, q := range []string{
		`INSERT INTO workspaces (name) VALUES ('Home')`,
		`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (1, 1, 1, 1), (9, 1, 1, 2)`,
		`DELETE FROM conversations WHERE id = 9`,
	} {
		if _, err := f.server.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	archive, _ := backup(t, f.dir)
	if next := count(t, restoredServer(t, archive), `SELECT id FROM next_conversation`); next != 10 {
		t.Fatalf("after a restore the next conversation gets id %d, want 10", next)
	}
}

func restoredServer(t *testing.T, archive io.Reader) *sql.DB {
	t.Helper()
	ctx := context.Background()
	dst := filepath.Join(t.TempDir(), "restored")
	if _, err := Restore(ctx, archive, dst); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	server, err := db.Open(ctx, filepath.Join(dst, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return server
}

func TestRestoreRevokesSCIMTokensAndDirectoryConnectionsAndAuditsEachWorkspace(t *testing.T) {
	f := newFixture(t)
	for _, q := range []string{
		`INSERT INTO workspaces (name) VALUES ('Home'), ('Other'), ('Third')`,
		`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin'), (2, 1, 'admin'), (3, 1, 'admin')`,
		`INSERT INTO scim_tokens (workspace_id, token_id, sealed, created_at) VALUES (1, '0123456789abcdef', x'01', '2026-01-01T00:00:00Z'), (2, 'fedcba9876543210', x'02', '2026-01-01T00:00:00Z')`,
		`INSERT INTO directory_connections (workspace_id, provider, connection_id, client_id, sealed_client_secret, sealed_refresh_token, connected_by)
			VALUES (2, 'google', 'c1', 'client-id', x'03', x'04', 1), (3, 'google', 'c2', 'client-id', x'05', x'06', 1)`,
	} {
		if _, err := f.server.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	archive, _ := backup(t, f.dir)
	server := restoredServer(t, archive)

	for _, table := range []string{"scim_tokens", "directory_connections"} {
		if n := count(t, server, `SELECT count(*) FROM `+table); n != 0 {
			t.Errorf("%s has %d rows after the restore, want none", table, n)
		}
	}
	rows, err := server.Query(`SELECT action, workspace_id, target_type, target_id, details, coalesce(actor_id, 0), actor_kind FROM audit_events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var action, targetType, details, kind string
		var workspace, target, actor int64
		if err := rows.Scan(&action, &workspace, &targetType, &target, &details, &actor, &kind); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%s:%d:%s:%d:%s:%d:%s", action, workspace, targetType, target, details, actor, kind))
	}
	want := []string{
		"scim_token_revoked:1:workspace:1:{}:0:user",
		"scim_token_revoked:2:workspace:2:{}:0:user",
		`directory_disconnected:2:workspace:2:{"provider":"google"}:0:user`,
		`directory_disconnected:3:workspace:3:{"provider":"google"}:0:user`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("audit rows %q, want %q", got, want)
	}
	for table, want := range map[string]int{"users": 1, "workspaces": 3, "memberships": 3} {
		if n := count(t, server, `SELECT count(*) FROM `+table); n != want {
			t.Errorf("%s has %d rows after the restore, want %d", table, n, want)
		}
	}
}

func TestRestoreLeavesAWorkspaceWithoutCredentialsUnaudited(t *testing.T) {
	f := newFixture(t)
	if _, err := f.server.Exec(`INSERT INTO workspaces (name) VALUES ('Home')`); err != nil {
		t.Fatal(err)
	}
	archive, _ := backup(t, f.dir)
	server := restoredServer(t, archive)
	if n := count(t, server, `SELECT count(*) FROM audit_events WHERE action IN ('scim_token_revoked', 'directory_disconnected')`); n != 0 {
		t.Errorf("%d events for credentials nobody held", n)
	}
}

func TestRestoreReadsABackupFromBeforeSCIMAndDirectorySync(t *testing.T) {
	f := newFixture(t)
	for _, q := range []string{`DROP TABLE scim_tokens`, `DROP TABLE directory_connections`} {
		if _, err := f.server.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	archive, _ := backup(t, f.dir)
	dst := filepath.Join(t.TempDir(), "restored")
	if _, err := Restore(context.Background(), archive, dst); err != nil {
		t.Fatalf("Restore: %v", err)
	}
}

func trailerOf(t *testing.T, archive []byte) []byte {
	t.Helper()
	tr := tar.NewReader(bytes.NewReader(archive))
	for {
		hdr, err := tr.Next()
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Name == endName {
			raw, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			return raw
		}
	}
}

func TestTheTrailerCarriesTheRowCountsOfEveryDatabase(t *testing.T) {
	f := newFixture(t)
	archive, res := backupWith(t, f.dir, Options{Uncompressed: true})
	raw := trailerOf(t, archive.Bytes())
	var trailer end
	if err := json.Unmarshal(raw, &trailer); err != nil {
		t.Fatal(err)
	}
	if got := trailer.Tables[db.FileName]["users"]; got != 1 {
		t.Fatalf("users counted as %d in %s", got, raw)
	}
	for _, name := range res.Databases {
		if _, ok := trailer.Tables[name]; !ok {
			t.Fatalf("no row counts for %s in %s", name, raw)
		}
	}
	var older struct {
		Entries int `json:"entries"`
	}
	if err := json.Unmarshal(raw, &older); err != nil || older.Entries != trailer.Entries {
		t.Fatalf("a reader that only knows the entry count reads %+v, %v", older, err)
	}
	if _, err := Restore(context.Background(), bytes.NewReader(archive.Bytes()), filepath.Join(t.TempDir(), "restored")); err != nil {
		t.Fatalf("Restore: %v", err)
	}
}

func TestABackupFailsWhenTheRowsOfADatabaseCannotBeCounted(t *testing.T) {
	f := newFixture(t)
	failing := errors.New("count failed")
	counted := 0
	previous := countDatabaseRows
	countDatabaseRows = func(ctx context.Context, p string) (map[string]int64, error) {
		counted++
		return nil, failing
	}
	t.Cleanup(func() { countDatabaseRows = previous })
	var buf bytes.Buffer
	_, err := Create(context.Background(), f.dir, "v-test", &buf, Options{Uncompressed: true})
	if !errors.Is(err, failing) {
		t.Fatalf("Create = %v, want the counting error", err)
	}
	if counted == 0 {
		t.Fatal("the rows were not counted")
	}
	if leftovers, _ := filepath.Glob(filepath.Join(f.dir, tmpPrefix+"*")); len(leftovers) > 0 {
		t.Fatalf("the working directory was left behind: %v", leftovers)
	}
}
