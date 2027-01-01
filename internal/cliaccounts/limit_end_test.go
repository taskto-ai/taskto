//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/schedule"
)

type limitEnd struct {
	name     string
	cli      cliworker.CLI
	scenario clitest.Scenario
	limited  bool
}

func limitEnds() []limitEnd {
	const unrelated = "unrelated disk failure"
	after := func(fail string) clitest.Scenario {
		return clitest.Scenario{RejectedWindow: "five_hour", SaidBeforeFail: "went on", Fail: fail, FailWithUsage: true}
	}
	return []limitEnd{
		{"claude unrelated", cliworker.Claude, after(unrelated), false},
		{"claude limit", cliworker.Claude, after("You've hit your limit · resets 3pm"), true},
		{"claude limit of extra usage", cliworker.Claude, after("You're out of extra usage · resets 3pm"), true},
		{"claude unknown words and no work since", cliworker.Claude, clitest.Scenario{RejectedWindow: "five_hour", Fail: "come back at 3pm"}, true},
		{"codex unrelated", cliworker.Codex, after(unrelated), false},
		{"codex limit", cliworker.Codex, after("You’ve hit your usage limit. Try again at 3:05 PM."), true},
		{"codex out of credits", cliworker.Codex, after("Your workspace is out of credits. Add credits to continue."), true},
		{"grok unrelated", cliworker.Grok, after(unrelated), false},
		{"grok limit", cliworker.Grok, clitest.Scenario{SaidBeforeFail: "went on", Fail: "You’ve reached your free Grok Build usage limit for now. Get SuperGrok for much higher limits, or try again later."}, true},
	}
}

func TestAChatSwitchesAccountOnlyWhenTheLimitEndedTheTurn(t *testing.T) {
	for _, tc := range limitEnds() {
		t.Run(tc.name, func(t *testing.T) {
			e := newTurnEnv(t)
			models := &modelCalls{revision: startRevision}
			e.svc.SetModelWriter(models.writer())
			second := string(tc.cli) + "-2"
			e.owner.connect(tc.cli)
			e.owner.connectAccount(second)
			e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": string(tc.cli)}, {"account": second}}})
			clitest.WriteScenario(t, e.dirs(e.owner.id).Config(tc.cli), tc.scenario)
			d := done(e.turn(e.conversation(e.owner), turnBody{Turn: "t1", CLI: string(tc.cli), Model: "default", Prompt: "do it"}))
			want, turns := cliworker.StatusFailed, 0
			if tc.limited {
				want, turns = cliworker.StatusOK, 1
			}
			ran := 0
			for _, c := range clitest.Calls(t, e.dirs(e.owner.id).ConfigOf(tc.cli, "2")) {
				if c.Prompt != "" {
					ran++
				}
			}
			if d.Status != want || d.Limited || ran != turns {
				t.Fatalf("the second account ran %d turns, done = %+v", ran, d)
			}
		})
	}
}

func TestAChatWaitsOnlyWhenTheLimitEndedTheTurn(t *testing.T) {
	for _, tc := range limitEnds() {
		t.Run(tc.name, func(t *testing.T) {
			e := newTurnEnv(t)
			e.waitsForLimits()
			e.owner.connect(tc.cli)
			e.owner.setSwitching(map[string]any{"enabled": false, "wait_for_limit": true, "queue": []map[string]any{{"account": string(tc.cli)}}})
			clitest.WriteScenario(t, e.dirs(e.owner.id).Config(tc.cli), tc.scenario)
			d := done(e.turn(e.conversation(e.owner), turnBody{Turn: "t1", CLI: string(tc.cli), Model: "default", Prompt: "do it"}))
			want := 0
			if tc.limited {
				want = 1
			}
			if waits := e.limitWaits(); d.Status != cliworker.StatusFailed || d.Limited != tc.limited || waits != want {
				t.Fatalf("%d waits, done = %+v", waits, d)
			}
		})
	}
}

func (e *turnEnv) waitsForLimits() {
	e.t.Helper()
	convs := conversations.New(e.db, func(context.Context) (conversations.Runtime, error) { return nil, errors.New("no runtime") })
	e.t.Cleanup(func() { _ = convs.Close(context.Background()) })
	if err := convs.EnableSettling(schedule.New(e.db, access.New(e.db, nil), schedule.Options{})); err != nil {
		e.t.Fatal(err)
	}
	convs.SetPolicy(agentpolicy.New(e.db))
	convs.SetAccountSelector(e.svc)
	e.svc.SetModelWriter((&modelCalls{revision: startRevision}).writer())
	e.svc.SetLimitWaits(convs)
}

func (e *turnEnv) limitWaits() int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, conversations.KindLimitWait).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestA429TheProviderTookBackIsNotTheEndOfATurn(t *testing.T) {
	e := newTurnEnv(t)
	p := newProvider(t)
	a := e.owner.addShared(e.ws, cliworker.Claude, p.URL)
	token, err := e.svc.mintToken(proxyClaims{Account: a.ID, User: e.owner.id, Identity: e.acct(e.owner.id).Identity, Workspace: e.ws, Conversation: e.conversation(e.owner), Turn: "c1-t"})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		status  int
		path    string
		limited bool
	}{
		{http.StatusTooManyRequests, "/v1/messages", true},
		{0, "/v1/messages/count_tokens", true},
		{http.StatusInternalServerError, "/v1/messages", true},
		{0, "/v1/messages", false},
		{http.StatusTooManyRequests, "/v1/messages", true},
	} {
		p.mu.Lock()
		p.status = step.status
		p.mu.Unlock()
		proxyCall(t, e, token, "/cli-proxy"+step.path)
		e.svc.mu.Lock()
		_, limited := e.svc.proxyLimited["c1-t"]
		e.svc.mu.Unlock()
		if limited != step.limited {
			t.Fatalf("after %d on %s: limited = %v", step.status, step.path, limited)
		}
	}
}
