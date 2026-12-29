package conversations

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestMentionBindingRetriesAndActors(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com")
	var id int64
	if err := e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id) VALUES (?, ?, 71) RETURNING id`, ws, owner.id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	bind := func(sender int64, ids []int64) ([]int64, error) {
		return e.svc.bindMentions(context.Background(), id, 71, sender, "request", ids)
	}
	want := []int64{other.id, owner.id}
	for _, input := range [][]int64{want, {owner.id}, nil} {
		got, err := bind(owner.id, input)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("bind %v = %v, %v; want %v", input, got, err, want)
		}
	}
	if _, err := bind(other.id, []int64{other.id}); !errors.Is(err, errMentionBinding) {
		t.Fatalf("another sender: %v", err)
	}
	got, err := bind(owner.id, nil)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("after another sender: %v, %v", got, err)
	}
}

func TestMentionBindingConversationReplacement(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	var id int64
	if err := e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id) VALUES (?, ?, 71) RETURNING id`, ws, owner.id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := e.svc.bindMentions(ctx, id, 71, owner.id, "request", []int64{owner.id}); err != nil {
		t.Fatal(err)
	}
	e.allowReusedConversationIDs()
	if _, err := e.db.Exec(`DELETE FROM conversations WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (?, ?, ?, 72)`, id, ws, owner.id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.bindMentions(ctx, id, 71, owner.id, "request", nil); !errors.Is(err, errMentionBinding) {
		t.Fatalf("stale runtime: %v", err)
	}
	got, err := e.svc.bindMentions(ctx, id, 72, owner.id, "request", nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("replacement: %v, %v", got, err)
	}
}

func TestMentionBindingBounds(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	var id int64
	if err := e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id) VALUES (?, ?, 71) RETURNING id`, ws, owner.id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]int64{make([]int64, 21), {0}, {-1}} {
		if _, err := e.svc.bindMentions(context.Background(), id, 71, owner.id, "request", ids); !errors.Is(err, errMentionBinding) {
			t.Fatalf("invalid recipients %v: %v", ids, err)
		}
	}
}

func TestMentionBindingCapacityKeepsExistingBinding(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	var id int64
	if err := e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id) VALUES (?, ?, 71) RETURNING id`, ws, owner.id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := e.svc.bindMentions(ctx, id, 71, owner.id, "existing", []int64{owner.id}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x < ?)
		INSERT INTO conversation_mention_bindings (conversation_id, agent_id, request_id, sender_id, recipients)
		SELECT ?, 71, CAST(x AS TEXT), ?, '[]' FROM n`, maxMentionBindings-1, id, owner.id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.bindMentions(ctx, id, 71, owner.id, "new", nil); !errors.Is(err, errMentionBinding) {
		t.Fatalf("full store: %v", err)
	}
	got, err := e.svc.bindMentions(ctx, id, 71, owner.id, "existing", nil)
	if err != nil || !reflect.DeepEqual(got, []int64{owner.id}) {
		t.Fatalf("retry in full store: %v, %v", got, err)
	}
}
