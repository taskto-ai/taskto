package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

type entriesHook struct {
	Runtime
	before func(ctx context.Context, conv int64) error
}

func (h entriesHook) Entries(ctx context.Context, conv, before int64, limit int) (json.RawMessage, error) {
	if h.before != nil {
		if err := h.before(ctx, conv); err != nil {
			return nil, err
		}
	}
	return h.Runtime.Entries(ctx, conv, before, limit)
}

func (e *env) hookEntries(before func(ctx context.Context, conv int64) error) {
	e.svc.agent = func(context.Context) (Runtime, error) { return entriesHook{Runtime: e.rt, before: before}, nil }
}

func (e *env) recordEntryReads(reads *[]int64) {
	e.hookEntries(func(_ context.Context, conv int64) error {
		*reads = append(*reads, conv)
		return nil
	})
}

func (e *env) setHistory(agent int64, messages ...agentrt.Message) {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	if e.rt.rawEntries == nil {
		e.rt.rawEntries = map[int64][]json.RawMessage{}
	}
	entries := []json.RawMessage{}
	for i, m := range messages {
		raw, err := json.Marshal(map[string]any{
			"id": i + 1, "kind": "pi." + m.Role,
			"model": []map[string]any{{"role": m.Role, "content": []map[string]string{{"type": "text", "text": m.Text}}}},
		})
		if err != nil {
			e.t.Fatal(err)
		}
		entries = append(entries, raw)
	}
	e.rt.rawEntries[agent] = entries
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
	e.setHistory(agent,
		agentrt.Message{Role: "toolResult", Text: "hidden bay secret"},
		agentrt.Message{Role: "system", Text: "hidden bay instructions"},
		agentrt.Message{Role: "user", Text: "São Paulo [a.b]"},
		agentrt.Message{Role: "assistant", Text: strings.Repeat("海", 100) + "Bay" + strings.Repeat("🌊", 100)},
		agentrt.Message{Role: "assistant", Text: strings.Repeat("x", 300<<10)},
	)
	var reads []int64
	e.recordEntryReads(&reads)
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
			e.setHistory(id, agentrt.Message{Role: "assistant", Text: "Secret words"})
			lastID := e.agentID(last.ID)
			var reads []int64
			e.hookEntries(func(_ context.Context, agent int64) error {
				reads = append(reads, agent)
				if agent != lastID {
					return nil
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
				return nil
			})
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
	e.hookEntries(func(_ context.Context, id int64) error {
		reads = append(reads, id)
		if id == first {
			owner.expect(http.StatusNoContent, http.MethodDelete, path(ws, fmt.Sprintf("/%d/members/%d", older.ID, reader.id)), nil)
		}
		return nil
	})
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
	e.setHistory(e.agentID(old), agentrt.Message{Role: "user", Text: "oldest match"})
	for i := range sharedSearchBatch {
		e.shareWith(owner, ws, e.seed(ws, owner.id, "new", day(i+2), false), reader)
	}
	reads := 0
	e.hookEntries(func(context.Context, int64) error { reads++; return nil })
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
	e.hookEntries(func(context.Context, int64) error { return errors.New("private failure") })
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

func TestSharedSearchCursorStopsAtTheLastConversationSearched(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	var ids []int64
	for range sharedSearchBatch + 1 {
		id := owner.create(ws, nil).ID
		e.shareWith(owner, ws, id, reader)
		ids = append(ids, id)
	}
	newest, second, oldest := ids[len(ids)-1], ids[len(ids)-2], ids[0]
	e.setHistory(e.agentID(second), agentrt.Message{Role: "assistant", Text: "the needle is here"})
	e.svc.sharedWait = 150 * time.Millisecond
	slowAgent := e.agentID(newest)
	var slow atomic.Bool
	slow.Store(true)
	e.hookEntries(func(ctx context.Context, agent int64) error {
		if slow.Load() && agent == slowAgent {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	})
	first := reader.sharedPage(ws, map[string]any{"q": "needle"})
	if first.NextBefore != newest || !first.Incomplete || len(first.Results) != 0 {
		t.Fatalf("first page %+v, want the cursor at %d (oldest of the batch is %d)", first, newest, oldest)
	}
	slow.Store(false)
	e.svc.sharedWait = sharedSearchWait
	next := reader.sharedPage(ws, map[string]any{"q": "needle", "before": first.NextBefore})
	if len(next.Results) != 1 || next.Results[0].ConversationID != second || next.Incomplete {
		t.Fatalf("next page %+v, want the match in %d", next, second)
	}
}

func TestSharedSearchReadsMessagesFromBeforeACompaction(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	shared := owner.create(ws, nil)
	e.shareWith(owner, ws, shared.ID, reader)
	agent := e.agentID(shared.ID)
	e.setHistory(agent,
		agentrt.Message{Role: "user", Text: "the tangerine plan"},
		agentrt.Message{Role: "assistant", Text: "summary of earlier work"},
		agentrt.Message{Role: "user", Text: "latest question"},
	)
	e.rt.replies[agent] = []agentrt.Message{{Role: "assistant", Text: "summary of earlier work"}, {Role: "user", Text: "latest question"}}
	var calls []int64
	e.rt.onMessages = func(id int64) { calls = append(calls, id) }
	p := reader.sharedPage(ws, map[string]any{"q": "tangerine"})
	if len(p.Results) != 1 || p.Results[0].ConversationID != shared.ID || p.Incomplete || len(calls) != 0 {
		t.Fatalf("page %+v, active-context reads %v", p, calls)
	}
}

func TestSharedSearchPagesThroughALongHistory(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	shared := owner.create(ws, nil)
	e.shareWith(owner, ws, shared.ID, reader)
	messages := []agentrt.Message{{Role: "user", Text: "the earliest pearl"}}
	for i := range 2*maxPageEntries + 7 {
		messages = append(messages, agentrt.Message{Role: "assistant", Text: fmt.Sprintf("filler %d", i)})
	}
	e.setHistory(e.agentID(shared.ID), messages...)
	pages := 0
	e.hookEntries(func(context.Context, int64) error { pages++; return nil })
	p := reader.sharedPage(ws, map[string]any{"q": "pearl"})
	if len(p.Results) != 1 || p.Incomplete || pages != 3 {
		t.Fatalf("page %+v after %d entry pages", p, pages)
	}
}

func TestSharedSearchSkipsExpandedAttachmentsInTypedMessages(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	shared := owner.create(ws, nil)
	e.shareWith(owner, ws, shared.ID, reader)
	e.rt.rawEntries = map[int64][]json.RawMessage{e.agentID(shared.ID): {
		json.RawMessage(`{"id":1,"kind":"taskto.input","data":{"v":1,"author":1,"text":"typed apricot","files":[{"space":7,"path":"attachments/d/a.md"}]},"model":[{"role":"user","content":"typed apricot\n<file>secret quince</file>"}]}`),
		json.RawMessage(`{"id":2,"kind":"taskto.input","data":{"v":1,"author":1,"attached":[{"conversation":9,"title":"x"}]},"model":[{"role":"user","content":"<conversation>secret quince</conversation>"}]}`),
		json.RawMessage(`{"id":3,"kind":"taskto.input","data":{"v":1,"author":1,"private":true},"model":[{"role":"user","content":"secret quince from a check"}]}`),
	}}
	if p := reader.sharedPage(ws, map[string]any{"q": "quince"}); len(p.Results) != 0 || p.Incomplete {
		t.Fatalf("attachment text matched: %+v", p)
	}
	if p := reader.sharedPage(ws, map[string]any{"q": "apricot"}); len(p.Results) != 1 || p.Results[0].Snippet[1].Text != "apricot" {
		t.Fatalf("typed text: %+v", p)
	}
}
