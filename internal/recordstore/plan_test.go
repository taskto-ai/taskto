package recordstore

import (
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/retention"
)

func TestTheDeletedRecordSweepsKeepTheUpperBoundOnTheDeletedIndex(t *testing.T) {
	w := newWorld(t)
	at := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	cutoffs := retention.Resolve(retention.Decision{Keep: 90 * 24 * time.Hour}, []retention.SpaceWindow{
		{Space: 1, Generation: 1, Keep: 30 * 24 * time.Hour, ChangedAt: at, Version: 1, Finished: 1},
	}, at)
	for query, args := range map[string][]any{countDeletedSQL: cutoffs.QueryArgs(), expiredIDsSQL: cutoffs.QueryArgs(10)} {
		rows, err := w.db.Query(`EXPLAIN QUERY PLAN `+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(plan, "\n"), "records_deleted (deleted_at>? AND deleted_at<?)") {
			t.Fatalf("the plan reads every deleted record instead of the range below the latest cutoff: %v", plan)
		}
	}
}
