package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
)

func TestSubmissionReplyUsesOnlyBoundAnswer(t *testing.T) {
	r := newReplyEnv(t)
	c, err := r.e.svc.reach(t.Context(), r.ws, r.owner.id, r.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	rt := &pollingRuntime{Runtime: r.e.rt, status: agentrt.SubmissionStatus{ConversationID: c.agentID + 1, Status: "done", Answer: 2}}
	r.e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	if got, err := r.e.svc.submissionReply(t.Context(), c, 1); !errors.Is(err, errNotFound) || got.Status != "" {
		t.Fatalf("foreign = %+v, %v", got, err)
	}
	rt.status.ConversationID = c.agentID
	for _, test := range []struct {
		status string
		answer int64
		want   string
	}{{"queued", 0, "pending"}, {"placed", 0, "pending"}, {"unanswered", 0, "no_reply"}, {"done", 5, "no_reply"}, {"done", 2, "ready"}} {
		rt.status.Status, rt.status.Answer = test.status, test.answer
		got, err := r.e.svc.submissionReply(t.Context(), c, 1)
		if err != nil || got.Status != test.want {
			t.Fatalf("%s = %+v, %v", test.status, got, err)
		}
		if test.want == "ready" && (got.Entry == nil || *got.Entry != 2 || got.Index == nil || *got.Index != 0) {
			t.Fatalf("locator = %+v", got)
		}
		if test.want != "ready" && (got.Entry != nil || got.Index != nil) {
			t.Fatalf("unexpected locator = %+v", got)
		}
	}
	r.e.rt.rawEntries[c.agentID] = append(r.e.rt.rawEntries[c.agentID], json.RawMessage(`{"id":6,"model":[{"role":"assistant","content":[{"type":"text","text":"first"}]},{"role":"assistant","content":[{"type":"text","text":"last"}]}]}`))
	rt.status.Answer = 6
	got, err := r.e.svc.submissionReply(t.Context(), c, 1)
	if err != nil || got.Index == nil || *got.Index != 1 {
		t.Fatalf("last = %+v, %v", got, err)
	}
}

func TestSubmissionReplyRechecksAccess(t *testing.T) {
	r := newReplyEnv(t)
	c, err := r.e.svc.reach(t.Context(), r.ws, r.reader.id, r.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	rt := &pollingRuntime{Runtime: r.e.rt, status: agentrt.SubmissionStatus{ConversationID: c.agentID, Status: "done", Answer: 2}}
	r.e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	r.e.rt.onEntries = func() {
		_, _ = r.e.db.Exec(`DELETE FROM conversation_members WHERE conversation_id = ? AND user_id = ?`, r.conv.ID, r.reader.id)
	}
	if got, err := r.e.svc.submissionReply(t.Context(), c, 1); !errors.Is(err, errNotFound) || got.Status != "" {
		t.Fatalf("revoked = %+v, %v", got, err)
	}
}

func TestSubmissionReplyRouteRefusesForeignAndReturnsOnlyLocator(t *testing.T) {
	r := newReplyEnv(t)
	c, err := r.e.svc.reach(t.Context(), r.ws, r.owner.id, r.conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	rt := &pollingRuntime{Runtime: r.e.rt, status: agentrt.SubmissionStatus{ConversationID: c.agentID, Status: "done", Answer: 2}}
	r.e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	url := path(r.ws, fmt.Sprintf("/%d/submissions/1/reply", r.conv.ID))
	r.outsider.expect(http.StatusNotFound, http.MethodGet, url, nil)
	res := r.reader.expect(http.StatusOK, http.MethodGet, url, nil)
	if strings.Contains(res.Body.String(), "Part one") || !strings.Contains(res.Body.String(), `"entry":2`) {
		t.Fatalf("body = %s", res.Body.String())
	}
	rt.status.ConversationID++
	r.owner.expect(http.StatusNotFound, http.MethodGet, url, nil)
}
