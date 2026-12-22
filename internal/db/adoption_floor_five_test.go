package db

import (
	"path/filepath"
	"testing"
)

func TestTheAdoptionFloorIsFiveAndTheMinutesPerTurnAreDropped(t *testing.T) {
	ctx := t.Context()
	sqlDB := open(t, filepath.Join(t.TempDir(), FileName))
	if _, err := migrate(ctx, sqlDB, upTo(t, 369)); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO workspaces (id, name) VALUES (1, 'Three'), (2, 'Four with minutes'), (3, 'Nine with minutes'), (4, 'Seven'), (5, 'Untouched')`,
		`INSERT INTO adoption_settings (workspace_id, min_group_size, minutes_per_turn, version) VALUES
			(1, 3, NULL, 1), (2, 4, 6, 3), (3, 9, 12, 2), (4, 7, NULL, 5)`,
	} {
		if _, err := sqlDB.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := migrate(ctx, sqlDB, upTo(t, 370)); err != nil {
		t.Fatal(err)
	}
	want := map[int64][2]int64{1: {5, 2}, 2: {5, 4}, 3: {9, 3}, 4: {7, 5}}
	rows, err := sqlDB.QueryContext(ctx, `SELECT workspace_id, min_group_size, version FROM adoption_settings ORDER BY workspace_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[int64][2]int64{}
	for rows.Next() {
		var ws, size, version int64
		if err := rows.Scan(&ws, &size, &version); err != nil {
			t.Fatal(err)
		}
		got[ws] = [2]int64{size, version}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	for ws, w := range want {
		if got[ws] != w {
			t.Errorf("workspace %d: size and version %v, want %v", ws, got[ws], w)
		}
	}
	for _, size := range []int64{3, 4, 1001} {
		if _, err := sqlDB.ExecContext(ctx, `UPDATE adoption_settings SET min_group_size = ? WHERE workspace_id = 4`, size); err == nil {
			t.Errorf("a group size of %d was stored", size)
		}
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO adoption_settings (workspace_id, min_group_size, minutes_per_turn) VALUES (5, 5, 6)`); err == nil {
		t.Error("the minutes per turn are still a column")
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO adoption_settings (workspace_id) VALUES (5)`); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM workspaces WHERE id = 5`); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM adoption_settings WHERE workspace_id = 5`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("a row outlived its workspace: %d, %v", left, err)
	}
}
