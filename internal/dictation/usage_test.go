package dictation

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/usage"
)

func usageRows(t *testing.T, e *env, user, workspace int64) []usage.Row {
	t.Helper()
	rows, err := usage.Detail(ctx, e.db, user, workspace, time.Now().AddDate(0, 0, -1), time.Now().AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func count(n int64) *int64 { return &n }

func equalCount(a, b *int64) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func apiEnv(t *testing.T, key string) (*env, *client, *client, int64) {
	t.Helper()
	e := newEnv(t, &fakeLocal{state: LocalState{State: LocalReady}, text: "local text"}, egress.Policy{})
	owner, ws := e.setup()
	alice := e.join(owner, ws, "alice")
	api := map[string]any{"base_url": e.api.URL + "/v1/", "model": "gpt-4o-transcribe"}
	if key != "" {
		api["api_key"] = key
	}
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "api", "api": api}), http.StatusOK)
	return e, owner, alice, ws
}

func TestAHostedTranscriptionRecordsTheReportedTokensForTheDictatingPerson(t *testing.T) {
	e, owner, alice, ws := apiEnv(t, fakeKey)
	e.api.usage = map[string]any{"type": "tokens", "input_tokens": 14, "output_tokens": 45, "total_tokens": 59}
	expect(t, alice.do(http.MethodPost, route(ws, "transcriptions"), speech()), http.StatusOK)
	expect(t, alice.do(http.MethodPost, route(ws, "transcriptions"), speech()), http.StatusOK)

	rows := usageRows(t, e, alice.id, ws)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	r := rows[0]
	if r.Source != usage.SourceDictation || r.Engine != EngineAPI || r.Model == nil || *r.Model != "gpt-4o-transcribe" ||
		r.Funding == nil || *r.Funding != usage.FundingWorkspaceKey || !equalCount(r.InputTokens, count(28)) ||
		!equalCount(r.OutputTokens, count(90)) || r.CacheReadTokens != nil || r.CacheWriteTokens != nil || r.Turns != 2 {
		t.Fatalf("row = %+v", r)
	}
	if got := usageRows(t, e, owner.id, ws); len(got) != 0 {
		t.Fatalf("the admin who set the engine up has usage: %+v", got)
	}
	days, err := usage.Daily(ctx, e.db, alice.id, ws, time.Now().AddDate(0, 0, -1), time.Now().AddDate(0, 0, 1))
	if err != nil || len(days) != 1 || days[0].Source != usage.SourceDictation || days[0].InputTokens != 28 || days[0].OutputTokens != 90 || days[0].Turns != 2 {
		t.Fatalf("the person's own view = %+v, %v", days, err)
	}
}

func TestAHostedTranscriptionWithNoTokenCountsRecordsNull(t *testing.T) {
	for name, reported := range map[string]any{
		"no usage":       nil,
		"billed by time": map[string]any{"type": "duration", "seconds": 3},
		"empty usage":    map[string]any{},
		"negative":       map[string]any{"type": "tokens", "input_tokens": -1, "output_tokens": -5},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, alice, ws := apiEnv(t, fakeKey)
			e.api.usage = reported
			expect(t, alice.do(http.MethodPost, route(ws, "transcriptions"), speech()), http.StatusOK)
			rows := usageRows(t, e, alice.id, ws)
			if len(rows) != 1 || rows[0].InputTokens != nil || rows[0].OutputTokens != nil || rows[0].Turns != 1 {
				t.Fatalf("rows = %+v", rows)
			}
		})
	}
}

func TestMalformedUsageNeverFailsATranscriptionAndKeepsTheValidSiblingCount(t *testing.T) {
	over := json.RawMessage(`9223372036854775808`)
	huge := json.RawMessage(`9223372036854775807`)
	for name, tc := range map[string]struct {
		reported      any
		input, output *int64
	}{
		"fractional input":           {map[string]any{"type": "tokens", "input_tokens": 1.5, "output_tokens": 4}, nil, count(4)},
		"fractional output":          {map[string]any{"type": "tokens", "input_tokens": 3, "output_tokens": 0.25}, count(3), nil},
		"input past int64":           {map[string]any{"type": "tokens", "input_tokens": over, "output_tokens": 4}, nil, count(4)},
		"output implausibly large":   {map[string]any{"type": "tokens", "input_tokens": 3, "output_tokens": huge}, count(3), nil},
		"negative input":             {map[string]any{"type": "tokens", "input_tokens": -2, "output_tokens": 4}, nil, count(4)},
		"text count":                 {map[string]any{"type": "tokens", "input_tokens": "3", "output_tokens": 4}, nil, count(4)},
		"both invalid":               {map[string]any{"type": "tokens", "input_tokens": 1.5, "output_tokens": -1}, nil, nil},
		"usage is a string":          {"lots", nil, nil},
		"usage is a list":            {[]int{1, 2}, nil, nil},
		"type is not a string":       {map[string]any{"type": 7, "input_tokens": 3, "output_tokens": 4}, nil, nil},
		"unknown type":               {map[string]any{"type": "images", "input_tokens": 3, "output_tokens": 4}, nil, nil},
		"duration with token fields": {map[string]any{"type": "duration", "seconds": 3, "input_tokens": 3, "output_tokens": 4}, nil, nil},
		"no type is tokens":          {map[string]any{"input_tokens": 3, "output_tokens": 4}, count(3), count(4)},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, alice, ws := apiEnv(t, fakeKey)
			e.api.usage = tc.reported
			rec := alice.do(http.MethodPost, route(ws, "transcriptions"), speech())
			expect(t, rec, http.StatusOK)
			if got := decode[transcribeReply](t, rec); got.Text == "" || got.Engine != EngineAPI {
				t.Fatalf("reply = %+v, want the provider's text", got)
			}
			rows := usageRows(t, e, alice.id, ws)
			if len(rows) != 1 || rows[0].Turns != 1 || !equalCount(rows[0].InputTokens, tc.input) || !equalCount(rows[0].OutputTokens, tc.output) {
				t.Fatalf("rows = %+v", rows)
			}
		})
	}
}

func TestACallerWhoLeavesAfterTheProviderAnsweredStillRecordsTheTurnOnce(t *testing.T) {
	e, _, alice, ws := apiEnv(t, fakeKey)
	e.api.usage = map[string]any{"type": "tokens", "input_tokens": 14, "output_tokens": 45}
	callerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.svc.client.Transport = cancelAfterReply{next: e.svc.client.Transport, cancel: cancel}
	raw, err := json.Marshal(speech())
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, route(ws, "transcriptions"), bytes.NewReader(raw)).WithContext(callerCtx)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(alice.cookie)
	e.h.ServeHTTP(httptest.NewRecorder(), r)
	if callerCtx.Err() == nil {
		t.Fatal("the caller was never cancelled, so the test proves nothing")
	}
	rows := usageRows(t, e, alice.id, ws)
	if len(rows) != 1 || rows[0].Turns != 1 || !equalCount(rows[0].InputTokens, count(14)) || !equalCount(rows[0].OutputTokens, count(45)) {
		t.Fatalf("rows = %+v", rows)
	}
}

type cancelAfterReply struct {
	next   http.RoundTripper
	cancel context.CancelFunc
}

func (c cancelAfterReply) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := c.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	resp.Body = &cancelOnRead{ReadCloser: resp.Body, cancel: c.cancel}
	return resp, nil
}

type cancelOnRead struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnRead) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	if n > 0 {
		c.cancel()
	}
	return n, err
}

func TestOnlyOneReportedCountIsKeptAndTheOtherIsNull(t *testing.T) {
	e, _, alice, ws := apiEnv(t, fakeKey)
	e.api.usage = map[string]any{"type": "tokens", "input_tokens": 7}
	expect(t, alice.do(http.MethodPost, route(ws, "transcriptions"), speech()), http.StatusOK)
	rows := usageRows(t, e, alice.id, ws)
	if len(rows) != 1 || !equalCount(rows[0].InputTokens, count(7)) || rows[0].OutputTokens != nil {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestAHostedEngineWithoutAKeyIsNotFundedByTheWorkspace(t *testing.T) {
	e, _, alice, ws := apiEnv(t, "")
	e.api.usage = map[string]any{"type": "tokens", "input_tokens": 1, "output_tokens": 2}
	expect(t, alice.do(http.MethodPost, route(ws, "transcriptions"), speech()), http.StatusOK)
	rows := usageRows(t, e, alice.id, ws)
	if len(rows) != 1 || rows[0].Funding != nil {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestAFailedHostedTranscriptionRecordsNothing(t *testing.T) {
	e, _, alice, ws := apiEnv(t, fakeKey)
	e.api.usage = map[string]any{"type": "tokens", "input_tokens": 14, "output_tokens": 45}
	e.api.code = http.StatusUnauthorized
	expect(t, alice.do(http.MethodPost, route(ws, "transcriptions"), speech()), http.StatusBadGateway)
	if rows := usageRows(t, e, alice.id, ws); len(rows) != 0 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestTheLocalEngineRecordsNoUsage(t *testing.T) {
	e := newEnv(t, &fakeLocal{state: LocalState{State: LocalReady}, text: "local text"}, egress.Policy{})
	owner, ws := e.setup()
	alice := e.join(owner, ws, "alice")
	rec := alice.do(http.MethodPost, route(ws, "transcriptions"), speech())
	expect(t, rec, http.StatusOK)
	if got := decode[transcribeReply](t, rec); got.Engine != EngineLocal {
		t.Fatalf("reply = %+v", got)
	}
	if rows := usageRows(t, e, alice.id, ws); len(rows) != 0 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestHostedUsageStaysInItsWorkspace(t *testing.T) {
	e, owner, alice, ws := apiEnv(t, fakeKey)
	e.api.usage = map[string]any{"type": "tokens", "input_tokens": 3, "output_tokens": 4}
	expect(t, alice.do(http.MethodPost, route(ws, "transcriptions"), speech()), http.StatusOK)
	_, other := e.otherWorkspace(owner, ws)
	if rows := usageRows(t, e, alice.id, other); len(rows) != 0 {
		t.Fatalf("another workspace sees %+v", rows)
	}
}
