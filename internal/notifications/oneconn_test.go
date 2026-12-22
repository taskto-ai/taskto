package notifications_test

import (
	"context"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/notifications"
)

func TestAnInstantMailAndADigestAreSentOnAPoolOfOneConnection(t *testing.T) {
	w := newMailWorld(t)
	ctx := context.Background()
	w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindCardAssigned: "instant"}})
	w.assign("Now", w.bob)
	dbtest.OnOneConnection(t, w.db, func() { w.svc.DrainEmailOnce(ctx) })
	w.choose(w.bob, map[string]any{
		"kinds":  map[string]string{notifications.KindCardAssigned: "digest"},
		"digest": map[string]any{"hour": 8, "timezone": "UTC"},
	})
	w.assign("Later", w.bob)
	dbtest.OnOneConnection(t, w.db, func() {
		w.later(26 * time.Hour)
		w.sched.RunDue(ctx)
	})
	if msgs := w.box.messages(); len(msgs) != 2 {
		t.Fatalf("%d mails, want an instant one and a digest", len(msgs))
	}
}
