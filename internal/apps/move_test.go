package apps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/recordstore"
)

func TestTheMoveDeclaresEachAppAsItsCollectionDoes(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	templates, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	defs := map[string]Definition{"example": example(t), "capture": captureDefinition(t, `[
		{"name": "title", "type": "string", "required": true, "max_length": 20},
		{"name": "note", "type": "string"},
		{"name": "amount", "type": "number", "min": 0.5, "max": 99.5},
		{"name": "count", "type": "number", "required": true},
		{"name": "huge", "type": "number", "min": -1e300, "max": 9007199254740991},
		{"name": "beyond", "type": "number", "min": 2, "max": 1e20},
		{"name": "done", "type": "boolean"},
		{"name": "day", "type": "date"},
		{"name": "hour", "type": "time"},
		{"name": "kind", "type": "choice", "options": ["a", "b"]},
		{"name": "photos", "type": "attachment", "max_files": 3},
		{"name": "pic", "type": "attachment"},
		{"name": "place", "type": "location", "capture": "submit"},
		{"name": "signed", "type": "signature"},
		{"name": "code", "type": "barcode", "format": "ean_13", "max_length": 30},
		{"name": "created_at", "type": "string"}
	]`)}
	for _, tpl := range templates {
		defs[tpl.ID] = tpl.Definition
	}
	apps := map[int64]Collection{}
	for name, def := range defs {
		checked, err := def.Check()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, err := json.Marshal(checked)
		if err != nil {
			t.Fatal(err)
		}
		res, err := w.e.db.ExecContext(ctx, `INSERT INTO apps (space_id, name, definition, created_by) VALUES (?, ?, ?, ?)`,
			w.shared.ID, name, string(raw), w.alice.id)
		if err != nil {
			t.Fatal(err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		apps[id] = checked.Collection
	}
	move, err := os.ReadFile(filepath.Join("..", "db", "migrations", "0155_apps_records_move.sql"))
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(string(move), "INSERT INTO record_collections (")
	end := strings.Index(string(move), "ORDER BY a.id;")
	if start < 0 || end < start {
		t.Fatal("the move's declaration statement is not where it was")
	}
	tx, err := w.e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM record_collections WHERE app_id IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, string(move[start:end])); err != nil {
		t.Fatal(err)
	}
	for id, c := range apps {
		var raw string
		if err := tx.QueryRowContext(ctx, `SELECT declaration FROM record_collections WHERE app_id = ?`, id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var got recordstore.Declaration
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatalf("app %d: %v", id, err)
		}
		if want := normalized(t, c.Declaration()); !reflect.DeepEqual(normalized(t, got), want) {
			t.Errorf("app %d: the move declares\n%s\nthe app declares\n%s", id, raw, mustJSON(t, c.Declaration()))
		}
	}
}

func normalized(t *testing.T, d recordstore.Declaration) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(mustJSON(t, d)), &v); err != nil {
		t.Fatal(err)
	}
	return v
}
