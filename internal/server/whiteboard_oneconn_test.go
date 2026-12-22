package server

import (
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestASaveAfterAnUnfinishedOneRunsOnAPoolOfOneConnection(t *testing.T) {
	w := newWBStack(t)
	w.kb.SetSpaceCheck(access.SpaceRowCheck(w.sqlDB))
	const path = "plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, path)
	w.draw(w.bob.cookie, w.team, path, "a")
	w.exec(`CREATE TRIGGER the_row_was_not_finished AFTER UPDATE ON whiteboards
		WHEN OLD.pending_version <> '' BEGIN SELECT RAISE(ABORT, 'boom'); END`)
	w.save()
	w.exec(`DROP TRIGGER the_row_was_not_finished`)
	w.draw(w.bob.cookie, w.team, path, "b")
	dbtest.OnOneConnection(t, w.sqlDB, w.save)
	if got := w.content(w.bob.cookie, w.team, path); wbIDs(got) != "a,b" {
		t.Fatalf("the save wrote %s", wbIDs(got))
	}
	if n := w.count(`SELECT count(*) FROM whiteboard_ops`) + w.count(`SELECT count(*) FROM whiteboards WHERE pending_version <> ''`); n != 0 {
		t.Fatalf("%d ops or marks are left", n)
	}
}
