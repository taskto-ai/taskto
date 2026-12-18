package speech

import (
	"net/http"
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

func TestAHostedSynthesisRecordsOneTurnWithNullCountsForTheListeningPerson(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	reader := e.join(owner, ws, "reader")
	e.replies.allow(1, owner.id, true)
	e.replies.allow(1, reader.id, true)
	e.useAPI(owner, ws)

	expect(t, reader.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusOK)
	expect(t, reader.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusOK)

	rows := usageRows(t, e, reader.id, ws)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	r := rows[0]
	if r.Source != usage.SourceSpeech || r.Engine != EngineAPI || r.Model == nil || *r.Model != "tts-test" ||
		r.Funding == nil || *r.Funding != usage.FundingWorkspaceKey || r.InputTokens != nil || r.OutputTokens != nil ||
		r.CacheReadTokens != nil || r.CacheWriteTokens != nil || r.Turns != 2 {
		t.Fatalf("row = %+v", r)
	}
	if got := usageRows(t, e, owner.id, ws); len(got) != 0 {
		t.Fatalf("the admin who set the engine up has usage: %+v", got)
	}
	days, err := usage.Daily(ctx, e.db, reader.id, ws, time.Now().AddDate(0, 0, -1), time.Now().AddDate(0, 0, 1))
	if err != nil || len(days) != 1 || days[0].Source != usage.SourceSpeech || days[0].InputTokens != 0 || days[0].Turns != 2 {
		t.Fatalf("the person's own view = %+v, %v", days, err)
	}
}

func TestAFailedHostedSynthesisRecordsNothing(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	e.useAPI(owner, ws)
	e.api.code = http.StatusServiceUnavailable
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusBadGateway)
	e.api.code = http.StatusOK
	e.api.reply = []byte("not audio")
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusBadGateway)
	if rows := usageRows(t, e, owner.id, ws); len(rows) != 0 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestARefusedSynthesisReachesNoProviderAndRecordsNothing(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	outsider := e.join(owner, ws, "outsider")
	e.replies.allow(1, owner.id, true)
	e.useAPI(owner, ws)
	expect(t, outsider.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusNotFound)
	if rows := usageRows(t, e, outsider.id, ws); len(rows) != 0 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestTheLocalVoiceRecordsNoUsage(t *testing.T) {
	local := &fakeLocal{}
	e := newEnv(t, egress.Policy{}, func(c *Config) { c.Local = local })
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusOK)
	if len(local.texts) != 1 {
		t.Fatalf("the local voice was not used: %v", local.texts)
	}
	if rows := usageRows(t, e, owner.id, ws); len(rows) != 0 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestAHostedEngineWithoutAKeyIsNotFundedByTheWorkspace(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "api", "api": map[string]any{
		"base_url": e.api.URL + "/v1/", "model": "tts-test", "voice": "nova",
	}}), http.StatusOK)
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusOK)
	rows := usageRows(t, e, owner.id, ws)
	if len(rows) != 1 || rows[0].Funding != nil {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestHostedSpeechUsageStaysInItsWorkspace(t *testing.T) {
	e := newEnv(t, egress.Policy{})
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)
	e.useAPI(owner, ws)
	expect(t, owner.do(http.MethodPost, route(ws, "synthesis"), ask(1)), http.StatusOK)
	_, other := e.otherWorkspace(owner, ws)
	if rows := usageRows(t, e, owner.id, other); len(rows) != 0 {
		t.Fatalf("another workspace sees %+v", rows)
	}
}
