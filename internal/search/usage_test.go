package search

import (
	"net/http"
	"testing"
	"time"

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

func TestAQueryEmbeddingWithoutReportedTokensRecordsNull(t *testing.T) {
	for name, reported := range map[string]any{
		"no usage":    nil,
		"empty usage": map[string]any{},
		"negative":    map[string]any{"prompt_tokens": -3, "total_tokens": -3},
	} {
		t.Run(name, func(t *testing.T) {
			w := hybridWorld(t)
			w.e.embed.reports(reported)
			expect(t, w.search(w.alice, &w.team, "car"), http.StatusOK)
			rows := embeddingUsage(t, w, w.alice)
			if len(rows) != 1 || rows[0].Turns != 1 || rows[0].InputTokens != nil || rows[0].OutputTokens != nil {
				t.Fatalf("rows = %+v", rows)
			}
		})
	}
}

func TestATotalWithoutAPromptCountIsTheInput(t *testing.T) {
	w := hybridWorld(t)
	w.e.embed.reports(map[string]any{"total_tokens": 9})
	expect(t, w.search(w.alice, &w.team, "car"), http.StatusOK)
	rows := embeddingUsage(t, w, w.alice)
	if len(rows) != 1 || rows[0].InputTokens == nil || *rows[0].InputTokens != 9 {
		t.Fatalf("rows = %+v", rows)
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
	w.e.embedAll()
	if rows := embeddingUsage(t, w, w.owner); len(rows) != 1 || rows[0].Turns != 1 {
		t.Fatalf("the document job added usage: %+v", rows)
	}
	for _, u := range []*user{w.alice, w.bob} {
		if got := embeddingUsage(t, w, u); len(got) != 0 {
			t.Fatalf("the document job gave %d usage to a member: %+v", u.id, got)
		}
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
