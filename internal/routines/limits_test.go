package routines

import (
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/conversations"
)

func TestRoutineLimitRequiresTheOwnerAndSameRun(t *testing.T) {
	for _, tc := range []string{"cap", "interrupted", "wrong submission", "wrong owner", "wrong runtime", "CLI", "opt out", "eligible"} {
		t.Run(tc, func(t *testing.T) {
			w := newRunWorld(t)
			svc := conversations.New(w.db, nil)
			if err := svc.EnableSettling(w.sch); err != nil {
				t.Fatal(err)
			}
			r := w.create(w.ann, "Run")
			run := w.startedRun(r)
			wait := conversations.LimitWait{
				Principal: conversations.Principal{Conversation: *run.conversation, AgentConversation: w.st.agents, User: w.ann, Workspace: w.ws},
				Model:     agentrt.ModelRef{Provider: "script", ModelID: "script-1"}, Submission: 101, Entry: 42,
			}
			if tc != "opt out" {
				w.exec(`INSERT INTO cli_switching(user_id,wait_for_limit)VALUES(?,1)`, w.ann)
			}
			switch tc {
			case "cap":
				w.exec(`UPDATE routine_runs SET wait_count=5`)
			case "interrupted":
				w.exec(`UPDATE conversations SET routine_interrupted=1`)
			case "wrong submission":
				wait.Submission++
			case "wrong owner":
				wait.User++
			case "wrong runtime":
				wait.AgentConversation++
			case "CLI":
				wait.Model.Provider = "cli-claude"
			}
			w.st.outcome = conversations.Outcome{Status: "unanswered", Settled: true, Limit: &wait}
			w.now = w.now.Add(time.Minute)
			w.runDue()
			if tc == "eligible" {
				if w.countJobs(conversations.KindLimitWait) != 1 || w.onlyRun(r.ID).state != RunRunning {
					t.Fatal("eligible run did not wait")
				}
				return
			}
			if w.countJobs(conversations.KindLimitWait) != 0 || w.onlyRun(r.ID).state != RunFailed {
				t.Fatal("unexpected retry")
			}
			if got := w.scalar(`SELECT count(*) FROM notifications WHERE kind='routine_failed' AND user_id=?`, w.ann); got != 1 {
				t.Fatalf("notices=%d", got)
			}
		})
	}
}
