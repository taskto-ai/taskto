package conversations

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
)

type mentionRuntime struct {
	Runtime
	results map[string]agentrt.SubmitResult
	lost    bool
	reject  bool
}

func (r *mentionRuntime) Submit(ctx context.Context, agent int64, in agentrt.Input) (int64, error) {
	result, err := r.SubmitWithProof(ctx, agent, in)
	return result.SubmissionID, err
}

func (r *mentionRuntime) SubmitWithProof(_ context.Context, _ int64, in agentrt.Input) (agentrt.SubmitResult, error) {
	if r.reject {
		r.reject = false
		return agentrt.SubmitResult{}, errors.New("rejected")
	}
	result, ok := r.results[in.RequestID]
	if !ok {
		result = agentrt.SubmitResult{SubmissionID: 1, AdmissionProof: in.AdmissionProof}
		r.results[in.RequestID] = result
	}
	if r.lost {
		r.lost = false
		return agentrt.SubmitResult{}, errors.New("lost")
	}
	return result, nil
}

func TestSubmitMentionProof(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com")
	var id int64
	if err := e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id) VALUES (?, ?, 71) RETURNING id`, ws, owner.id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rt := &mentionRuntime{results: map[string]agentrt.SubmitResult{}}
	send := func(sender int64, request, content string) []int64 {
		t.Helper()
		_, ids, err := e.svc.submitMentions(ctx, rt, id, 71, sender, content, agentrt.Input{RequestID: request})
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	original := "@[A](user:123)"
	changed := "@[B](user:456)"
	rt.lost = true
	if _, _, err := e.svc.submitMentions(ctx, rt, id, 71, owner.id, original, agentrt.Input{RequestID: "lost"}); err == nil {
		t.Fatal("expected lost response")
	}
	if got := send(owner.id, "lost", original); !reflect.DeepEqual(got, []int64{123}) {
		t.Fatalf("retry: %v", got)
	}
	if got := send(owner.id, "lost", changed); got != nil {
		t.Fatalf("changed retry: %v", got)
	}
	if got := send(other.id, "lost", original); got != nil {
		t.Fatalf("different sender: %v", got)
	}
	rt.reject = true
	if _, _, err := e.svc.submitMentions(ctx, rt, id, 71, owner.id, original, agentrt.Input{RequestID: "rejected"}); err == nil {
		t.Fatal("expected rejection")
	}
	if got := send(owner.id, "rejected", changed); got != nil {
		t.Fatalf("changed after rejection: %v", got)
	}
	rt.results["legacy"] = agentrt.SubmitResult{SubmissionID: 2}
	if got := send(owner.id, "legacy", original); got != nil {
		t.Fatalf("legacy: %v", got)
	}
	if got := send(owner.id, "ordinary", "Hello"); got != nil {
		t.Fatalf("ordinary message: %v", got)
	}
	var bindings int
	if err := e.db.QueryRow(`SELECT count(*) FROM conversation_mention_bindings WHERE conversation_id = ? AND request_id = ?`, id, "ordinary").Scan(&bindings); err != nil || bindings != 0 {
		t.Fatalf("ordinary message used %d bindings: %v", bindings, err)
	}
	if got := send(owner.id, "ordinary", original); got != nil {
		t.Fatalf("changed retry of ordinary message: %v", got)
	}
}
