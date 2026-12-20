package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

const day = 24 * time.Hour

func (e *env) tokensPath(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/tokens", ws) }

func (e *env) membersPath(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/members", ws) }

func (e *env) tokenCount() int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM access_tokens`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) tokenWithExpiry(c *client, ws int64, expires *time.Time) string {
	e.t.Helper()
	body := map[string]any{"name": "laptop"}
	if expires != nil {
		body["expires_at"] = expires.UTC().Format(time.RFC3339)
	}
	rec := c.do(http.MethodPost, e.tokensPath(ws), body)
	expect(e.t, rec, http.StatusCreated)
	return decode[struct {
		Token string `json:"token"`
	}](e.t, rec).Token
}

func TestACapRefusesATokenWithNoExpiryOrALongerOneAndRecordsNothing(t *testing.T) {
	e := newEnv(t, Options{AccessTokenMaxAge: 90 * day})
	owner, ws := e.setup()
	over := e.now.Add(91 * day)
	exact := e.now.Add(90*day + time.Minute)
	for name, body := range map[string]map[string]any{
		"no expiry":      {"name": "laptop"},
		"a longer one":   {"name": "laptop", "expires_at": over.Format(time.RFC3339)},
		"just past it":   {"name": "laptop", "expires_at": exact.Format(time.RFC3339)},
		"with a scope":   {"name": "laptop", "read_conversations": true},
		"far in future":  {"name": "laptop", "expires_at": "2099-01-01T00:00:00Z"},
		"a stale expiry": {"name": "laptop", "expires_at": e.now.Add(-time.Hour).Format(time.RFC3339)},
	} {
		rec := owner.do(http.MethodPost, e.tokensPath(ws), body)
		want, code := http.StatusBadRequest, apierr.CodeTokenExpiryOverLimit
		if name == "a stale expiry" {
			code = apierr.CodeTokenExpiryInvalid
		}
		expect(t, rec, want)
		got := decode[struct {
			Code   string         `json:"code"`
			Params map[string]any `json:"params"`
		}](t, rec)
		if got.Code != string(code) {
			t.Errorf("%s: code %q, want %q", name, got.Code, code)
		}
		if code == apierr.CodeTokenExpiryOverLimit && got.Params["max_days"] != float64(90) {
			t.Errorf("%s: params %v", name, got.Params)
		}
	}
	if e.tokenCount() != 0 || len(e.events(audit.AccessTokenCreated)) != 0 {
		t.Fatalf("a refused token wrote: %d tokens, %d events", e.tokenCount(), len(e.events(audit.AccessTokenCreated)))
	}

	within := e.now.Add(89 * day)
	e.tokenWithExpiry(owner, ws, &within)
	limit := e.now.Add(90 * day)
	e.tokenWithExpiry(owner, ws, &limit)
	if e.tokenCount() != 2 || len(e.events(audit.AccessTokenCreated)) != 2 {
		t.Fatalf("%d tokens and %d events", e.tokenCount(), len(e.events(audit.AccessTokenCreated)))
	}
}

func TestWithTheCapOffATokenKeepsTodaysBehaviour(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	forever := e.tokenWithExpiry(owner, ws, nil)
	far := e.now.Add(3650 * day)
	long := e.tokenWithExpiry(owner, ws, &far)
	list := decode[TokenList](t, owner.do(http.MethodGet, e.tokensPath(ws), nil))
	if list.MaxDays != nil || len(list.Tokens) != 2 {
		t.Fatalf("the list: %+v", list)
	}
	e.advance(2000 * day)
	for _, token := range []string{forever, long} {
		if got := e.withToken(token, http.MethodGet, e.membersPath(ws), nil); got != http.StatusOK {
			t.Fatalf("an old token with no cap: %d", got)
		}
	}
}

func TestATokenOlderThanTheCapIsRefusedOnUseAndOneWithinItWorks(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	old := e.tokenWithExpiry(owner, ws, nil)
	e.advance(60 * day)
	owner = e.loginAs("owner@example.com", ownerPassword, firefoxMac)
	young := e.tokenWithExpiry(owner, ws, nil)
	e.advance(40 * day)

	e.svc.SetAccessTokenMaxAge(90 * day)
	if got := e.withToken(old, http.MethodGet, e.membersPath(ws), nil); got != http.StatusUnauthorized {
		t.Fatalf("a token 100 days old under a 90 day cap: %d", got)
	}
	if got := e.withToken(young, http.MethodGet, e.membersPath(ws), nil); got != http.StatusOK {
		t.Fatalf("a token 40 days old under a 90 day cap: %d", got)
	}
	rec := e.client().req(http.MethodGet, e.membersPath(ws), nil)
	rec.Header.Set("Authorization", "Bearer "+old)
	refused := e.client().send(rec)
	if got := decode[struct{ Code string }](t, refused).Code; got != string(apierr.CodeTokenInvalid) {
		t.Fatalf("the refusal's code: %q", got)
	}

	e.advance(51 * day)
	if got := e.withToken(young, http.MethodGet, e.membersPath(ws), nil); got != http.StatusUnauthorized {
		t.Fatalf("the young token at 91 days: %d", got)
	}

	e.svc.SetAccessTokenMaxAge(0)
	if got := e.withToken(old, http.MethodGet, e.membersPath(ws), nil); got != http.StatusOK {
		t.Fatalf("with the cap off again: %d", got)
	}
}

func TestACapLeavesAnotherMembersTokensAndListsAlone(t *testing.T) {
	e := newEnv(t, Options{AccessTokenMaxAge: 30 * day})
	owner, ws := e.setup()
	member, _ := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	soon := e.now.Add(10 * day)
	mine := e.tokenWithExpiry(owner, ws, &soon)
	theirs := e.tokenWithExpiry(member, ws, &soon)

	list := decode[TokenList](t, member.do(http.MethodGet, e.tokensPath(ws), nil))
	if list.MaxDays == nil || *list.MaxDays != 30 || len(list.Tokens) != 1 {
		t.Fatalf("a member's list: %+v", list)
	}
	var ownersID int64
	if err := e.db.QueryRow(`SELECT id FROM access_tokens WHERE user_id = ?`, e.userID(owner)).Scan(&ownersID); err != nil {
		t.Fatal(err)
	}
	expect(t, member.do(http.MethodDelete, fmt.Sprintf("%s/%d", e.tokensPath(ws), ownersID), nil), http.StatusNotFound)
	if e.tokenCount() != 2 {
		t.Fatalf("a member revoked another's token: %d left", e.tokenCount())
	}
	for _, token := range []string{mine, theirs} {
		if got := e.withToken(token, http.MethodGet, e.membersPath(ws), nil); got != http.StatusOK {
			t.Fatalf("a token within the cap: %d", got)
		}
	}
}

func TestCountingAndEndingTheTokensACapCutsOff(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	e.tokenWithExpiry(owner, ws, nil)
	soon := e.now.Add(5 * day)
	e.tokenWithExpiry(owner, ws, &soon)
	e.advance(3 * day)
	e.tokenWithExpiry(owner, ws, nil)
	e.advance(1 * day)

	ctx := context.Background()
	now := e.now
	n, err := CountAccessTokensBefore(ctx, e.db, now.Add(-2*day), now)
	if err != nil || n != 2 {
		t.Fatalf("counted %d, %v: want the two older than two days", n, err)
	}
	if n, _ := CountAccessTokensBefore(ctx, e.db, now.Add(-10*day), now); n != 0 {
		t.Fatalf("counted %d older than ten days", n)
	}
	e.advance(2 * day)
	if n, _ := CountAccessTokensBefore(ctx, e.db, e.now.Add(-2*day), e.now); n != 2 {
		t.Fatalf("an expired token was counted: %d", n)
	}

	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := EndAccessTokensOutside(ctx, tx, []time.Duration{0}, e.now); err != nil {
		t.Fatal(err)
	}
	if err := EndAccessTokensOutside(ctx, tx, []time.Duration{0, 4 * day, 9 * day}, e.now); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if e.tokenCount() != 2 {
		t.Fatalf("%d tokens left, want the expired one and the one made three days after the first", e.tokenCount())
	}
}

func (e *env) scopedToken(c *client, ws int64) (string, Token) {
	e.t.Helper()
	rec := c.do(http.MethodPost, e.tokensPath(ws), map[string]any{"name": "reader", "read_conversations": true})
	expect(e.t, rec, http.StatusCreated)
	raw := decode[struct {
		Token string `json:"token"`
	}](e.t, rec).Token
	_, token, err := e.svc.LookupToken(context.Background(), raw)
	if err != nil {
		e.t.Fatal(err)
	}
	return raw, token
}

func TestATokenOlderThanTheCapCannotReadConversationsOrActAsAnAssistant(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	user := e.userID(owner)
	_, token := e.scopedToken(owner, ws)
	ctx := context.Background()
	client := AssistantClient{Accounts: e.svc, User: user, Token: token}
	if allowed, err := e.svc.CanReadConversations(ctx, user, token); err != nil || !allowed {
		t.Fatalf("with no cap: %v, %v", allowed, err)
	}
	if err := client.Check(ctx, nil); err != nil {
		t.Fatalf("with no cap: %v", err)
	}

	e.advance(40 * day)
	e.svc.SetAccessTokenMaxAge(30 * day)
	if allowed, err := e.svc.CanReadConversations(ctx, user, token); err != nil || allowed {
		t.Fatalf("an over-cap token may read conversations: %v, %v", allowed, err)
	}
	if err := client.Check(ctx, nil); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("an over-cap token passed the assistant check: %v", err)
	}

	e.svc.SetAccessTokenMaxAge(60 * day)
	if allowed, err := e.svc.CanReadConversations(ctx, user, token); err != nil || !allowed {
		t.Fatalf("within a longer cap: %v, %v", allowed, err)
	}
	if err := client.Check(ctx, nil); err != nil {
		t.Fatalf("within a longer cap: %v", err)
	}
}

func TestAnOverCapTokenIsNotListedAndMakingANewOneFreesItsRow(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	e.tokenWithExpiry(owner, ws, nil)
	e.advance(40 * day)
	e.svc.SetAccessTokenMaxAge(30 * day)
	owner = e.loginAs("owner@example.com", ownerPassword, firefoxMac)
	list := decode[TokenList](t, owner.do(http.MethodGet, e.tokensPath(ws), nil))
	if len(list.Tokens) != 0 || e.tokenCount() != 1 {
		t.Fatalf("listed %d, stored %d", len(list.Tokens), e.tokenCount())
	}
	soon := e.now.Add(day)
	e.tokenWithExpiry(owner, ws, &soon)
	if e.tokenCount() != 1 {
		t.Fatalf("%d tokens stored, want only the new one", e.tokenCount())
	}
}
