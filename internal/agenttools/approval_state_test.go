package agenttools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/toolapproval"
)

func (w *world) poll(authorization, id string) (int, string) {
	w.t.Helper()
	return w.pollWith(http.MethodGet, authorization, "/approvals/"+id)
}

func (w *world) pollWith(method, authorization, path string) (int, string) {
	w.t.Helper()
	r := httptest.NewRequest(method, path, nil)
	if authorization != "" {
		r.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	w.tools.ServeHTTP(rec, r)
	return rec.Code, rec.Body.String()
}

func (w *world) pollState(conv int64, id string) string {
	w.t.Helper()
	code, body := w.poll("Bearer "+w.capability(conv), id)
	if code != http.StatusOK {
		w.t.Fatalf("poll = %d %s, want 200", code, body)
	}
	var reply map[string]string
	if err := json.Unmarshal([]byte(body), &reply); err != nil || len(reply) != 1 {
		w.t.Fatalf("poll body %q is not one state word: %v", body, err)
	}
	return reply["state"]
}

func TestThePollAnswersAStateWordAndNothingElse(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	w.counting("create_board")
	args := w.boardArgs("Waited for")
	id := w.asked(w.aliceChat(), "create_board", args)

	code, body := w.poll("Bearer "+w.capability(w.aliceConv), id)
	if code != http.StatusOK || body != "{\"state\":\"pending\"}\n" {
		t.Fatalf("poll of a pending question = %d %q", code, body)
	}
	if got := w.pollState(w.aliceConv, id); got != "pending" {
		t.Fatalf("state = %q", got)
	}

	w.answered(w.aliceChat(), id, true)
	if got := w.pollState(w.aliceConv, id); got != "allowed" {
		t.Fatalf("after the owner's Allow: %q", got)
	}

	if err := w.invoke(w.aliceChat(), "create_board", args); err != nil {
		t.Fatal(err)
	}
	if got := w.pollState(w.aliceConv, id); got != "gone" {
		t.Fatalf("after the allowed call was claimed: %q", got)
	}
}

func TestThePollSaysDeniedAndExpired(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	w.counting("create_board")
	denied := w.asked(w.aliceChat(), "create_board", w.boardArgs("No"))
	w.answered(w.aliceChat(), denied, false)
	if got := w.pollState(w.aliceConv, denied); got != "denied" {
		t.Fatalf("after the owner's Deny: %q", got)
	}

	waiting := w.asked(w.aliceChat(), "create_board", w.boardArgs("Late"))
	w.clock.Add(int64(toolapproval.Life/time.Millisecond) + 1000)
	if got := w.pollState(w.aliceConv, waiting); got != "expired" {
		t.Fatalf("after the question's life: %q", got)
	}
}

func TestThePollWritesAndCountsNothing(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	w.counting("create_board")
	id := w.asked(w.aliceChat(), "create_board", w.boardArgs("Quiet"))
	rows, asked := w.rows(""), w.counter(w.alice, "approval_asked")
	for range 5 {
		w.pollState(w.aliceConv, id)
	}
	if w.rows("") != rows || w.rows("pending") != 1 || w.counter(w.alice, "approval_asked") != asked {
		t.Fatalf("polling changed rows or counters")
	}
}

func TestAnotherConversationOrUserLearnsNothingOfAnApproval(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	w.counting("create_board")
	id := w.asked(w.aliceChat(), "create_board", w.boardArgs("Private"))
	otherOfAlice := w.conversation(w.one, w.alice)

	for name, conv := range map[string]int64{
		"another member's capability":                 w.bobConv,
		"the owner's capability of another chat":      otherOfAlice,
		"the owner's capability in another workspace": w.aliceConv2,
	} {
		code, body := w.poll("Bearer "+w.capability(conv), id)
		if code != http.StatusNotFound {
			t.Errorf("%s = %d %s, want 404", name, code, body)
		}
		var reply map[string]any
		if err := json.Unmarshal([]byte(body), &reply); err != nil {
			t.Fatalf("%s: %q: %v", name, body, err)
		}
		if _, hasState := reply["state"]; hasState || len(reply) != 1 {
			t.Errorf("%s learned %v", name, reply)
		}
	}
	if code, _ := w.poll("Bearer "+w.capability(w.aliceConv), "ta_00000000000000000000000000000000"); code != http.StatusNotFound {
		t.Fatalf("an id nobody made = %d, want 404", code)
	}
	if got := w.rows("pending"); got != 1 {
		t.Fatalf("pending rows = %d", got)
	}
}

func TestThePollNeedsTheConversationsCapability(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	w.counting("create_board")
	id := w.asked(w.aliceChat(), "create_board", w.boardArgs("Capability"))

	for name, authorization := range map[string]string{
		"none":      "",
		"not ours":  "Bearer not-a-capability",
		"a bad MAC": "Bearer ttc1." + "1" + ".AAAA",
	} {
		if code, body := w.poll(authorization, id); code != http.StatusUnauthorized {
			t.Errorf("%s = %d %s, want 401", name, code, body)
		}
	}
	if code, _ := w.pollWith(http.MethodPost, "Bearer "+w.capability(w.aliceConv), "/approvals/"+id); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST = %d, want 405", code)
	}
	if code, _ := w.pollWith(http.MethodGet, "Bearer "+w.capability(w.aliceConv), "/approvals/"+id+"/x"); code != http.StatusNotFound {
		t.Fatalf("a longer path = %d, want 404", code)
	}
}

func TestThePollOfASharedConversationIsRefused(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	w.counting("create_board")
	id := w.asked(w.aliceChat(), "create_board", w.boardArgs("Shared later"))
	capability := w.capability(w.aliceConv)
	w.share(w.aliceConv, w.bob, "participant")

	code, body := w.poll("Bearer "+capability, id)
	if code != http.StatusForbidden {
		t.Fatalf("poll of a shared conversation = %d %s, want 403", code, body)
	}
	if got := w.rows(""); got != 0 {
		t.Fatalf("%d rows survived the sharing", got)
	}
}

func TestAPollHoldsTheGateOnlyWhileItRuns(t *testing.T) {
	w := newWorld(t)
	gate := conversations.NewGate()
	w.tools.o.Gate = gate
	w.require("write")
	w.counting("create_board")
	id := w.asked(w.aliceChat(), "create_board", w.boardArgs("Gate"))

	for range 3 {
		w.pollState(w.aliceConv, id)
		ctx, stop := context.WithTimeout(context.Background(), time.Second)
		release, err := gate.Change(ctx, w.aliceConv)
		stop()
		if err != nil {
			t.Fatalf("a sharing change can't start between polls: %v", err)
		}
		release()
	}

	release, err := gate.Change(context.Background(), w.aliceConv)
	if err != nil {
		t.Fatal(err)
	}
	answered := make(chan string, 1)
	go func() {
		code, body := w.poll("Bearer "+w.capability(w.aliceConv), id)
		answered <- body
		_ = code
	}()
	select {
	case body := <-answered:
		t.Fatalf("a poll answered during a sharing change: %q", body)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case body := <-answered:
		if body != "{\"state\":\"pending\"}\n" {
			t.Fatalf("poll after the change = %q", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the poll never answered after the sharing change ended")
	}
}
