package conversations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const providerText = "connect ECONNREFUSED gpu-box.corp.internal:11434 via 10.4.5.6"

var addressLeaks = []string{"gpu-box", "corp.internal", "10.4.5.6", "11434"}

var providerLeaks = append(slices.Clone(addressLeaks), "ECONNREFUSED")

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

func noAddress(t *testing.T, where, body string) {
	t.Helper()
	for _, leaked := range addressLeaks {
		if strings.Contains(body, leaked) {
			t.Fatalf("the owner's %s carries %q: %s", where, leaked, body)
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
	mine := owner.expect(http.StatusOK, http.MethodGet, history, nil).Body.String()
	noAddress(t, "history", mine)
	for _, want := range []string{`"errorMessage":"connect ECONNREFUSED [redacted] via [redacted]"`, `"failureReason":"unavailable"`} {
		if !strings.Contains(mine, want) {
			t.Fatalf("the owner's history lacks %s: %s", want, mine)
		}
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
		got := mine.next().data
		noAddress(t, "stream", got)
		if i < 3 && !strings.Contains(got, "ECONNREFUSED [redacted] via [redacted]") {
			t.Fatalf("the owner's stream lost the redacted text: %s", got)
		}
		if i < 3 && !strings.Contains(got, `"failureReason"`) && !strings.Contains(got, `"unavailable"`) {
			t.Fatalf("the owner's stream lost the failure's reason: %s", got)
		}
		if i == 3 && strings.Contains(got, "ECONNREFUSED") {
			t.Fatalf("the owner's stream carries an appended provider text that cannot be redacted: %s", got)
		}
		got = theirs.next().data
		noProviderText(t, "stream", got)
		if i < 3 && !strings.Contains(got, `"unavailable"`) {
			t.Fatalf("the viewer's stream lost the failure's reason: %s", got)
		}
	}
}

func TestAViewerKeepsEachFailureCategoryAndLosesAnythingElse(t *testing.T) {
	cases := []struct {
		said, want string
	}{
		{"429 too many requests from 10.0.0.5", "rate limit"},
		{"upstream status:429 from gpu-box.lan:9", "rate limit"},
		{"401 invalid api key for gpu-box.lan", "unauthorized"},
		{"context length exceeded at gpu-box.lan", "context length"},
		{"getaddrinfo ENOTFOUND gpu-box", "unavailable"},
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

var providerFailures = []struct {
	name, said, reason string
}{
	{"a 401", `401: {"message":"Incorrect API key for gpu-box.corp.internal:11434 via 10.4.5.6"}`, "sign_in"},
	{"a 429", `429: {"message":"Rate limit for gpu-box.corp.internal:11434 via 10.4.5.6"}`, "limit"},
}

func liveDoc(said string) map[string]any {
	return map[string]any{
		"run": map[string]any{"taskId": 7, "inputs": []any{1}, "turns": 0},
		"runFailure": map[string]any{
			"taskId": 7, "inputs": []any{1}, "reason": "model_error", "detail": said, "first": 1, "message": said,
		},
		"generation": map[string]any{"attempt": 2, "retry": map[string]any{"at": 1700000000, "error": said}},
		"compactions": []any{
			map[string]any{"taskId": 8, "trigger": "overflow", "retry": map[string]any{"at": 5, "error": said}},
		},
		"compactionFailure": map[string]any{"taskId": 9, "trigger": "overflow", "error": "Summarization failed: " + said},
	}
}

func keptLive(t *testing.T, where, body string) {
	t.Helper()
	noProviderText(t, where, body)
	for _, still := range []string{"model_error", "1700000000", "overflow"} {
		if !strings.Contains(body, still) {
			t.Fatalf("the viewer's %s lost %q: %s", where, still, body)
		}
	}
}

func TestAViewersHistoryShowsTheServersReasonAndNoProviderText(t *testing.T) {
	for _, c := range providerFailures {
		t.Run(c.name, func(t *testing.T) {
			e, _, owner, ws, conv := newStreamEnv(t)
			reader := e.invite(owner, ws, "reader@example.com")
			e.shareWith(owner, ws, conv.ID, reader)
			agent := conv.agentIDForTest(t, e)
			entry := failedEntry(1, c.said)
			entry["model"].([]any)[0].(map[string]any)["failureReason"] = c.reason
			e.rt.rawEntries = map[int64][]json.RawMessage{agent: {json.RawMessage(line(entry))}}
			history := path(ws, fmt.Sprintf("/%d/entries", conv.ID))

			theirs := reader.expect(http.StatusOK, http.MethodGet, history, nil).Body.String()
			noProviderText(t, "history", theirs)
			if want := `"errorMessage":"` + reasonPhrases[c.reason] + `"`; !strings.Contains(theirs, want) {
				t.Fatalf("the viewer's history lost the carried reason %s: %s", c.reason, theirs)
			}
			mine := owner.expect(http.StatusOK, http.MethodGet, history, nil).Body.String()
			noAddress(t, "history", mine)
			if want := `"failureReason":"` + c.reason + `"`; !strings.Contains(mine, want) {
				t.Fatalf("the owner's history lacks the reason %s: %s", c.reason, mine)
			}
		})
	}
}

func TestAStoredReasonIsNeverTrustedAndTheServersOwnReplacesIt(t *testing.T) {
	for _, stored := range []string{"too_long", "gpu-box.corp.internal", "<b>limit</b>"} {
		entry := line(withReason(failedEntry(1, "401 upstream HTTP_STATUS:429 at gpu-box.corp.internal"), stored))
		viewer, err := redactForViewer([]byte(entry))
		if err != nil || strings.Contains(string(viewer), "gpu-box") || !strings.Contains(string(viewer), `"errorMessage":"unauthorized"`) ||
			!strings.Contains(string(viewer), `"failureReason":"sign_in"`) {
			t.Fatalf("a stored reason %q reached a viewer as %s (%v)", stored, viewer, err)
		}
		owner, err := redactForOwner([]byte(entry))
		if err != nil || strings.Contains(string(owner), "gpu-box") || strings.Contains(string(owner), stored) ||
			!strings.Contains(string(owner), `"failureReason":"sign_in"`) {
			t.Fatalf("a stored reason %q reached the owner as %s (%v)", stored, owner, err)
		}
	}
}

func withReason(entry map[string]any, reason string) map[string]any {
	entry["model"].([]any)[0].(map[string]any)["failureReason"] = reason
	return entry
}

func TestAViewersSnapshotKeepsNoProviderTextOfALiveFailure(t *testing.T) {
	for _, c := range providerFailures {
		t.Run(c.name, func(t *testing.T) {
			e, srv, owner, ws, conv := newStreamEnv(t)
			reader := e.invite(owner, ws, "reader@example.com")
			e.shareWith(owner, ws, conv.ID, reader)
			e.svc.heartbeat = time.Hour
			e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
			snapshot := line(map[string]any{"type": "value", "value": map[string]any{
				"entries": []any{}, "docs": map[string]any{"pi.live": liveDoc(c.said)},
			}})

			mine := owner.openEvents(srv, ws, conv.ID)
			theirs := reader.openEvents(srv, ws, conv.ID)
			e.rt.watch(t, 0).send(t, snapshot)
			e.rt.watch(t, 1).send(t, snapshot)
			got := mine.next().data
			noAddress(t, "snapshot", got)
			for _, still := range []string{"model_error", "1700000000", "overflow", "[redacted]", "Summarization failed"} {
				if !strings.Contains(got, still) {
					t.Fatalf("the owner's snapshot lost %q: %s", still, got)
				}
			}
			keptLive(t, "snapshot", theirs.next().data)
		})
	}
}

func TestAViewersStreamKeepsNoProviderTextOfALiveFailure(t *testing.T) {
	live := []any{"docs", "pi.live"}
	at := func(more ...any) []any { return append(slices.Clone(live), more...) }
	for _, c := range providerFailures {
		ops := map[string]any{
			"the whole run failure":     []any{"s", at("runFailure"), liveDoc(c.said)["runFailure"]},
			"the failure's detail":      []any{"s", at("runFailure", "detail"), c.said},
			"the failure's other field": []any{"s", at("runFailure", "message"), c.said},
			"the generation":            []any{"s", at("generation"), liveDoc(c.said)["generation"]},
			"the retry":                 []any{"s", at("generation", "retry"), map[string]any{"at": 1, "error": c.said}},
			"the retry's error":         []any{"s", at("generation", "retry", "error"), c.said},
			"an appended retry error":   []any{"a", at("generation", "retry", "error"), c.said},
			"the compactions":           []any{"s", at("compactions"), liveDoc(c.said)["compactions"]},
			"a spliced compaction":      []any{"p", at("compactions"), 0, 0, liveDoc(c.said)["compactions"]},
			"a compaction's retry":      []any{"s", at("compactions", 0, "retry", "error"), c.said},
			"the compaction failure":    []any{"s", at("compactionFailure"), liveDoc(c.said)["compactionFailure"]},
			"its error":                 []any{"s", at("compactionFailure", "error"), c.said},
			"the whole live document":   []any{"s", live, liveDoc(c.said)},
			"the whole document":        []any{"r", map[string]any{"docs": map[string]any{"pi.live": liveDoc(c.said)}}},
		}
		for name, op := range ops {
			t.Run(c.name+" "+name, func(t *testing.T) {
				e, srv, owner, ws, conv := newStreamEnv(t)
				reader := e.invite(owner, ws, "reader@example.com")
				e.shareWith(owner, ws, conv.ID, reader)
				e.svc.heartbeat = time.Hour
				e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
				first := line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{}, "docs": map[string]any{}}})
				change := line(map[string]any{"type": "ops", "ops": []any{op, []any{"s", at("run"), map[string]any{"taskId": 1}}}})

				mine := owner.openEvents(srv, ws, conv.ID)
				theirs := reader.openEvents(srv, ws, conv.ID)
				ownerWatch, readerWatch := e.rt.watch(t, 0), e.rt.watch(t, 1)
				for _, l := range []string{first, change} {
					ownerWatch.send(t, l)
					readerWatch.send(t, l)
					noAddress(t, "stream", mine.next().data)
					got := theirs.next()
					noProviderText(t, "stream", got.data)
					if l == change && !strings.Contains(got.data, `"run"`) {
						t.Fatalf("the viewer's stream lost the change that follows: %s", got.data)
					}
				}
			})
		}
	}
}

const providerReason = "model said gpu-box.corp.internal:11434 via 10.4.5.6 failed"

func liveDocWithReason(reason string) map[string]any {
	doc := liveDoc("unavailable")
	doc["runFailure"].(map[string]any)["reason"] = reason
	return doc
}

func TestAViewersSnapshotLosesARunFailureReasonThatIsNotAClosedCode(t *testing.T) {
	e, srv, owner, ws, conv := newStreamEnv(t)
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, conv.ID, reader)
	e.svc.heartbeat = time.Hour
	e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
	snapshot := line(map[string]any{"type": "value", "value": map[string]any{
		"entries": []any{}, "docs": map[string]any{"pi.live": liveDocWithReason(providerReason)},
	}})

	mine := owner.openEvents(srv, ws, conv.ID)
	theirs := reader.openEvents(srv, ws, conv.ID)
	e.rt.watch(t, 0).send(t, snapshot)
	e.rt.watch(t, 1).send(t, snapshot)
	noAddress(t, "snapshot", mine.next().data)
	got := theirs.next().data
	noProviderText(t, "snapshot", got)
	if strings.Contains(got, `"reason"`) {
		t.Fatalf("the viewer's snapshot kept a reason that is no closed code: %s", got)
	}
}

func TestAViewersStreamLosesARunFailureReasonThatIsNotAClosedCode(t *testing.T) {
	live := []any{"docs", "pi.live"}
	at := func(more ...any) []any { return append(slices.Clone(live), more...) }
	bad := liveDocWithReason(providerReason)
	ops := map[string]any{
		"the whole run failure":   []any{"s", at("runFailure"), bad["runFailure"]},
		"the whole live document": []any{"s", live, bad},
		"the whole document":      []any{"r", map[string]any{"docs": map[string]any{"pi.live": bad}}},
	}
	for name, op := range ops {
		t.Run(name, func(t *testing.T) {
			e, srv, owner, ws, conv := newStreamEnv(t)
			reader := e.invite(owner, ws, "reader@example.com")
			e.shareWith(owner, ws, conv.ID, reader)
			e.svc.heartbeat = time.Hour
			e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
			first := line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{}, "docs": map[string]any{}}})
			change := line(map[string]any{"type": "ops", "ops": []any{op, []any{"s", at("run"), map[string]any{"taskId": 1}}}})

			mine := owner.openEvents(srv, ws, conv.ID)
			theirs := reader.openEvents(srv, ws, conv.ID)
			ownerWatch, readerWatch := e.rt.watch(t, 0), e.rt.watch(t, 1)
			for _, l := range []string{first, change} {
				ownerWatch.send(t, l)
				readerWatch.send(t, l)
				noAddress(t, "stream", mine.next().data)
				got := theirs.next()
				noProviderText(t, "stream", got.data)
				if strings.Contains(got.data, `"reason"`) {
					t.Fatalf("the viewer's stream kept a reason that is no closed code: %s", got.data)
				}
			}
		})
	}
}
