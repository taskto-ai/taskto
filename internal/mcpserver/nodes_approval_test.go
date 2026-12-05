package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
)

const goodApproval = "na_0123456789abcdef0123456789abcdef"

type seenApproval struct {
	name, args, approval string
}

func approvalRig(t *testing.T, verdict func(approval string) error) (http.Handler, *[]seenApproval) {
	t.Helper()
	f := newFixture(t)
	var mu sync.Mutex
	var seen []seenApproval
	h := ForNodes("test", f.tools).Bind(func(ctx context.Context, name string, args json.RawMessage) (agenttools.Caller, error) {
		approval := agenttools.ApprovalOf(ctx)
		mu.Lock()
		seen = append(seen, seenApproval{name, string(args), approval})
		mu.Unlock()
		if verdict != nil {
			if err := verdict(approval); err != nil {
				return agenttools.Caller{}, err
			}
		}
		return agenttools.Caller{Workspace: f.wsA, User: f.userA}, nil
	})
	return h, &seen
}

func postApproval(h http.Handler, body string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/node/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, v := range headers {
		req.Header.Add("X-Taskto-Approval", v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestTheApprovalHeaderIsExactlyOneWellFormedIdOnAToolCall(t *testing.T) {
	h, seen := approvalRig(t, nil)
	call := toolCall(1, "list_spaces", `{}`)
	for name, headers := range map[string][]string{
		"two headers":      {goodApproval, goodApproval},
		"an empty one":     {""},
		"a short one":      {"na_abc"},
		"another prefix":   {"nb_0123456789abcdef0123456789abcdef"},
		"capital hex":      {"na_0123456789ABCDEF0123456789abcdef"},
		"a comma":          {goodApproval + "," + goodApproval},
		"a trailing space": {goodApproval + " "},
	} {
		if w := postApproval(h, call, headers...); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	for _, body := range []string{`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, `{"jsonrpc":"2.0","method":"notifications/initialized"}`} {
		if w := postApproval(h, body, goodApproval); w.Code != http.StatusBadRequest {
			t.Errorf("a header on %s: %d", body, w.Code)
		}
	}
	if len(*seen) != 0 {
		t.Fatalf("a refused request reached admission: %v", *seen)
	}
	if w := postApproval(h, call, goodApproval); w.Code != http.StatusOK {
		t.Fatalf("a good header: %d %s", w.Code, w.Body)
	}
	if got := *seen; len(got) != 1 || got[0].approval != goodApproval {
		t.Fatalf("admission saw %v", got)
	}
	if w := postApproval(h, call); w.Code != http.StatusOK || (*seen)[1].approval != "" {
		t.Fatalf("no header: %d %v", w.Code, *seen)
	}
}

func TestAdmissionAndTheToolGetOneCanonicalReadingOfTheArguments(t *testing.T) {
	h, seen := approvalRig(t, nil)
	variants := []string{
		`{"b":{"y":2,"x":1},"a":"é<>&"}`,
		`{ "a" : "é<>&", "b" : { "x":1, "y":2 } }`,
	}
	for i, v := range variants {
		if w := postApproval(h, toolCall(10+i, "list_spaces", v)); w.Code != http.StatusOK {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	got := *seen
	if len(got) != 2 || got[0].args != got[1].args || got[0].args != `{"a":"é<>&","b":{"x":1,"y":2}}` {
		t.Fatalf("admission saw %v", got)
	}
	*seen = nil
	for _, v := range []string{`{"n":9007199254740993}`, `{"n":1.0}`, `{"n":1}`, `{"n":1e2}`} {
		postApproval(h, toolCall(20, "list_spaces", v))
	}
	want := []string{`{"n":9007199254740993}`, `{"n":1.0}`, `{"n":1}`, `{"n":1e2}`}
	for i, w := range want {
		if (*seen)[i].args != w {
			t.Errorf("number %d read as %s", i, (*seen)[i].args)
		}
	}
	*seen = nil
	for _, dup := range []string{`{"a":1,"a":2}`, `{"a":1,"A":2}`, `{"a":1,"a":2}`} {
		if w := postApproval(h, toolCall(30, "list_spaces", dup)); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", dup, w.Code)
		}
	}
	if len(*seen) != 0 {
		t.Fatalf("a duplicate key reached admission: %v", *seen)
	}
}

func TestAnApprovalAndARefusalNameTheQuestionInStructuredContent(t *testing.T) {
	for _, tc := range []struct {
		refusal *agenttools.Refusal
		status  int
	}{
		{&agenttools.Refusal{Status: http.StatusConflict, Code: apierr.CodeNodeToolApproval, Message: "waits", Params: apierr.Params{"approval": goodApproval}}, http.StatusConflict},
		{&agenttools.Refusal{Status: http.StatusForbidden, Code: apierr.CodeNodeToolApprovalRefused, Message: "no longer valid"}, http.StatusOK},
	} {
		h, _ := approvalRig(t, func(string) error { return tc.refusal })
		w := postApproval(h, toolCall(3, "list_spaces", `{}`))
		var out struct {
			ID     int `json:"id"`
			Result struct {
				IsError    bool           `json:"isError"`
				Structured map[string]any `json:"structuredContent"`
			} `json:"result"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != tc.status || out.ID != 3 || !out.Result.IsError || out.Result.Structured["code"] != string(tc.refusal.Code) {
			t.Fatalf("%v %d: %s", err, w.Code, w.Body)
		}
		if tc.refusal.Params != nil && out.Result.Structured["approval"] != goodApproval {
			t.Fatalf("no approval id: %s", w.Body)
		}
	}
	h, _ := approvalRig(t, func(string) error {
		return &agenttools.Refusal{Status: http.StatusForbidden, Code: apierr.CodeBadRequest, Message: "other"}
	})
	if w := postApproval(h, toolCall(4, "list_spaces", `{}`)); strings.Contains(w.Body.String(), "structuredContent") {
		t.Fatalf("another refusal got structured content: %s", w.Body)
	}
}
