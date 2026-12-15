package export

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/recordstore"
)

func zipped(t *testing.T, ex *run) map[string][]byte {
	t.Helper()
	var buf bytes.Buffer
	if err := ex.write(t.Context(), &buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name], err = io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestTheExportsCarryTheRecordCollectionsTheCallerReads(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	sqlDB, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	scalar := func(q string, args ...any) int64 {
		t.Helper()
		var v int64
		if err := sqlDB.QueryRow(q, args...).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	ws := scalar(`INSERT INTO workspaces (name) VALUES ('W') RETURNING id`)
	member := func(name, role string) int64 {
		id := scalar(`INSERT INTO users (email, name, password_hash) VALUES (?, ?, 'x') RETURNING id`, name+"@example.com", name)
		scalar(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, ?) RETURNING user_id`, ws, id, role)
		return id
	}
	admin, carol := member("admin", "admin"), member("carol", "member")
	team := scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, ws)
	for _, u := range []int64{admin, carol} {
		scalar(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor') RETURNING space_id`, team, u)
	}
	spaces := access.New(sqlDB, nil)
	store := recordstore.New(sqlDB, spaces)
	place := func(who, id int64) recordstore.Place {
		sp, err := spaces.Check(ctx, who, id)
		if err != nil {
			t.Fatal(err)
		}
		return recordstore.Place{Space: sp}
	}
	shared := place(carol, team)
	private := place(carol, scalar(`SELECT id FROM spaces WHERE kind = 'private' AND owner_id = ?`, carol))
	decl, err := recordstore.ParseDeclaration([]byte(`{"scope": "own", "fields": {"number": {"type": "string"}, "pin": {"type": "string", "writeOnly": true}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []recordstore.Place{shared, private} {
		if _, err := store.Declare(ctx, carol, at, "invoices", decl); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Records().Create(ctx, recordstore.Actor{ID: carol, Via: recordstore.ViaAPI}, at, "invoices",
			map[string]any{"number": "C-1", "pin": "1234"}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Records().Create(ctx, recordstore.Actor{ID: admin, Via: recordstore.ViaAPI}, shared, "invoices",
		map[string]any{"number": "A-1", "pin": "9"}, ""); err != nil {
		t.Fatal(err)
	}
	svc := New(sqlDB, spaces, knowledge.New(dir, knowledge.Options{}), boards.New(sqlDB, spaces), apps.New(sqlDB, spaces), nil, nil, Options{}).WithRecords(store)

	personal, err := svc.prepare(ctx, auth.User{ID: carol, Name: "carol", Email: "carol@example.com"}, auth.Membership{WorkspaceID: ws, WorkspaceName: "W"})
	if err != nil {
		t.Fatal(err)
	}
	files := zipped(t, personal)
	var mine collectionsFile
	if err := json.Unmarshal(files["collections.json"], &mine); err != nil {
		t.Fatalf("the personal export's collections.json: %v (%v)", err, keys(files))
	}
	if len(mine.Collections) != 1 || len(mine.Collections[0].Records) != 1 || mine.Collections[0].Records[0].Data["pin"] != "1234" {
		t.Fatalf("the personal export: %+v", mine)
	}
	if personal.mf.Counts["collections"] != 1 || personal.mf.Counts["collection_records"] != 1 {
		t.Fatalf("the personal manifest: %+v", personal.mf.Counts)
	}

	whole, err := svc.prepareWorkspace(ctx, auth.User{ID: admin, Name: "admin", Email: "admin@example.com"}, auth.Membership{WorkspaceID: ws, WorkspaceName: "W"})
	if err != nil {
		t.Fatal(err)
	}
	files = zipped(t, whole)
	var name string
	for n := range files {
		if strings.HasSuffix(n, "/collections.json") {
			name = n
		}
	}
	var team1 collectionsFile
	if err := json.Unmarshal(files[name], &team1); err != nil {
		t.Fatalf("the workspace export's collections.json: %v (%v)", err, keys(files))
	}
	if !strings.HasPrefix(name, "spaces/") || len(team1.Collections) != 1 || len(team1.Collections[0].Records) != 1 {
		t.Fatalf("the workspace export, %s: %+v", name, team1)
	}
	if r := team1.Collections[0].Records[0]; r.Data["number"] != "A-1" || r.Data["pin"] != "9" {
		t.Fatalf("the admin's export carries another's row of an own collection, or hides a manager's field: %+v", r)
	}
	for n := range files {
		if strings.Contains(n, "private") && strings.HasSuffix(n, "collections.json") {
			t.Fatalf("the workspace export holds a private space's collections: %s", n)
		}
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
