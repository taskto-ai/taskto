//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/datasource"
	"taskto.ai/taskto/internal/usage"
)

const providerText = "Usage limit reached for the Acme team plan, resets 3pm"

func limitsJSON(percent float64, resets time.Time) string {
	raw, _ := json.Marshal([]map[string]any{{"window": "five_hour", "used_percent": percent, "resets_at": resets, "detail": providerText}})
	return string(raw)
}

func (e *env) ownAccount(user int64, slot int, state, limits string) {
	e.t.Helper()
	if _, err := e.db.Exec(`INSERT INTO cli_accounts (user_id, cli, slot, label, state, limits) VALUES (?, 'claude', ?, 'Private label', ?, ?)`,
		user, slot, state, limits); err != nil {
		e.t.Fatal(err)
	}
}

func percents(t *testing.T, e *env, user int64) []float64 {
	t.Helper()
	limits, err := e.svc.LimitsOf(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	var out []float64
	for _, l := range limits {
		out = append(out, *l.UsedPercent)
	}
	slices.Sort(out)
	return out
}

func TestLimitsOfAreTheViewersOwnConnectedAccountsOnly(t *testing.T) {
	e := newEnv(t, LocalUnsafe, nil)
	alice, ws := e.setup()
	bob := e.invite(alice, ws, "bob@example.com")
	soon := time.Now().Add(time.Hour)
	e.ownAccount(alice.id, 1, "connected", limitsJSON(11, soon))
	e.ownAccount(alice.id, 2, "reconnect", limitsJSON(12, soon))
	e.ownAccount(alice.id, 3, "connected", "")
	e.ownAccount(bob.id, 1, "connected", limitsJSON(77, soon))
	if got := percents(t, e, alice.id); !slices.Equal(got, []float64{11}) {
		t.Errorf("alice's limits = %v", got)
	}
	if got := percents(t, e, bob.id); !slices.Equal(got, []float64{77}) {
		t.Errorf("bob's limits = %v", got)
	}
}

func TestTheAIUsageSourceGivesEachViewerTheirOwnNumbersAndNoProviderText(t *testing.T) {
	e := newEnv(t, LocalUnsafe, nil)
	alice, ws := e.setup()
	bob := e.invite(alice, ws, "bob@example.com")
	other := e.secondWorkspace(alice)
	now := time.Now()
	soon := now.Add(time.Hour)
	for _, c := range []struct {
		user, workspace, in, out int64
	}{{alice.id, ws, 100, 10}, {bob.id, ws, 5000, 500}, {alice.id, other, 7000, 700}} {
		if err := usage.Record(context.Background(), e.db, usage.Entry{User: c.user, Workspace: c.workspace, Source: "cli", Engine: "claude", Input: c.in, Output: c.out, At: now, Turns: 1}); err != nil {
			t.Fatal(err)
		}
	}
	e.ownAccount(alice.id, 1, "connected", limitsJSON(41, soon))
	e.ownAccount(bob.id, 1, "connected", limitsJSON(88, soon))
	sources := datasource.Sources{AIUsage: e.svc.AIUsageSource()}
	outputs := []string{"tokens_today", "tokens_30_days", "limit_5h_percent", "limit_week_percent", "limit_resets_at"}

	read := func(user, workspace int64) map[string]any {
		t.Helper()
		got, err := sources.Read(context.Background(), datasource.Viewer{UserID: user, WorkspaceID: workspace, Session: true}, datasource.AIUsage, append(outputs, "tokens_by_day"))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(got)
		for _, secret := range []string{providerText, "Private label", "Company key", "Acme", "bob@example.com"} {
			if strings.Contains(string(raw), secret) {
				t.Errorf("the values carry %q: %s", secret, raw)
			}
		}
		return got
	}
	a := read(alice.id, ws)
	if a["tokens_today"] != int64(110) || a["tokens_30_days"] != int64(110) || a["limit_5h_percent"] != 41.0 {
		t.Errorf("alice sees %v", a)
	}
	b := read(bob.id, ws)
	if b["tokens_today"] != int64(5500) || b["limit_5h_percent"] != 88.0 {
		t.Errorf("bob sees %v", b)
	}
	if want := soon.UTC().Truncate(time.Second).Format(time.RFC3339); b["limit_resets_at"] != want {
		t.Errorf("bob's reset = %v, want %v", b["limit_resets_at"], want)
	}
	if o := read(alice.id, other); o["tokens_today"] != int64(7700) {
		t.Errorf("alice in the other workspace sees %v", o)
	}
	if got := read(bob.id, other); got["tokens_today"] != int64(0) {
		t.Errorf("bob outside the workspace sees %v", got)
	}
}

func TestASharedAccountRateLimitedThroughTheProxyIsNotInTheAIUsageOutputs(t *testing.T) {
	e := newTurnEnv(t)
	p := newProvider(t)
	p.status = http.StatusTooManyRequests
	a := e.owner.addShared(e.ws, cliworker.Codex, p.URL)
	conv := e.conversation(e.owner)
	token, err := e.svc.mintToken(proxyClaims{Account: a.ID, User: e.owner.id, Identity: e.acct(e.owner.id).Identity, Workspace: e.ws, Conversation: conv, Turn: "c1-usage"})
	if err != nil {
		t.Fatal(err)
	}
	if res := proxyCall(t, e, token, "/cli-proxy/v1/responses"); res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var stored string
	if err := e.db.QueryRow(`SELECT limits FROM cli_shared_accounts WHERE id = ?`, a.ID).Scan(&stored); err != nil || stored == "" {
		t.Fatalf("the proxy stored no limit: %q, %v", stored, err)
	}

	sources := datasource.Sources{AIUsage: e.svc.AIUsageSource()}
	outputs := []string{"limit_5h_percent", "limit_week_percent", "limit_resets_at"}
	for _, user := range []int64{e.owner.id, e.other.id} {
		got, err := sources.Read(context.Background(), datasource.Viewer{UserID: user, WorkspaceID: e.ws, Session: true}, datasource.AIUsage, outputs)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Errorf("user %d reads a shared account's limit: %v", user, got)
		}
	}
	limits, err := e.svc.LimitsOf(context.Background(), e.owner.id)
	if err != nil || len(limits) != 0 {
		t.Errorf("LimitsOf = %v, %v", limits, err)
	}
}
