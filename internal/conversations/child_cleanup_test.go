package conversations

import (
	"errors"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
)

func TestChildrenNeverAbortAWholeConversationForAnUnknownSubmission(t *testing.T) {
	f := newChildEnv(t)
	id := f.queue("a")
	f.tick()
	agent := f.expect(id, "running")
	f.exec("UPDATE conversations SET origin_submission=NULL WHERE agent_id=?", agent)
	f.stop()
	f.tick()
	f.expect(id, "stopped")
	targets := f.rt.targeted[agent]
	if f.rt.aborts[agent] != 0 || len(targets) != 1 || targets[0].SubmissionID != 0 || targets[0].RequestID != "origin:child:1" {
		t.Fatalf("aborts %v targets %v", f.rt.aborts, f.rt.targeted)
	}
}

func TestChildrenPerSubmissionFailureCountsTowardTheLimit(t *testing.T) {
	f := newChildEnv(t)
	a, b, c := f.queue("a"), f.queue("b"), f.queue("c")
	f.tick()
	agentA, agentB := f.expect(a, "running"), f.expect(b, "running")
	f.expect(c, "running")
	d := f.queue("d")
	f.runtime.statusFail[agentA] = &agentrt.StatusError{Code: http.StatusInternalServerError, Message: "internal error"}
	f.finish(agentB)
	f.tick()
	f.expect(b, "done")
	f.expect(a, "running")
	f.expect(d, "running")
	for range 4 {
		f.tick()
	}
	f.expect(a, "stopping")
	f.tick()
	f.expect(a, "stopped")
	if !f.abortedOnce(agentA) {
		t.Fatal(f.rt.aborts, f.rt.targeted)
	}
}

func TestChildrenGatewayFailureIsAnOutageNotAFailure(t *testing.T) {
	f := newChildEnv(t)
	a := f.queue("a")
	f.tick()
	agent := f.expect(a, "running")
	f.runtime.statusFail[agent] = &agentrt.StatusError{Code: http.StatusServiceUnavailable, Message: "busy"}
	for range 8 {
		f.tick()
		f.expect(a, "running")
	}
	delete(f.runtime.statusFail, agent)
	f.finish(agent)
	f.tick()
	f.expect(a, "done")
}

func TestChildrenPendingAbortsKeepTheirCapacity(t *testing.T) {
	f := newChildEnv(t)
	first := f.queue("a")
	f.queue("b")
	f.queue("c")
	f.tick()
	f.expect(first, "running")
	other := f.owner.create(f.p.Workspace, nil)
	p, err := PrincipalOf(t.Context(), f.db, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	fourth, err := f.svc.QueueChild(t.Context(), p, f.request("d"))
	if err != nil {
		t.Fatal(err)
	}
	f.rt.abortErr = errors.New("unavailable")
	f.exec("DELETE FROM conversations WHERE id=?", f.p.Conversation)
	f.tick()
	f.tick()
	f.expect(fourth, "queued")
	if f.count("SELECT count(*) FROM conversation_child_aborts") != 3 {
		t.Fatal("lost a pending abort")
	}
	f.rt.abortErr = nil
	f.tick()
	f.expect(fourth, "running")
	if f.count("SELECT count(*) FROM conversation_child_aborts") != 0 {
		t.Fatal("kept a finished abort")
	}
}
