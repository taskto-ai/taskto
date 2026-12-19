package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/usage"
)

func embeddingUsage(t *testing.T, w *world, u *user) []usage.Row {
	t.Helper()
	rows, err := usage.Detail(ctx, w.e.db, u.id, w.ws, time.Now().AddDate(0, 0, -1), time.Now().AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func embeddingTurns(t *testing.T, w *world) int64 {
	t.Helper()
	var n int64
	if err := w.e.db.QueryRow(`SELECT ifnull(sum(turns), 0) FROM agent_usage_daily WHERE source = ?`, usage.SourceEmbeddings).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (w *world) indexTeam() {
	w.e.t.Helper()
	must[string](w.e.t)(w.e.idx.Sync(ctx, w.team))
	w.e.embedAll()
}

func hybridWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.setModel()
	w.put(w.owner, w.team, "garage.md", "# Garage\n\nThe sedan is parked here.")
	w.e.embedAll()
	return w
}

func TestAQueryEmbeddingRecordsTheReportedTokensForTheSearchingPerson(t *testing.T) {
	w := hybridWorld(t)
	before := embeddingTurns(t, w)
	w.e.embed.reports(map[string]any{"prompt_tokens": 7, "total_tokens": 7})
	rec := w.search(w.alice, &w.team, "car")
	expect(t, rec, http.StatusOK)
	if got := decode[Results](t, rec); got.Mode != ModeHybrid {
		t.Fatalf("mode = %s", got.Mode)
	}

	rows := embeddingUsage(t, w, w.alice)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	r := rows[0]
	if r.Source != usage.SourceEmbeddings || r.Model == nil || *r.Model != fakeModel || r.Engine == "" ||
		r.Funding == nil || *r.Funding != usage.FundingWorkspaceKey || r.InputTokens == nil || *r.InputTokens != 7 ||
		r.OutputTokens == nil || *r.OutputTokens != 0 || r.CacheReadTokens != nil || r.CacheWriteTokens != nil || r.Turns != 1 {
		t.Fatalf("row = %+v", r)
	}
	if got := embeddingUsage(t, w, w.bob); len(got) != 0 {
		t.Fatalf("someone who didn't search has usage: %+v", got)
	}
	if after := embeddingTurns(t, w); after != before+1 {
		t.Fatalf("turns went from %d to %d, want one more", before, after)
	}
	days, err := usage.Daily(ctx, w.e.db, w.alice.id, w.ws, time.Now().AddDate(0, 0, -1), time.Now().AddDate(0, 0, 1))
	if err != nil || len(days) != 1 || days[0].Source != usage.SourceEmbeddings || days[0].InputTokens != 7 || days[0].Turns != 1 {
		t.Fatalf("the person's own view = %+v, %v", days, err)
	}
}

func TestAQueryEmbeddingWithoutUsableTokenCountsRecordsTheTurnWithNull(t *testing.T) {
	huge := json.RawMessage(`9223372036854775807`)
	over := json.RawMessage(`9223372036854775808`)
	for name, reported := range map[string]any{
		"no usage":             nil,
		"empty usage":          map[string]any{},
		"usage is not object":  "lots",
		"negative":             map[string]any{"prompt_tokens": -3, "total_tokens": -3},
		"fractional":           map[string]any{"prompt_tokens": 1.5, "total_tokens": 1.5},
		"past int64":           map[string]any{"prompt_tokens": over, "total_tokens": over},
		"implausibly large":    map[string]any{"prompt_tokens": huge, "total_tokens": huge},
		"text":                 map[string]any{"prompt_tokens": "7", "total_tokens": "7"},
		"negative prompt only": map[string]any{"prompt_tokens": -3, "total_tokens": 9},
		"invalid prompt only":  map[string]any{"prompt_tokens": 2.5, "total_tokens": 9},
	} {
		t.Run(name, func(t *testing.T) {
			w := hybridWorld(t)
			w.e.embed.reports(reported)
			rec := w.search(w.alice, &w.team, "car")
			expect(t, rec, http.StatusOK)
			if got := decode[Results](t, rec); got.Mode != ModeHybrid {
				t.Fatalf("mode = %s, want the search to go on with the provider's answer", got.Mode)
			}
			rows := embeddingUsage(t, w, w.alice)
			if len(rows) != 1 || rows[0].Turns != 1 || rows[0].InputTokens != nil || rows[0].OutputTokens != nil {
				t.Fatalf("rows = %+v", rows)
			}
		})
	}
}

func TestAQueryEmbeddingKeepsTheCountsThatAreValid(t *testing.T) {
	for name, tc := range map[string]struct {
		reported any
		input    int64
	}{
		"unequal prompt and total": {map[string]any{"prompt_tokens": 5, "total_tokens": 9}, 5},
		"prompt with bad total":    {map[string]any{"prompt_tokens": 5, "total_tokens": 2.5}, 5},
		"prompt with negative sum": {map[string]any{"prompt_tokens": 6, "total_tokens": -1}, 6},
		"total only":               {map[string]any{"total_tokens": 9}, 9},
		"null prompt, valid total": {map[string]any{"prompt_tokens": nil, "total_tokens": 9}, 9},
		"zero":                     {map[string]any{"prompt_tokens": 0, "total_tokens": 0}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			w := hybridWorld(t)
			w.e.embed.reports(tc.reported)
			expect(t, w.search(w.alice, &w.team, "car"), http.StatusOK)
			rows := embeddingUsage(t, w, w.alice)
			if len(rows) != 1 || rows[0].InputTokens == nil || *rows[0].InputTokens != tc.input ||
				rows[0].OutputTokens == nil || *rows[0].OutputTokens != 0 {
				t.Fatalf("rows = %+v", rows)
			}
		})
	}
}

func TestAFailedQueryEmbeddingRecordsNothing(t *testing.T) {
	w := hybridWorld(t)
	w.e.embed.reports(map[string]any{"prompt_tokens": 7, "total_tokens": 7})
	before := embeddingTurns(t, w)
	w.e.embed.fail.Store(true)
	rec := w.search(w.alice, &w.team, "car")
	expect(t, rec, http.StatusOK)
	if got := decode[Results](t, rec); got.Mode != ModeFullText {
		t.Fatalf("mode = %s", got.Mode)
	}
	if got := embeddingUsage(t, w, w.alice); len(got) != 0 {
		t.Fatalf("rows = %+v", got)
	}
	if after := embeddingTurns(t, w); after != before {
		t.Fatalf("turns went from %d to %d", before, after)
	}
}

func TestSearchesThatEmbedNothingRecordNothing(t *testing.T) {
	w := newWorld(t)
	w.put(w.owner, w.team, "garage.md", "# Garage\n\nThe sedan is parked here.")
	expect(t, w.search(w.alice, &w.team, "sedan"), http.StatusOK)
	expect(t, w.search(w.mallory, &w.team, "sedan"), http.StatusNotFound)
	if n := embeddingTurns(t, w); n != 0 {
		t.Fatalf("%d turns recorded with no embeddings model and no access", n)
	}
	w.e.embed.reports(map[string]any{"prompt_tokens": 7, "total_tokens": 7})
	w.setModel()
	before := embeddingTurns(t, w)
	expect(t, w.search(w.mallory, &w.team, "sedan"), http.StatusNotFound)
	if got := embeddingUsage(t, w, w.mallory); len(got) != 0 || embeddingTurns(t, w) != before {
		t.Fatalf("someone who can't read the space has usage: %+v", got)
	}
}

func TestAnAdminsProbeOfTheModelIsTheirOwnUsage(t *testing.T) {
	w := newWorld(t)
	w.e.embed.reports(map[string]any{"prompt_tokens": 2, "total_tokens": 2})
	w.setModel()
	rows := embeddingUsage(t, w, w.owner)
	if len(rows) != 1 || rows[0].Source != usage.SourceEmbeddings || rows[0].InputTokens == nil || *rows[0].InputTokens != 2 || rows[0].Turns != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	w.put(w.owner, w.team, "garage.md", "# Garage\n\nThe sedan is parked here.")
	w.indexTeam()
	if rows := embeddingUsage(t, w, w.owner); len(rows) != 1 || rows[0].Turns != 1 {
		t.Fatalf("the document job added usage to the admin: %+v", rows)
	}
	for _, u := range []*user{w.alice, w.bob} {
		if got := embeddingUsage(t, w, u); len(got) != 0 {
			t.Fatalf("the document job gave %d usage to a member: %+v", u.id, got)
		}
	}
}

func TestAnAdminsProbeWithMalformedUsageStillSavesTheModel(t *testing.T) {
	w := newWorld(t)
	w.e.embed.reports(map[string]any{"prompt_tokens": 1.5, "total_tokens": json.RawMessage(`9223372036854775808`)})
	w.setModel()
	rows := embeddingUsage(t, w, w.owner)
	if len(rows) != 1 || rows[0].Turns != 1 || rows[0].InputTokens != nil || rows[0].OutputTokens != nil {
		t.Fatalf("rows = %+v", rows)
	}
}

type workspaceRow struct {
	Engine, Model, Funding string
	Input, Output          sql.NullInt64
	Turns                  int64
}

func workspaceUsage(t *testing.T, w *world) []workspaceRow {
	t.Helper()
	rows, err := w.e.db.Query(`SELECT engine, model, funding, input_tokens, output_tokens, turns FROM agent_usage_daily
		WHERE user_id IS NULL AND workspace_id = ? AND source = ? ORDER BY engine, model, funding`, w.ws, usage.SourceEmbeddings)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []workspaceRow
	for rows.Next() {
		var r workspaceRow
		if err := rows.Scan(&r.Engine, &r.Model, &r.Funding, &r.Input, &r.Output, &r.Turns); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTheDocumentJobRecordsWorkspaceSpendForEachProviderCall(t *testing.T) {
	w := newWorld(t)
	w.e.embed.reports(map[string]any{"prompt_tokens": 3, "total_tokens": 3})
	w.setModel()
	if got := workspaceUsage(t, w); len(got) != 0 {
		t.Fatalf("workspace rows before any document: %+v", got)
	}
	w.put(w.owner, w.team, "garage.md", "# Garage\n\nThe sedan is parked here.")
	w.put(w.owner, w.team, "boat.md", "# Boat\n\nThe ocean is wide.")
	calls := w.e.embed.calls.Load()
	w.indexTeam()
	made := w.e.embed.calls.Load() - calls
	if made < 2 {
		t.Fatalf("the job made %d calls, want at least one per document", made)
	}
	got := workspaceUsage(t, w)
	if len(got) != 1 {
		t.Fatalf("rows = %+v", got)
	}
	r := got[0]
	if r.Model != fakeModel || r.Funding != string(usage.FundingWorkspaceKey) || r.Engine == "" || r.Turns != made ||
		!r.Input.Valid || r.Input.Int64 != 3*made || !r.Output.Valid || r.Output.Int64 != 0 {
		t.Fatalf("row = %+v after %d calls", r, made)
	}
	for _, u := range []*user{w.alice, w.bob, w.mallory} {
		if rows := embeddingUsage(t, w, u); len(rows) != 0 {
			t.Fatalf("a person has the job's usage: %+v", rows)
		}
	}
	if rows := embeddingUsage(t, w, w.owner); len(rows) != 1 || rows[0].Turns != 1 {
		t.Fatalf("the admin's own rows = %+v, want only their model check", rows)
	}
	days, err := usage.Daily(ctx, w.e.db, w.owner.id, w.ws, time.Now().AddDate(0, 0, -1), time.Now().AddDate(0, 0, 1))
	if err != nil || len(days) != 1 || days[0].Turns != 1 {
		t.Fatalf("the admin's own view = %+v, %v", days, err)
	}
	calls = w.e.embed.calls.Load()
	w.e.embedAll()
	if w.e.embed.calls.Load() != calls || workspaceUsage(t, w)[0].Turns != made {
		t.Fatal("an idle job recorded usage")
	}
}

func TestTheDocumentJobDoesNotRecordACallThatFailedAndRecordsTheRetryOnce(t *testing.T) {
	w := newWorld(t)
	w.e.embed.reports(map[string]any{"prompt_tokens": 3, "total_tokens": 3})
	w.setModel()
	w.put(w.owner, w.team, "garage.md", "# Garage\n\nThe sedan is parked here.")
	must[string](t)(w.e.idx.Sync(ctx, w.team))
	w.e.embed.fail.Store(true)
	if _, err := w.e.idx.embedPending(ctx); err != nil {
		t.Fatal(err)
	}
	if got := workspaceUsage(t, w); len(got) != 0 {
		t.Fatalf("a failed call was recorded: %+v", got)
	}
	w.e.embed.fail.Store(false)
	w.e.idx.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	w.e.embedAll()
	got := workspaceUsage(t, w)
	if len(got) != 1 || got[0].Turns != 1 {
		t.Fatalf("rows = %+v, want the one successful call", got)
	}
}

func TestTheDocumentJobStaysWorkingWhenTheUsageIsMalformed(t *testing.T) {
	w := newWorld(t)
	w.e.embed.reports(map[string]any{"prompt_tokens": 1.5, "total_tokens": -2})
	w.setModel()
	w.put(w.owner, w.team, "garage.md", "# Garage\n\nThe sedan is parked here.")
	w.indexTeam()
	var tries int
	if err := w.e.db.QueryRow(`SELECT max(embed_tries) FROM search_docs`).Scan(&tries); err != nil || tries != 0 {
		t.Fatalf("embed_tries = %d, %v", tries, err)
	}
	var chunks int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM search_chunks`).Scan(&chunks); err != nil || chunks == 0 {
		t.Fatalf("chunks = %d, %v", chunks, err)
	}
	got := workspaceUsage(t, w)
	if len(got) != 1 || got[0].Turns != 1 || got[0].Input.Valid || got[0].Output.Valid {
		t.Fatalf("rows = %+v", got)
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

func TestACallerWhoLeavesAfterTheProviderAnsweredStillRecordsTheTurnOnce(t *testing.T) {
	w := hybridWorld(t)
	w.e.embed.reports(map[string]any{"prompt_tokens": 7, "total_tokens": 7})
	callerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	w.e.idx.client.Transport = cancelAfterReply{next: w.e.idx.client.Transport, cancel: cancel}
	spaces, err := w.e.spaces.Readable(ctx, w.alice.id, w.ws)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.e.idx.Search(callerCtx, w.e.spaces, w.alice.id, w.ws, spaces, Query{Text: "car"})
	if callerCtx.Err() == nil {
		t.Fatal("the caller was never cancelled, so the test proves nothing")
	}
	rows := embeddingUsage(t, w, w.alice)
	if len(rows) != 1 || rows[0].Turns != 1 || rows[0].InputTokens == nil || *rows[0].InputTokens != 7 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestAFullTextSearchByGetNeverCallsTheProviderAndWritesNothing(t *testing.T) {
	w := hybridWorld(t)
	w.e.embed.reports(map[string]any{"prompt_tokens": 7, "total_tokens": 7})
	calls, turns := w.e.embed.calls.Load(), embeddingTurns(t, w)

	for _, sp := range []*access.Space{&w.team, nil} {
		rec := w.searchGet(w.alice, sp, "sedan")
		expect(t, rec, http.StatusOK)
		got := decode[Results](t, rec)
		if got.Mode != ModeFullText || len(got.Results) != 1 || got.Results[0].Path != "garage.md" {
			t.Fatalf("results = %+v", got)
		}
	}
	if w.e.embed.calls.Load() != calls || embeddingTurns(t, w) != turns || len(embeddingUsage(t, w, w.alice)) != 0 {
		t.Fatal("a GET search reached the embeddings provider or recorded usage")
	}

	rec := w.search(w.alice, &w.team, "car")
	expect(t, rec, http.StatusOK)
	if got := decode[Results](t, rec); got.Mode != ModeHybrid {
		t.Fatalf("mode = %s", got.Mode)
	}
	if w.e.embed.calls.Load() != calls+1 || embeddingTurns(t, w) != turns+1 {
		t.Fatalf("a POST search made %d calls and recorded %d turns, want 1 and 1", w.e.embed.calls.Load()-calls, embeddingTurns(t, w)-turns)
	}
}

func TestAPostSearchIsCheckedLikeEveryStateChange(t *testing.T) {
	w := hybridWorld(t)
	calls, turns := w.e.embed.calls.Load(), embeddingTurns(t, w)
	target := w.searchTarget(&w.team)

	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"q":"car"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	r.AddCookie(w.alice.cookie)
	rec := httptest.NewRecorder()
	w.e.h.ServeHTTP(rec, r)
	expect(t, rec, http.StatusForbidden)

	r = httptest.NewRequest(http.MethodPost, target, strings.NewReader(`q=car`))
	r.Header.Set("Content-Type", "text/plain")
	r.AddCookie(w.alice.cookie)
	rec = httptest.NewRecorder()
	w.e.h.ServeHTTP(rec, r)
	expect(t, rec, http.StatusUnsupportedMediaType)

	expect(t, w.alice.do(http.MethodPost, target, map[string]any{"q": "car", "limit": -1}), http.StatusBadRequest)
	expect(t, w.alice.do(http.MethodPost, target, map[string]any{"q": "car", "extra": 1}), http.StatusBadRequest)
	expect(t, w.mallory.do(http.MethodPost, target, map[string]any{"q": "car"}), http.StatusNotFound)
	if w.e.embed.calls.Load() != calls || embeddingTurns(t, w) != turns {
		t.Fatalf("a refused POST search reached the provider or recorded usage: %d calls, %d turns", w.e.embed.calls.Load()-calls, embeddingTurns(t, w)-turns)
	}
}

func TestAnEndpointWithoutAKeyIsNotFundedByTheWorkspace(t *testing.T) {
	w := newWorld(t)
	used := int64(4)
	w.e.idx.recordEmbedUsage(ctx, w.alice.id, w.ws, providers.Endpoint{Provider: "local-embedder"}, fakeModel, embedUsage{input: &used})
	rows := embeddingUsage(t, w, w.alice)
	if len(rows) != 1 || rows[0].Funding != nil || rows[0].Engine != "local-embedder" || *rows[0].InputTokens != 4 {
		t.Fatalf("rows = %+v", rows)
	}
}
