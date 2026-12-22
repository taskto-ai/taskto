package serversettings

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/serverkey"
)

type world struct {
	t      *testing.T
	db     *sql.DB
	key    *serverkey.Key
	setup  int64
	op     int64
	admin  int64
	member int64
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	sqlDB, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: sqlDB, key: key}
	user := func(email string) int64 {
		return w.exec(`INSERT INTO users (email, name, password_hash) VALUES (?, ?, 'x')`, email, email)
	}
	w.op, w.admin, w.member = user("op@example.com"), user("admin@example.com"), user("member@example.com")
	w.setup = w.exec(`INSERT INTO workspaces (name, is_setup) VALUES ('Home', 1)`)
	other := w.exec(`INSERT INTO workspaces (name) VALUES ('Other')`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.setup, w.op)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.setup, w.member)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, other, w.admin)
	return w
}

func (w *world) exec(q string, args ...any) int64 {
	w.t.Helper()
	res, err := w.db.Exec(q, args...)
	if err != nil {
		w.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (w *world) count(q string, args ...any) int {
	w.t.Helper()
	var n int
	var err error
	dbtest.Apart(func() { err = w.db.QueryRow(q, args...).Scan(&n) })
	if err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) events() int {
	return w.count(`SELECT count(*) FROM audit_events WHERE action = 'server_setting_changed'`)
}

func (w *world) rows() int { return w.count(`SELECT count(*) FROM server_settings`) }

func host(t *testing.T, args []string, env map[string]string) config.Config {
	t.Helper()
	cfg, err := config.Load(args, func(k string) string { return env[k] }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func editable(names ...string) []Descriptor {
	descs := Registry()
	for i := range descs {
		descs[i].Editable = descs[i].Guarded || slices.Contains(names, descs[i].Name)
		descs[i].RestartRequired = true
	}
	return append(descs, Descriptor{Name: "test_secret", Group: GroupEmail, Secret: true, ScreenOnly: true, Editable: true, RestartRequired: true})
}

func (w *world) service(cfg config.Config, names ...string) *Service {
	w.t.Helper()
	s, err := New(w.db, w.key, cfg, Options{Descriptors: editable(names...), Now: func() time.Time { return time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC) }})
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

func find(t *testing.T, s *Service, name string) Setting {
	t.Helper()
	list, err := s.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list.Settings {
		if item.Name == name {
			return item
		}
	}
	t.Fatalf("%s isn't listed", name)
	return Setting{}
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}
