package conversations

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/auth"
)

func (c *client) sharedPage(ws int64, body map[string]any) SharedSearchPage {
	c.e.t.Helper()
	rec := c.expect(http.StatusOK, http.MethodPost, path(ws, "/search-shared"), body)
	if rec.Header().Get("Cache-Control") != "no-store" {
		c.e.t.Fatal("cacheable shared search")
	}
	page := decode[SharedSearchPage](c.e.t, rec)
	nonnull.Require(c.e.t, page)
	return page
}

func TestSharedSearchOnlyReadsSharedMessages(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	other := e.invite(owner, ws, "other@example.com")
	second := e.workspace(owner, reader)
	e.shareWith(owner, second, owner.create(second, map[string]any{"title": "bay elsewhere"}).ID, reader)
	owner.create(ws, map[string]any{"title": "bay private"})
	reader.create(ws, map[string]any{"title": "bay personal"})
	shared := owner.create(ws, map[string]any{"title": "Trip"})
	e.shareWith(owner, ws, shared.ID, reader)
	agent := e.agentID(shared.ID)
	e.rt.replies[agent] = []agentrt.Message{
		{Role: "toolResult", Text: "hidden bay secret"},
		{Role: "system", Text: "hidden bay instructions"},
		{Role: "user", Text: "São Paulo [a.b]"},
		{Role: "assistant", Text: strings.Repeat("海", 100) + "Bay" + strings.Repeat("🌊", 100)},
		{Role: "assistant", Text: strings.Repeat("x", 300<<10)},
	}
	var reads []int64
	e.rt.onMessages = func(id int64) { reads = append(reads, id) }
	for _, c := range []*client{other, owner} {
		if p := c.sharedPage(ws, map[string]any{"q": "bay"}); len(p.Results) != 0 || p.Incomplete || p.NextBefore != 0 {
			t.Fatalf("non-viewer result: %+v", p)
		}
	}
	if len(reads) != 0 {
		t.Fatalf("read without shares: %v", reads)
	}
	for _, role := range []string{"viewer", "participant"} {
		owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/members/%d", shared.ID, reader.id)), map[string]any{"role": role})
		got := reader.sharedPage(ws, map[string]any{"q": "bay"})
		if len(got.Results) != 1 || got.Results[0].ConversationID != shared.ID || got.Incomplete {
			t.Fatalf("%s result: %+v", role, got)
		}
		want := []SharedSearchPiece{{Text: "…" + strings.Repeat("海", 64)}, {Text: "Bay", Match: true}, {Text: strings.Repeat("🌊", 64) + "…"}}
		if !slices.Equal(got.Results[0].Snippet, want) {
			t.Fatalf("snippet = %+v", got.Results[0].Snippet)
		}
		for _, q := range []string{"hidden", "aXb", "Paulo [a.b]\n海"} {
			if p := reader.sharedPage(ws, map[string]any{"q": q}); len(p.Results) != 0 {
				t.Fatalf("unexpected match for %q: %+v", q, p)
			}
		}
		if p := reader.sharedPage(ws, map[string]any{"q": "SÃO paulo [a.b]"}); len(p.Results) != 1 {
			t.Fatalf("literal query: %+v", p)
		}
	}
	for _, id := range reads {
		if id != agent {
			t.Fatalf("read another transcript: %v", reads)
		}
	}
	if e.count("SELECT count(*) FROM search_conversations") != 0 || e.count("SELECT count(*) FROM search_conversation_fts") != 0 {
		t.Fatal("shared search populated the index")
	}
}

func TestSharedSearchRechecksTheWholePageBeforeRelease(t *testing.T) {
	for _, change := range []string{"unshare", "owner disabled", "workspace left", "logout", "replacement", "revision"} {
		t.Run(change, func(t *testing.T) {
			e := newEnv(t, false)
			admin, ws := e.setup()
			owner := e.invite(admin, ws, "owner2@example.com")
			reader := e.invite(admin, ws, "reader@example.com")
			last := owner.create(ws, nil)
			first := owner.create(ws, map[string]any{"title": "Secret title"})
			e.shareWith(owner, ws, last.ID, reader)
			e.shareWith(owner, ws, first.ID, reader)
			id := e.agentID(first.ID)
			e.rt.replies[id] = []agentrt.Message{{Role: "assistant", Text: "Secret words"}}
			lastID := e.agentID(last.ID)
			var reads []int64
			e.rt.onMessages = func(agent int64) {
				reads = append(reads, agent)
				if agent != lastID {
					return
				}
				switch change {
				case "unshare":
					owner.expect(http.StatusNoContent, http.MethodDelete, path(ws, fmt.Sprintf("/%d/members/%d", first.ID, reader.id)), nil)
				case "owner disabled":
					admin.expect(http.StatusNoContent, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/members/%d/disable", ws, owner.id), nil)
				case "workspace left":
					admin.expect(http.StatusNoContent, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/members/%d", ws, reader.id), nil)
				case "logout":
					reader.expect(http.StatusNoContent, http.MethodPost, "/api/logout", nil)
				case "replacement":
					e.replaceConversation(first.ID, ws, admin, reader)
				case "revision":
					if _, err := e.db.Exec("UPDATE conversations SET updated_at = updated_at WHERE id = ?", first.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			rec := reader.do(http.MethodPost, path(ws, "/search-shared"), map[string]any{"q": "secret"})
			if !slices.Equal(reads, []int64{id, lastID}) || strings.Contains(rec.Body.String(), "Secret") {
				t.Fatalf("reads %v, response %s", reads, rec.Body)
			}
			if change == "logout" {
				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("after logout: %d", rec.Code)
				}
				return
			}
			if p := decode[SharedSearchPage](t, rec); rec.Code != http.StatusOK || !p.Incomplete || p.NextBefore != 0 || len(p.Results) != 0 {
				t.Fatalf("stale response: %s", rec.Body)
			}
		})
	}
}

func TestSharedSearchSkipsARevokedReadInTheBatch(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	older := owner.create(ws, nil)
	newer := owner.create(ws, nil)
	e.shareWith(owner, ws, older.ID, reader)
	e.shareWith(owner, ws, newer.ID, reader)
	first := e.agentID(newer.ID)
	var reads []int64
	e.rt.onMessages = func(id int64) {
		reads = append(reads, id)
		if id == first {
			owner.expect(http.StatusNoContent, http.MethodDelete, path(ws, fmt.Sprintf("/%d/members/%d", older.ID, reader.id)), nil)
		}
	}
	p := reader.sharedPage(ws, map[string]any{"q": "old"})
	if !p.Incomplete || len(p.Results) != 0 || !slices.Equal(reads, []int64{first}) {
		t.Fatalf("search %+v read %v", p, reads)
	}
}

func TestSharedSearchPagesAndRevalidation(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	old := e.seed(ws, owner.id, "old", day(1), true)
	e.shareWith(owner, ws, old, reader)
	e.rt.replies[e.agentID(old)] = []agentrt.Message{{Role: "user", Text: "oldest match"}}
	for i := range sharedSearchBatch {
		e.shareWith(owner, ws, e.seed(ws, owner.id, "new", day(i+2), false), reader)
	}
	reads := 0
	e.rt.onMessages = func(int64) { reads++ }
	first := reader.sharedPage(ws, map[string]any{"q": "match"})
	if first.NextBefore == 0 || len(first.Results) != 0 || first.Incomplete || reads != sharedSearchBatch {
		t.Fatalf("first: %+v reads %d", first, reads)
	}
	older := reader.sharedPage(ws, map[string]any{"q": "match", "before": first.NextBefore})
	if older.NextBefore != 0 || len(older.Results) != 1 || older.Results[0].ConversationID != old || !older.Results[0].Archived || len(older.Results[0].Snippet) == 0 {
		t.Fatalf("older: %+v", older)
	}
	check := map[string]any{"before": first.NextBefore, "check_only": true}
	if p := reader.sharedPage(ws, check); p.Version == "" || p.Version != older.Version || len(p.Results) != 0 {
		t.Fatalf("check: %+v", p)
	}
	owner.expect(http.StatusNoContent, http.MethodDelete, path(ws, fmt.Sprintf("/%d/members/%d", old, reader.id)), nil)
	if p := reader.sharedPage(ws, check); p.Version == older.Version || len(p.Results) != 0 {
		t.Fatalf("check after revocation: %+v", p)
	}
	if p := reader.sharedPage(ws, map[string]any{"q": "match", "before": first.NextBefore}); len(p.Results) != 0 || p.Incomplete || reads != sharedSearchBatch+1 {
		t.Fatalf("revoked: %+v reads %d", p, reads)
	}
}

func TestSharedSearchUnavailableAndInvalid(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, owner.create(ws, map[string]any{"title": "Survey"}).ID, reader)
	e.rt.messagesErr = errors.New("private failure")
	if p := reader.sharedPage(ws, map[string]any{"q": "survey"}); !p.Incomplete || len(p.Results) != 1 || len(p.Results[0].Snippet) != 0 {
		t.Fatalf("title during outage: %+v", p)
	}
	if p := reader.sharedPage(ws, map[string]any{"q": "failure"}); !p.Incomplete || len(p.Results) != 0 {
		t.Fatalf("transcript during outage: %+v", p)
	}
	url := path(ws, "/search-shared")
	for _, req := range []map[string]any{{"q": "   "}, {"q": strings.Repeat("海", 167)}, {"q": "x", "before": -1}} {
		reader.expect(http.StatusBadRequest, http.MethodPost, url, req)
	}
	(&client{e: e}).expect(http.StatusUnauthorized, http.MethodPost, url, map[string]any{"q": "survey"})
	req := httptest.NewRequest(http.MethodPost, url, strings.NewReader(`{"q":"survey"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Authorization", "Bearer "+auth.AccessTokenPrefix+"unused")
	req.AddCookie(reader.cookie)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || decode[apiError](t, rec).Code != "token_refused" {
		t.Fatalf("token: %d %s", rec.Code, rec.Body)
	}
}
