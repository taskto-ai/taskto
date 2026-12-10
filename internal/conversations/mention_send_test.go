package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func TestNotifyMentionsChecksAccessAndDeduplicates(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	outsider := e.invite(owner, ws, "outsider@example.com")
	c := owner.create(ws, nil)
	c, err := e.svc.reach(t.Context(), ws, owner.id, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.share(t.Context(), c, owner.id, reader.id, RoleViewer, false); err != nil {
		t.Fatal(err)
	}
	recipients := []int64{owner.id, reader.id, outsider.id}
	for range 2 {
		skipped, err := e.svc.notifyMentions(t.Context(), c, owner.id, 42, recipients)
		if err != nil || !reflect.DeepEqual(skipped, []int64{outsider.id}) {
			t.Fatalf("skipped %v, error %v", skipped, err)
		}
	}
	var raw string
	if err := e.db.QueryRow(`SELECT ref FROM notifications WHERE user_id = ? AND kind = 'conversation_mention'`, reader.id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var ref struct {
		Conversation int64 `json:"conversation"`
		Runtime      int64 `json:"conversation_runtime"`
		User         int64 `json:"user"`
	}
	if err := json.Unmarshal([]byte(raw), &ref); err != nil || ref.Conversation != c.ID || ref.Runtime != c.agentID || ref.User != owner.id {
		t.Fatalf("ref %s: %v", raw, err)
	}
	if n := e.count(`SELECT count(*) FROM notifications WHERE kind = 'conversation_mention'`); n != 1 {
		t.Fatalf("got %d notifications", n)
	}
	if err := e.svc.unshare(t.Context(), c, owner.id, reader.id); err != nil {
		t.Fatal(err)
	}
	skipped, err := e.svc.notifyMentions(t.Context(), c, owner.id, 43, recipients)
	if err != nil || fmt.Sprint(skipped) != fmt.Sprint([]int64{reader.id, outsider.id}) {
		t.Fatalf("after unshare: %v, %v", skipped, err)
	}
	c.agentID++
	if _, err := e.svc.notifyMentions(t.Context(), c, owner.id, 44, recipients); !errors.Is(err, errNotFound) {
		t.Fatalf("changed identity: %v", err)
	}
}
