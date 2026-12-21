package dbtest_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func open(t *testing.T) *sql.DB {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func schema(t *testing.T, d *sql.DB) string {
	t.Helper()
	rows, err := d.Query(`SELECT type, name, sql FROM sqlite_master ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var kind, name string
		var def sql.NullString
		if err := rows.Scan(&kind, &name, &def); err != nil {
			t.Fatal(err)
		}
		b.WriteString(kind + "|" + name + "|" + def.String + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func rowCounts(t *testing.T, d *sql.DB) string {
	t.Helper()
	rows, err := d.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, n := range tables {
		var c int
		if err := d.QueryRow(`SELECT count(*) FROM "` + n + `"`).Scan(&c); err != nil {
			t.Fatal(err)
		}
		b.WriteString(n + "=" + strconv.Itoa(c) + "|")
	}
	return b.String()
}

func TestMigrateGivesTheSchemaAndRecordsOfTheRealMigrations(t *testing.T) {
	ctx := context.Background()
	restored := open(t)
	applied, err := dbtest.Migrate(ctx, restored)
	if err != nil {
		t.Fatal(err)
	}
	again, err := db.Migrate(ctx, restored)
	if err != nil || len(again) != 0 {
		t.Fatalf("a restored database must have every migration recorded: applied %v, err %v", again, err)
	}
	migrated := open(t)
	want, err := db.Migrate(ctx, migrated)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(applied, want) {
		t.Fatalf("applied names differ: %v vs %v", applied, want)
	}
	if schema(t, restored) != schema(t, migrated) {
		t.Fatal("the restored schema differs from the migrated one")
	}
	if rowCounts(t, restored) != rowCounts(t, migrated) {
		t.Fatal("the restored rows differ from the migrated ones")
	}
}

func TestMigrateKeepsADatabaseInWriteAheadModeWithForeignKeys(t *testing.T) {
	d := open(t)
	if _, err := dbtest.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	var mode string
	if err := d.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal mode %q, err %v", mode, err)
	}
	var fk int
	if err := d.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys %d, err %v", fk, err)
	}
}

func TestMigrateOfADatabaseThatAlreadyHasTablesRunsTheRealMigrations(t *testing.T) {
	ctx := context.Background()
	d := open(t)
	if _, err := d.Exec(`CREATE TABLE already_here (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO already_here (id) VALUES (1)`); err != nil {
		t.Fatalf("a database that wasn't empty must keep its tables: %v", err)
	}
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil || n == 0 {
		t.Fatalf("migrations recorded %d, err %v", n, err)
	}
}

func TestEachRestoredDatabaseIsItsOwn(t *testing.T) {
	ctx := context.Background()
	a, b := open(t), open(t)
	for _, d := range []*sql.DB{a, b} {
		if _, err := dbtest.Migrate(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Exec(`CREATE TABLE only_in_a (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Exec(`INSERT INTO only_in_a (id) VALUES (1)`); err == nil {
		t.Fatal("a table made in one restored database showed in another")
	}
}

func TestMigrateRestoresADatabaseOpenedWithHooks(t *testing.T) {
	ctx := context.Background()
	d, err := db.OpenHooked(ctx, filepath.Join(t.TempDir(), db.FileName), &db.Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	again, err := db.Migrate(ctx, d)
	if err != nil || len(again) != 0 {
		t.Fatalf("applied %v, err %v", again, err)
	}
}

func TestMigrateRestoresADatabaseOpenedCounted(t *testing.T) {
	ctx := context.Background()
	d, err := db.OpenCounted(ctx, filepath.Join(t.TempDir(), db.FileName), func() {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	again, err := db.Migrate(ctx, d)
	if err != nil || len(again) != 0 {
		t.Fatalf("applied %v, err %v", again, err)
	}
}

func installation(t *testing.T, d *sql.DB) string {
	t.Helper()
	var id string
	if err := d.QueryRow(`SELECT installation FROM cli_installation`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestEachRestoredDatabaseHasItsOwnInstallation(t *testing.T) {
	ctx := context.Background()
	a, b := open(t), open(t)
	for _, d := range []*sql.DB{a, b} {
		if _, err := dbtest.Migrate(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	first := installation(t, a)
	if first == "" || first == installation(t, b) {
		t.Fatalf("two databases share the installation %q", first)
	}
	if _, err := dbtest.Migrate(ctx, a); err != nil {
		t.Fatal(err)
	}
	if installation(t, a) != first {
		t.Fatal("migrating a restored database again changed its installation")
	}
}

type fileSettings struct {
	userVersion, applicationID, pageSize int
	journalMode, encoding                string
}

func settingsOf(t *testing.T, d *sql.DB) fileSettings {
	t.Helper()
	var s fileSettings
	for query, dest := range map[string]any{
		`PRAGMA user_version`:   &s.userVersion,
		`PRAGMA application_id`: &s.applicationID,
		`PRAGMA page_size`:      &s.pageSize,
		`PRAGMA journal_mode`:   &s.journalMode,
		`PRAGMA encoding`:       &s.encoding,
	} {
		if err := d.QueryRow(query).Scan(dest); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func plainFile(t *testing.T, statements ...string) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = d.Close() })
	for _, stmt := range statements {
		if _, err := d.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestMigrateKeepsEachSettingOfAnEmptyDatabaseFileAsTheRealMigrationDoes(t *testing.T) {
	cases := []struct {
		name       string
		statements []string
		changed    func(fileSettings) bool
	}{
		{"user_version", []string{`PRAGMA journal_mode = WAL`, `PRAGMA user_version = 578`}, func(s fileSettings) bool { return s.userVersion == 578 }},
		{"application_id", []string{`PRAGMA journal_mode = WAL`, `PRAGMA application_id = 127`}, func(s fileSettings) bool { return s.applicationID == 127 }},
		{"page_size", []string{`PRAGMA page_size = 8192`, `VACUUM`, `PRAGMA journal_mode = WAL`}, func(s fileSettings) bool { return s.pageSize == 8192 }},
		{"journal_mode", []string{`PRAGMA user_version = 0`}, func(s fileSettings) bool { return s.journalMode == "delete" }},
		{"encoding", []string{`PRAGMA encoding = 'UTF-16le'`, `PRAGMA journal_mode = WAL`}, func(s fileSettings) bool { return s.encoding == "UTF-16le" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			real, restored := plainFile(t, c.statements...), plainFile(t, c.statements...)
			if _, err := db.Migrate(ctx, real); err != nil {
				t.Fatal(err)
			}
			if _, err := dbtest.Migrate(ctx, restored); err != nil {
				t.Fatal(err)
			}
			got, want := settingsOf(t, restored), settingsOf(t, real)
			if got != want {
				t.Fatalf("settings after dbtest.Migrate %+v, after db.Migrate %+v", got, want)
			}
			if !c.changed(got) {
				t.Fatalf("the setting under test was not kept: %+v", got)
			}
		})
	}
}

func TestMigrateReadsTheTemplateFromADirectoryNamedWithQueryCharacters(t *testing.T) {
	for _, name := range []string{"cache?name=1", "100%25 #1"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TMPDIR", filepath.Join(t.TempDir(), name))
			if err := os.MkdirAll(os.Getenv("TMPDIR"), 0o700); err != nil {
				t.Fatal(err)
			}
			d := open(t)
			if _, err := dbtest.Migrate(context.Background(), d); err != nil {
				t.Fatal(err)
			}
			var n int
			if err := d.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil || n == 0 {
				t.Fatalf("migrations recorded %d, err %v", n, err)
			}
		})
	}
}
