//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/cliworker/clitest/recorded"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/schedule"
)

type limitEnd struct {
	name     string
	cli      cliworker.CLI
	scenario clitest.Scenario
	limited  bool
}

func recordedEnd(t *testing.T, cli cliworker.CLI, name string) limitEnd {
	turn := recorded.Limit(t, string(cli), name)
	for i, line := range turn.Lines {
		turn.Lines[i] = strings.ReplaceAll(line, recordedReset, strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
	}
	return limitEnd{string(cli) + " recorded " + name, cli, clitest.Scenario{Recorded: turn.Lines}, turn.Limited}
}

const recordedReset = "4102444800"

func limitEnds(t *testing.T) []limitEnd {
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
		{"codex compact limit", cliworker.Codex, clitest.Scenario{SaidBeforeFail: "went on", Fail: "Error running remote compact task: You’ve hit your usage limit."}, true},
		{"codex compact credits", cliworker.Codex, after("Error running remote compact task: Your workspace is out of credits."), true},
		{"grok tool credits", cliworker.Grok, after("MCP tool failed: team has used all available credits or reached its monthly spending limit"), false},
		{"claude second error", cliworker.Claude, clitest.Scenario{Recorded: []string{`{"type":"result","is_error":true,"errors":["diagnostic","You've hit your session limit"]}`}}, true},
		{"codex limit", cliworker.Codex, after("You’ve hit your usage limit. Try again at 3:05 PM."), true},
		{"codex out of credits", cliworker.Codex, after("Your workspace is out of credits. Add credits to continue."), true},
		{"grok unrelated", cliworker.Grok, after(unrelated), false},
		{"grok limit", cliworker.Grok, clitest.Scenario{SaidBeforeFail: "went on", Fail: "You’ve reached your free Grok Build usage limit for now. Get SuperGrok for much higher limits, or try again later."}, true},
		{"claude disk limit", cliworker.Claude, after("API Error: 500 disk usage limit reached; status 429 from tool"), false},
		{"codex tool 429", cliworker.Codex, after("MCP tool search failed: status 429"), false},
		{"codex disk limit and nothing reported", cliworker.Codex, clitest.Scenario{Fail: "disk usage limit reached on /data"}, false},
		{"grok tool 429", cliworker.Grok, after("MCP tool search failed: status 429"), false},
		{"grok disk limit and nothing reported", cliworker.Grok, clitest.Scenario{Fail: "disk usage limit reached on /data"}, false},
		recordedEnd(t, cliworker.Claude, "five_hour+work"),
		recordedEnd(t, cliworker.Claude, "credit_400+work"),
		recordedEnd(t, cliworker.Claude, "over_org_level_disabled_until"),
		recordedEnd(t, cliworker.Claude, "overloaded"),
		recordedEnd(t, cliworker.Claude, "server+work"),
		recordedEnd(t, cliworker.Codex, "quota_429+work"),
		recordedEnd(t, cliworker.Codex, "workspace_owner_credits_depleted+work"),
		recordedEnd(t, cliworker.Codex, "workspace_member_usage_limit_reached+work"),
		recordedEnd(t, cliworker.Codex, "plain_429+work"),
		recordedEnd(t, cliworker.Grok, "credits_403+work"),
		recordedEnd(t, cliworker.Grok, "spending_402+work"),
		recordedEnd(t, cliworker.Grok, "plain_429+work"),
	}
}

func TestAChatSwitchesAccountOnlyWhenTheLimitEndedTheTurn(t *testing.T) {
	for _, tc := range limitEnds(t) {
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
	for _, tc := range limitEnds(t) {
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

type proxyTurnWorker struct {
	Worker
	request func(string)
}

func (w proxyTurnWorker) StartTurn(spec cliworker.TurnSpec) (Turn, bool, error) {
	if spec.Proxy != nil {
		w.request(spec.Proxy.Token)
	}
	return w.Worker.StartTurn(spec)
}

func TestSharedChatWaitsOrSwitchesOnlyForAFinalModel429(t *testing.T) {
	const messages = "/v1/messages"
	const count = messages + "/count_tokens"
	type answer struct {
		path   string
		status int
	}
	refused := answer{messages, http.StatusTooManyRequests}
	ok := answer{messages, http.StatusOK}
	for _, tc := range []struct {
		name    string
		answers []answer
		limited bool
	}{
		{"final refusal", []answer{ok, refused}, true},
		{"later success", []answer{refused, ok}, false},
		{"later server error", []answer{refused, {messages, http.StatusInternalServerError}}, false},
		{"token count refused", []answer{{count, http.StatusTooManyRequests}, ok}, false},
		{"token count after refusal", []answer{refused, {count, http.StatusOK}}, true},
	} {
		for _, action := range []string{"wait", "switch"} {
			t.Run(action+"/"+tc.name, func(t *testing.T) {
				e := newTurnEnv(t)
				p := newProvider(t)
				a := e.owner.addShared(e.ws, cliworker.Claude, p.URL)
				e.swappable().use(proxyTurnWorker{LocalWorker(e.worker), func(token string) {
					for _, step := range tc.answers {
						p.mu.Lock()
						p.status = step.status
						p.mu.Unlock()
						if res := proxyCall(t, e, token, "/cli-proxy"+step.path); res.StatusCode != step.status {
							t.Fatalf("proxy %s = %d, want %d", step.path, res.StatusCode, step.status)
						}
					}
				}})
				e.waitsForLimits()
				e.owner.connect(cliworker.Codex)
				e.owner.setSwitching(map[string]any{"enabled": action == "switch", "wait_for_limit": action == "wait",
					"queue": []map[string]any{{"shared": a.ID}, {"account": "codex"}}})
				slot := sharedSlot(a.ID)
				dir := e.dirsSlot(e.owner.id, cliworker.Claude, slot).ConfigOf(cliworker.Claude, slot)
				fail := "unrelated disk failure"
				if tc.limited {
					fail = "come back later"
				}
				clitest.WriteScenario(t, dir, clitest.Scenario{SaidBeforeFail: "went on", Fail: fail, FailWithUsage: true})
				d := done(e.turn(e.conversation(e.owner), turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
				if got := len(p.requests()); got != len(tc.answers) {
					t.Fatalf("provider got %d requests, want %d", got, len(tc.answers))
				}
				want, waits, switches := cliworker.StatusFailed, 0, 0
				if tc.limited && action == "wait" {
					waits = 1
				} else if tc.limited {
					want, switches = cliworker.StatusOK, 1
				}
				ran := 0
				for _, call := range clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Codex)) {
					if call.Prompt != "" {
						ran++
					}
				}
				if n := e.limitWaits(); n != waits || ran != switches || d.Status != want || d.Limited != (waits == 1) {
					t.Fatalf("%d waits, %d switches, done = %+v", n, ran, d)
				}
			})
		}
	}
}

func TestAnOverlappingModelReplyCannotClearALaterRefusal(t *testing.T) {
	c := proxyClaims{Turn: "t1", Nonce: "current"}
	s := Service{tokens: map[string]string{proxyTokenPurpose + " " + c.Turn: c.Nonce}}
	started := time.Now()
	s.noteProxyAnswer(c, started, http.StatusTooManyRequests)
	s.noteProxyAnswer(c, started, http.StatusOK)
	if _, limited := s.proxyLimited[c.Turn]; !limited {
		t.Fatal("a request already in flight cleared the refusal")
	}
}
