package conversations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestRedactAddressesReplacesWhatNamesAMachine(t *testing.T) {
	cases := []struct{ said, want string }{
		{"https://api.example.com/v1/chat?x=1 failed", "[redacted] failed"},
		{"connect ECONNREFUSED 10.0.0.5:11434", "connect ECONNREFUSED [redacted]"},
		{"connect to 192.168.1.20", "connect to [redacted]"},
		{"route to [fd00::1]:8443 failed", "route to [redacted] failed"},
		{"route to fe80::1 failed", "route to [redacted] failed"},
		{"route to fe80::1.", "route to [redacted]."},
		{"getaddrinfo ENOTFOUND ollama", "getaddrinfo ENOTFOUND [redacted]"},
		{"getaddrinfo EAI_AGAIN vllm-box", "getaddrinfo EAI_AGAIN [redacted]"},
		{"getaddrinfo ENOTFOUND [redacted]", "getaddrinfo ENOTFOUND [redacted]"},
		{"ollama:11434 refused", "[redacted] refused"},
		{"ollama:9 refused", "[redacted] refused"},
		{"getaddrinfo ENOTFOUND gpu-box.lan", "getaddrinfo ENOTFOUND [redacted]"},
		{"localhost refused", "[redacted] refused"},
		{"getaddrinfo ENOTFOUND ollama.", "getaddrinfo ENOTFOUND [redacted]"},
		{"getaddrinfo ENOTFOUND gpu-box.lan.", "getaddrinfo ENOTFOUND [redacted]."},
		{"dial tcp retry:11434: connect: connection refused", "dial tcp [redacted]: connect: connection refused"},
		{"dial tcp status:8080: i/o timeout", "dial tcp [redacted]: i/o timeout"},
		{"connect to error:9000 failed", "connect to [redacted] failed"},
		{"upstream status:429 from ollama:9", "upstream [redacted] from [redacted]"},
		{"upstream HTTP_STATUS:429 from ollama:9", "upstream [redacted] from [redacted]"},
		{"a.example and b.example", "[redacted] and [redacted]"},
		{"dial tcp [fe80::1%en0]:8443: connect: connection refused", "dial tcp [redacted]: connect: connection refused"},
		{"route to fe80::1%en0 failed", "route to [redacted] failed"},
		{"dial tcp: lookup inference on 10.0.0.2:53: no such host", "dial tcp: lookup [redacted] on [redacted]: no such host"},
		{"dial tcp: lookup inference: no such host", "dial tcp: lookup [redacted]: no such host"},
		{"dial tcp: lookup inference. on 10.0.0.2:53: server misbehaving", "dial tcp: lookup [redacted] on [redacted]: server misbehaving"},
		{"//gateway.example/v1", "[redacted]"},
		{"refused at //ollama/v1/chat?x=1 today", "refused at [redacted] today"},
	}
	for _, c := range cases {
		if got := redactAddresses(c.said); got != c.want {
			t.Errorf("redactAddresses(%q) = %q, want %q", c.said, got, c.want)
		}
	}
}

func TestRedactAddressesLeavesOtherTextAlone(t *testing.T) {
	for _, said := range []string{
		"429 too many requests",
		"model gpt-4.1 is overloaded at 12:30:45",
		"context length 128000 exceeded, version 1.2.3",
		"rate limit reached",
		"lookup failed: timed out",
		"the lookup table is stale",
		"path a//b is fine",
	} {
		if got := redactAddresses(said); got != said {
			t.Errorf("redactAddresses(%q) = %q, want it unchanged", said, got)
		}
	}
}

var rawFailures = []struct{ said, code string }{
	{`401: {"message":"dial tcp retry:429: connect: connection refused"}`, "sign_in"},
	{`401: {"message":"refused at https://ollama.example/v1/billing"}`, "sign_in"},
	{"429 Too Many Requests from ollama:9", "limit"},
	{"OpenAI API error (429): slow down", "limit"},
	{"403 status code (no body)", "sign_in"},
	{"502 Bad Gateway", "unavailable"},
	{"socket closed, HTTP_STATUS:429", "limit"},
	{"socket closed, status: 429", "limit"},
	{"socket closed, status code 503", "unavailable"},
	{"upstream reported status:429 from ollama:9", "limit"},
	{"upstream said no, see https://ollama.example/billing", ""},
	{"dial tcp retry:429: connect: refused", ""},
	{"dial tcp 10.0.0.1:429 failed", ""},
	{"upstream refused at [fd00:429::1]", ""},
	{"gave up on ollama.example/billing", ""},
	{"getaddrinfo ENOTFOUND billing", "unavailable"},
	{"See https://upstream.example/status:429", ""},
	{"upstream.example/status:429 was unreachable", ""},
	{"429 bytes received", ""},
	{"503 ms elapsed", ""},
	{"request 4290 took 5030 ms", ""},
	{"context length exceeded", "too_long"},
	{"rate limit reached", "limit"},
	{"invalid api key", "sign_in"},
	{"model overloaded", "unavailable"},
	{"the stream broke", ""},
	{"dial tcp status:429: connect: connection refused", ""},
	{"dial tcp HTTP_STATUS:429: connect: connection refused", ""},
	{"connect to status:429 failed", ""},
	{"error status:429: connection refused", ""},
	{"dial tcp: lookup billing on 10.0.0.2:53: no such host", ""},
	{"dial tcp: lookup quota: no such host", ""},
	{"dial tcp [fe80::1%en0]:429: connect: connection refused", ""},
	{"upstream reported status:429", "limit"},
	{"upstream reported HTTP_STATUS:429", "limit"},
}

func TestAFailureIsClassifiedFromLabelledStatusesAndWordsNeverFromAnAddress(t *testing.T) {
	for _, c := range rawFailures {
		if got := failureCode(c.said); got != c.code {
			t.Errorf("failureCode(%q) = %q, want %q", c.said, got, c.code)
		}
	}
}

func TestRedactionNeverFeedsClassification(t *testing.T) {
	losing := 0
	for _, c := range rawFailures {
		redacted := redactAddresses(c.said)
		if failureCode(redacted) != c.code {
			losing++
		}
		owner, err := redactForOwner([]byte(line(failedEntry(1, c.said))))
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Model []struct {
				ErrorMessage  string `json:"errorMessage"`
				FailureReason string `json:"failureReason"`
			} `json:"model"`
		}
		if err := json.Unmarshal(owner, &got); err != nil {
			t.Fatal(err)
		}
		if got.Model[0].FailureReason != c.code {
			t.Errorf("the owner's reason for %q is %q, want %q, the one of the raw text", c.said, got.Model[0].FailureReason, c.code)
		}
		if got.Model[0].ErrorMessage != redacted {
			t.Errorf("the owner's text for %q is %q, want %q", c.said, got.Model[0].ErrorMessage, redacted)
		}
	}
	if losing == 0 {
		t.Fatal("no case loses its reason to redaction, so the table proves nothing about the order")
	}
}

func opsOf(t *testing.T, raw []byte) []any {
	t.Helper()
	var event struct {
		Ops []any `json:"ops"`
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		t.Fatal(err)
	}
	return event.Ops
}

func TestTheOwnersLeafSetOfAProviderTextCarriesItsReasonInAnOpOfItsOwn(t *testing.T) {
	said := "upstream reported status:429 from ollama:9"
	at := []any{"entries", 1, "model", 0}
	out, err := redactForOwner([]byte(line(map[string]any{"type": "ops", "ops": []any{
		[]any{"s", append(append([]any{}, at...), "errorMessage"), said},
	}})))
	if err != nil {
		t.Fatal(err)
	}
	ops := opsOf(t, out)
	if len(ops) != 2 {
		t.Fatalf("want the set and its reason, got %v", ops)
	}
	set, reason := ops[0].([]any), ops[1].([]any)
	if set[2] != "upstream reported [redacted] from [redacted]" {
		t.Fatalf("the set carries %v", set[2])
	}
	path := reason[1].([]any)
	if reason[0] != "s" || path[len(path)-1] != "failureReason" || len(path) != len(at)+1 || reason[2] != "limit" {
		t.Fatalf("the reason op is %v", reason)
	}
}

func TestTheOwnersAppendedProviderTextIsDroppedBecauseAChunkCannotBeRedacted(t *testing.T) {
	out, err := redactForOwner([]byte(line(map[string]any{"type": "ops", "ops": []any{
		[]any{"a", []any{"entries", 1, "model", 0, "errorMessage"}, "http://ollama"},
		[]any{"a", []any{"docs", "pi.live", "generation", "retry", "error"}, ".example/v1"},
		[]any{"a", []any{"entries", 1, "model", 0, "content", 0, "text"}, "more words"},
	}})))
	if err != nil {
		t.Fatal(err)
	}
	ops := opsOf(t, out)
	if len(ops) != 1 || strings.Contains(string(out), "ollama") || !strings.Contains(string(out), "more words") {
		t.Fatalf("an append of provider text reached the owner, or another one was lost: %s", out)
	}
}

func TestAnEventWithNoFailureInItReachesTheOwnerByteForByte(t *testing.T) {
	raw := `{"type":"ops",  "ops":[["a",["entries",1,"model",0,"content",0,"text"],"hello"]]}`
	out, err := redactForOwner([]byte(raw))
	if err != nil || string(out) != raw {
		t.Fatalf("the owner's event changed into %s (%v)", out, err)
	}
}

func TestTheOwnersSnapshotOfAFailureWithNoAddressInItIsLeftAsItWas(t *testing.T) {
	raw := line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{failedEntry(1, "rate limit reached")}}})
	out, err := redactForOwner([]byte(raw))
	if err != nil || !strings.Contains(string(out), `"failureReason":"limit"`) || !strings.Contains(string(out), `"errorMessage":"rate limit reached"`) {
		t.Fatalf("the owner's snapshot is %s (%v)", out, err)
	}
}

var ownerEndpoints = []string{
	"dial tcp [fe80::1%en0]:8443: connect: connection refused",
	"dial tcp: lookup inference on 10.0.0.2:53: no such host",
	"refused at //gateway.example/v1",
}

func TestTheOwnersHistoryKeepsNoPartOfAnEndpoint(t *testing.T) {
	leaks := []string{"fe80", "en0", "8443", "inference", "10.0.0.2", ":53", "gateway", "example"}
	e, _, owner, ws, conv := newStreamEnv(t)
	agent := conv.agentIDForTest(t, e)
	for i, said := range ownerEndpoints {
		e.rt.rawEntries = map[int64][]json.RawMessage{agent: {json.RawMessage(line(failedEntry(i+1, said)))}}
		mine := owner.expect(http.StatusOK, http.MethodGet, path(ws, fmt.Sprintf("/%d/entries", conv.ID)), nil).Body.String()
		for _, leaked := range leaks {
			if strings.Contains(mine, leaked) {
				t.Fatalf("the owner's history of %q carries %q: %s", said, leaked, mine)
			}
		}
	}
}

func failureReasonOf(t *testing.T, raw []byte) (string, bool) {
	t.Helper()
	var got struct {
		Model []map[string]any `json:"model"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	reason, kept := got.Model[0]["failureReason"]
	text, _ := reason.(string)
	return text, kept
}

func TestAStoredReasonIsDroppedForTheOwnerWhenTheServerFindsNone(t *testing.T) {
	unclassified := withReason(failedEntry(1, "the stream broke"), "limit")
	out, err := redactForOwner([]byte(line(unclassified)))
	if err != nil {
		t.Fatal(err)
	}
	if reason, kept := failureReasonOf(t, out); kept {
		t.Fatalf("the owner kept the stored reason %q of a text no reason fits: %s", reason, out)
	}
	if !strings.Contains(string(out), `"errorMessage":"the stream broke"`) {
		t.Fatalf("the owner lost the text: %s", out)
	}
}

func TestAStoredReasonOfAnEntryWithNoProviderTextNeverReachesTheOwner(t *testing.T) {
	out, err := redactForOwner([]byte(line(withReason(failedEntry(1, ""), "limit"))))
	if err != nil {
		t.Fatal(err)
	}
	if reason, kept := failureReasonOf(t, out); kept {
		t.Fatalf("the owner kept the stored reason %q of an entry with no text: %s", reason, out)
	}
}

func TestAStandaloneStoredReasonOpNeverReachesTheOwner(t *testing.T) {
	out, err := redactForOwner([]byte(line(map[string]any{"type": "ops", "ops": []any{
		[]any{"s", []any{"entries", 0, "model", 0, "failureReason"}, "limit"},
		[]any{"a", []any{"entries", 0, "model", 0, "content", 0, "text"}, "more words"},
	}})))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "failureReason") || !strings.Contains(string(out), "more words") {
		t.Fatalf("the stored reason op reached the owner, or the op beside it was lost: %s", out)
	}
}
