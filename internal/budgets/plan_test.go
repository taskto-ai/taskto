package budgets

import (
	"context"
	"strings"
	"testing"
)

func TestTheEffectiveCapsReadEachPersonsCapByTheIndexNeverByAScan(t *testing.T) {
	w := newWorld(t)
	rows, err := w.db.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+effectiveCapsSQL, w.ws, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	keyed := 0
	for _, step := range plan {
		if strings.Contains(step, "usage_budgets") && !strings.Contains(step, "<expr>=?") {
			t.Errorf("a cap is read without the person's key: %q in %v", step, plan)
		}
		if strings.Contains(step, "usage_budgets_person (workspace_id=? AND <expr>=?)") {
			keyed++
		}
	}
	if keyed != 3 {
		t.Errorf("%d keyed reads of usage_budgets, want 3: %v", keyed, plan)
	}
}
