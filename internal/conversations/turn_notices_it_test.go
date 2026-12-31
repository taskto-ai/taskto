package conversations

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

func (f *failedConversation) sends(content, request string) agentrt.SettledRun {
	f.e.t.Helper()
	reply := decode[SendReply](f.e.t, f.owner.expect(http.StatusAccepted, http.MethodPost, f.base()+"/messages",
		map[string]string{"content": content, "request_id": request}))
	return f.settled(reply.SubmissionID)
}

func (f *failedConversation) settled(submission int64) agentrt.SettledRun {
	f.e.t.Helper()
	ctx, cancel := context.WithTimeout(f.e.t.Context(), 30*time.Second)
	defer cancel()
	if _, err := f.agent.client.Wait(ctx, submission); err != nil {
		f.e.t.Fatal(err)
	}
	for {
		found, err := f.agent.client.Runs(ctx, f.id, 0, 0)
		if err != nil {
			f.e.t.Fatal(err)
		}
		if found.Pending {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		run := found.Runs[len(found.Runs)-1]
		last := found.Messages[len(found.Messages)-1]
		if last.ID != submission || last.Run != run.ID || run.StartedAt == 0 || run.EndedAt < run.StartedAt || run.End <= submission || time.Since(time.UnixMilli(run.EndedAt)) > time.Minute {
			f.e.t.Fatalf("the message is %+v and its run %+v", last, run)
		}
		return run
	}
}

func (f *failedConversation) mustTell(want int, last string) {
	f.e.t.Helper()
	for range 2 {
		if err := f.e.svc.checkTurnNotices(f.e.t.Context()); err != nil {
			f.e.t.Fatal(err)
		}
	}
	var result string
	if want > 0 {
		if err := f.e.db.QueryRow(`SELECT json_extract(ref, '$.result') FROM notifications ORDER BY id DESC LIMIT 1`).Scan(&result); err != nil {
			f.e.t.Fatal(err)
		}
	}
	if n := f.e.countRows(`SELECT count(*) FROM notifications`); n != want || result != last {
		f.e.t.Fatalf("%d notices, the last says %q; want %d and %q", n, result, want, last)
	}
}

func TestRealAgentTellsHowLongATurnTookAndHowItEnded(t *testing.T) {
	f := newFailedConversation(t)
	f.e.svc.longTurn = 700 * time.Millisecond
	f.sends("hi", "short")
	f.mustTell(0, "")

	long := f.sends(strings.Repeat("a word ", 40), "..")
	if long.Status != "done" || long.EndedAt-long.StartedAt < 700 {
		t.Fatalf("the long turn is %+v", long)
	}
	f.mustTell(1, "finished")

	f.e.svc.longTurn = time.Millisecond
	if failed := f.sends("fail:script", "failing"); failed.Status != "unanswered" {
		t.Fatalf("the failing turn is %+v", failed)
	}
	f.mustTell(2, "failed")
	f.sends("fail:script", "failing")
	f.mustTell(2, "failed")
}

func TestRealAgentTellsHowAContinuedAnswerEnded(t *testing.T) {
	f := newFailedConversation(t)
	f.agent.release(t)
	f.e.svc.longTurn = time.Millisecond
	reply := decode[SubmissionReply](t, f.owner.expect(http.StatusAccepted, http.MethodPost, f.base()+"/continue", f.retry))
	if state := f.settled(reply.SubmissionID); state.Status != "done" {
		t.Fatalf("the continued answer is %+v", state)
	}
	f.mustTell(1, "finished")
}

func TestRealAgentKnowsAContinueThatTheServerMade(t *testing.T) {
	f := newFailedConversation(t)
	f.agent.release(t)
	state, err := f.agent.client.Model(t.Context(), f.id)
	if err != nil {
		t.Fatal(err)
	}
	sub, _, err := f.agent.client.Continue(t.Context(), f.id, strings.Repeat("a", 32), state.Revision,
		agentrt.ModelRef{Provider: "backup", ModelID: "script-1"}, f.after, func(b *agentrt.ContinueBody) { b.Automatic = true })
	if err != nil {
		t.Fatal(err)
	}
	f.settled(sub)
	found, err := f.agent.client.Runs(t.Context(), f.id, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if last := found.Messages[len(found.Messages)-1]; !last.Continued || !last.Automatic {
		t.Fatalf("the continue the server made is %+v", last)
	}
}
