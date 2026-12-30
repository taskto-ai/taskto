package agenttools

import (
	"encoding/json"
	"testing"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/schedule"
)

func TestReminderToolCanOnlyScheduleTheCurrentOwnersChat(t *testing.T) {
	w := newWorld(t)
	svc := conversations.New(w.db, nil)
	t.Cleanup(func() { _ = svc.Close(t.Context()) })
	w.tools.SetConversations(svc)
	sch := schedule.New(w.db, w.tools.o.Access, schedule.Options{})
	if err := svc.EnableSettling(sch); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(time.Hour).UTC().Truncate(time.Second).Format(time.RFC3339)
	args := map[string]any{"at": at}
	if out := w.ok(w.aliceConv, "remind_me", args); out["at"] != at {
		t.Fatal(out)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []Caller{{Workspace: w.one, User: w.bob, Conversation: w.aliceConv}, {Workspace: w.one, User: w.alice, Conversation: w.aliceConv, Token: "client"}} {
		if _, err := w.tools.Call(t.Context(), c, "remind_me", raw); err == nil {
			t.Fatal("accepted another user or a token")
		}
	}
	if got := w.insert("SELECT count(*) FROM scheduled_jobs WHERE kind='conversation.reminder' AND user_id=? AND dedupe_key=CAST(? AS TEXT)", w.alice, w.aliceConv); got != 1 {
		t.Fatal(got)
	}
}
