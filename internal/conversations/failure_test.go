package conversations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

const providerText = "connect ECONNREFUSED gpu-box.corp.internal:11434 via 10.4.5.6"

var providerLeaks = []string{"gpu-box", "corp.internal", "10.4.5.6", "11434", "ECONNREFUSED"}

func failedEntry(id int, said string) map[string]any {
	failed := map[string]any{"role": "assistant", "content": []any{}, "stopReason": "error"}
	if said != "" {
		failed["errorMessage"] = said
	}
	return map[string]any{"id": id, "kind": "pi.assistant", "model": []any{failed}}
}

func noProviderText(t *testing.T, where, body string) {
	t.Helper()
	for _, leaked := range providerLeaks {
		if strings.Contains(body, leaked) {
			t.Fatalf("the viewer's %s carries %q: %s", where, leaked, body)
		}
	}
}

func TestAViewersHistoryKeepsTheFailureReasonButNotTheProvidersText(t *testing.T) {
	e, _, owner, ws, conv := newStreamEnv(t)
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, conv.ID, reader)
	agent := conv.agentIDForTest(t, e)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: {json.RawMessage(line(failedEntry(1, providerText)))}}
	history := path(ws, fmt.Sprintf("/%d/entries", conv.ID))

	theirs := reader.expect(http.StatusOK, http.MethodGet, history, nil).Body.String()
	noProviderText(t, "history", theirs)
	if !strings.Contains(theirs, `"errorMessage":"unavailable"`) || !strings.Contains(theirs, `"stopReason":"error"`) {
		t.Fatalf("the viewer's history lost the failure's reason: %s", theirs)
	}
	if mine := owner.expect(http.StatusOK, http.MethodGet, history, nil).Body.String(); !strings.Contains(mine, providerText) {
		t.Fatalf("the owner's history lost the provider's text: %s", mine)
	}
}

func TestAViewersLiveStreamKeepsTheFailureReasonButNotTheProvidersText(t *testing.T) {
	e, srv, owner, ws, conv := newStreamEnv(t)
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, conv.ID, reader)
	e.svc.heartbeat = time.Hour
	e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
	agent := conv.agentIDForTest(t, e)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: {json.RawMessage(line(failedEntry(1, providerText)))}}
	lines := []string{
		line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{failedEntry(1, providerText)}, "docs": map[string]any{}}}),
		line(map[string]any{"type": "ops", "ops": []any{[]any{"p", []any{"entries"}, 1, 0, []any{failedEntry(2, providerText)}}}}),
		line(map[string]any{"type": "ops", "ops": []any{[]any{"s", []any{"entries", 1, "model", 0, "errorMessage"}, providerText}}}),
		line(map[string]any{"type": "ops", "ops": []any{[]any{"a", []any{"entries", 1, "model", 0, "errorMessage"}, providerText}}}),
	}

	mine := owner.openEvents(srv, ws, conv.ID)
	theirs := reader.openEvents(srv, ws, conv.ID)
	ownerWatch, readerWatch := e.rt.watch(t, 0), e.rt.watch(t, 1)
	for i, l := range lines {
		ownerWatch.send(t, l)
		readerWatch.send(t, l)
		if got := mine.next(); got.data != l {
			t.Fatalf("the owner's stream changed %s into %s", l, got.data)
		}
		got := theirs.next()
		noProviderText(t, "stream", got.data)
		if i < 3 && !strings.Contains(got.data, `"unavailable"`) {
			t.Fatalf("the viewer's stream lost the failure's reason: %s", got.data)
		}
	}
}

func TestAViewerKeepsEachFailureCategoryAndLosesAnythingElse(t *testing.T) {
	cases := []struct {
		said, want string
	}{
		{"429 too many requests from 10.0.0.5", "rate limit"},
		{"upstream status:429 from [redacted]", "rate limit"},
		{"401 invalid api key for gpu-box.lan", "unauthorized"},
		{"context length exceeded at gpu-box.lan", "context length"},
		{"getaddrinfo ENOTFOUND [redacted]", "unavailable"},
		{"the model said something odd about gpu-box.lan", ""},
	}
	for _, c := range cases {
		out, err := redactForViewer([]byte(line(failedEntry(1, c.said))))
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Model []map[string]any `json:"model"`
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		said, present := got.Model[0]["errorMessage"]
		if c.want == "" && present || c.want != "" && said != c.want {
			t.Fatalf("%q reached a viewer as %v (present %v), want %q", c.said, said, present, c.want)
		}
	}
}
