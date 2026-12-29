package nodes

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

func envelope(status int, code apierr.Code) (int, string) {
	w := httptest.NewRecorder()
	apierr.Write(w, status, code, "refused")
	return status, w.Body.String()
}

func (f *fakeServer) attemptCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts
}

func awaitGate(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (g *gateRun) awaitTold(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for the gate to be told: %s", g.describe())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (g *gateRun) describe() string {
	state := "still running"
	select {
	case err := <-g.ended:
		state = fmt.Sprintf("ended with %v", err)
	default:
	}
	stacks := make([]byte, 1<<20)
	stacks = stacks[:runtime.Stack(stacks, true)]
	return fmt.Sprintf("reports %q, %d waits, %s\n%s", g.report.all(), len(g.sleeps.durations()), state, stacks)
}

func (g *gateRun) settled(t *testing.T) {
	t.Helper()
	time.Sleep(200 * time.Millisecond)
}

func TestARevokedNodeStopsTheGateForTheLifecycleAndSaysSoOnce(t *testing.T) {
	f := newFakeServer(t, false)
	f.connect = func(int) (int, string) { return envelope(http.StatusForbidden, apierr.CodeNodeRevoked) }
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	g.start()
	awaitGate(t, "the report", func() bool { return len(g.report.all()) > 0 })
	g.settled(t)
	if f.attemptCount() != 1 || len(g.report.all()) != 1 || len(g.sleeps.durations()) != 0 || len(f.seen()) != 1 {
		t.Fatalf("attempts %d, reports %v, waits %v", f.attemptCount(), g.report.all(), g.sleeps.durations())
	}
	if !strings.Contains(g.report.all()[0], "taskto node uninstall") {
		t.Fatalf("the report does not say what to do: %v", g.report.all())
	}
	g.cancel()
	if err := g.waitEnd(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestANodeRemovedAfterAWorkingTunnelIsTheLastAttemptOfTheLifecycle(t *testing.T) {
	f := newFakeServer(t, false)
	f.connect = func(attempt int) (int, string) {
		if attempt == 1 {
			return http.StatusCreated, ""
		}
		return envelope(http.StatusForbidden, apierr.CodeNodeRevoked)
	}
	f.mode = "close"
	record := f.record0()
	g := startGate(t, always(record), tunnelIdleLimit, productionTunnelEndpoint())
	g.serveNode()
	g.start()
	awaitGate(t, "the report", func() bool { return len(g.report.all()) > 0 })
	g.settled(t)
	if f.attemptCount() != 2 || len(g.report.all()) != 1 || len(g.sleeps.durations()) != 1 {
		t.Fatalf("attempts %d, reports %v, waits %v", f.attemptCount(), g.report.all(), g.sleeps.durations())
	}
	if got, state := always(record)(); got != record || state != recordPaired {
		t.Fatal("the record changed")
	}
	g.cancel()
	if err := g.waitEnd(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestADisabledAccountAndNoWorkspaceKeepTheGateDialingAndEachIsToldOncePerRun(t *testing.T) {
	f := newFakeServer(t, false)
	refusals := []func() (int, string){
		func() (int, string) { return envelope(http.StatusForbidden, apierr.CodeNodeNoWorkspaces) },
		func() (int, string) { return envelope(http.StatusForbidden, apierr.CodeNodeNoWorkspaces) },
		func() (int, string) { return envelope(http.StatusForbidden, apierr.CodeNodesDisabled) },
		func() (int, string) { return http.StatusNotFound, "" },
		func() (int, string) { return envelope(http.StatusForbidden, apierr.CodeNodesDisabled) },
		func() (int, string) { return envelope(http.StatusForbidden, apierr.CodeNodeNoWorkspaces) },
	}
	f.connect = func(attempt int) (int, string) {
		if attempt <= len(refusals) {
			return refusals[attempt-1]()
		}
		return http.StatusCreated, ""
	}
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	g.serveNode()
	g.start()
	if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
		t.Fatalf("the gate did not connect on the same lifecycle: %+v", result)
	}
	reports := g.report.all()
	if len(reports) != 2 || !strings.Contains(reports[0], "no workspace") || !strings.Contains(reports[1], "disabled") {
		t.Fatalf("reports %q", reports)
	}
	got := g.sleeps.durations()
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second}
	if len(got) != len(want) {
		t.Fatalf("waits %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("waits %v, want %v", got, want)
		}
	}
}

func TestATunnelThatCameUpMakesTheSameReasonNewsAgain(t *testing.T) {
	f := newFakeServer(t, false)
	f.mode = "close"
	f.connect = func(attempt int) (int, string) {
		switch attempt {
		case 2:
			return http.StatusCreated, ""
		case 1, 3:
			return envelope(http.StatusForbidden, apierr.CodeNodeNoWorkspaces)
		}
		return envelope(http.StatusForbidden, apierr.CodeNodeRevoked)
	}
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	g.serveNode()
	g.start()
	awaitGate(t, "the revoked report", func() bool { return len(g.report.all()) >= 3 })
	reports := g.report.all()
	if len(reports) != 3 || !strings.Contains(reports[0], "no workspace") || !strings.Contains(reports[1], "no workspace") || !strings.Contains(reports[2], "removed") {
		t.Fatalf("reports %q", reports)
	}
}

func TestOnlyAnExactTypedRefusalIsReadAndEverythingElseIsRetried(t *testing.T) {
	padded := func(n int) string {
		base := `{"error":"","code":"node_revoked"}` + "\n"
		return strings.Replace(base, `"error":""`, `"error":"`+strings.Repeat("x", n-len(base))+`"`, 1)
	}
	for _, tc := range []struct {
		name   string
		status int
		body   string
		media  string
		stops  bool
	}{
		{"the real envelope", 403, func() string { _, b := envelope(403, apierr.CodeNodeRevoked); return b }(), "", true},
		{"exactly 512 bytes", 403, padded(512), "", true},
		{"513 bytes", 403, padded(513), "", false},
		{"not found with the code", 404, `{"error":"x","code":"node_revoked"}`, "", false},
		{"conflict with the code", 409, `{"error":"x","code":"node_revoked"}`, "", false},
		{"server error with the code", 500, `{"error":"x","code":"node_revoked"}`, "", false},
		{"another code", 403, `{"error":"x","code":"not_found"}`, "", false},
		{"another case", 403, `{"error":"x","code":"Node_Revoked"}`, "", false},
		{"no code", 403, `{"error":"x"}`, "", false},
		{"a number as the code", 403, `{"error":"x","code":1}`, "", false},
		{"an unknown field", 403, `{"error":"x","code":"node_revoked","extra":1}`, "", false},
		{"trailing data", 403, `{"error":"x","code":"node_revoked"}{}`, "", false},
		{"not json", 403, `node_revoked`, "", false},
		{"an array", 403, `["node_revoked"]`, "", false},
		{"text media type", 403, `{"error":"x","code":"node_revoked"}`, "text/plain", false},
		{"no error field", 403, `{"code":"node_revoked"}`, "", false},
		{"a null error", 403, `{"error":null,"code":"node_revoked"}`, "", false},
		{"a number as the error", 403, `{"error":1,"code":"node_revoked"}`, "", false},
		{"a null code", 403, `{"error":"x","code":null}`, "", false},
		{"params as a string", 403, `{"error":"x","code":"node_revoked","params":"a"}`, "", false},
		{"params as null", 403, `{"error":"x","code":"node_revoked","params":null}`, "", false},
		{"params as an array", 403, `{"error":"x","code":"node_revoked","params":[]}`, "", false},
		{"the code twice", 403, `{"error":"x","code":"node_revoked","code":"node_revoked"}`, "", false},
		{"the error twice", 403, `{"error":"x","error":"y","code":"node_revoked"}`, "", false},
		{"capitalised field names", 403, `{"Error":"x","Code":"node_revoked"}`, "", false},
		{"an upper case code field", 403, `{"error":"x","CODE":"node_revoked"}`, "", false},
		{"invalid utf-8 in the error", 403, "{\"error\":\"\xff\",\"code\":\"node_revoked\"}", "", false},
		{"invalid utf-8 in the code", 403, "{\"error\":\"x\",\"code\":\"node_revoked\xff\"}", "", false},
		{"params allowed", 403, `{"error":"x","code":"node_revoked","params":{"a":1}}`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeServer(t, false)
			f.media = tc.media
			f.connect = func(attempt int) (int, string) {
				if attempt == 1 {
					return tc.status, tc.body
				}
				return http.StatusCreated, ""
			}
			g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
			g.serveNode()
			g.start()
			if tc.stops {
				awaitGate(t, "the report", func() bool { return len(g.report.all()) > 0 })
				g.settled(t)
				if f.attemptCount() != 1 || len(g.sleeps.durations()) != 0 {
					t.Fatalf("attempts %d, waits %v", f.attemptCount(), g.sleeps.durations())
				}
				return
			}
			if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
				t.Fatalf("the gate did not retry and connect: %+v", result)
			}
			if len(g.report.all()) != 0 || len(g.sleeps.durations()) != 1 {
				t.Fatalf("reports %v, waits %v", g.report.all(), g.sleeps.durations())
			}
		})
	}
}

func TestAProtocolRefusalStaysDecidedByItsStatusAlone(t *testing.T) {
	f := newFakeServer(t, false)
	f.connect = func(int) (int, string) {
		return envelope(http.StatusUpgradeRequired, apierr.CodeNodeRevoked)
	}
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	g.start()
	awaitGate(t, "the report", func() bool { return len(g.report.all()) > 0 })
	g.settled(t)
	if !strings.Contains(g.report.all()[0], "another version") || f.attemptCount() != 1 {
		t.Fatalf("reports %v", g.report.all())
	}
}

func TestACreatedAnswerThatCarriesARefusalCodeIsNotATicket(t *testing.T) {
	f := newFakeServer(t, false)
	f.connect = func(attempt int) (int, string) {
		if attempt == 1 {
			_, body := envelope(http.StatusCreated, apierr.CodeNodeRevoked)
			return http.StatusCreated, body
		}
		return http.StatusCreated, ""
	}
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	g.serveNode()
	g.start()
	if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
		t.Fatalf("%+v", result)
	}
	if len(g.report.all()) != 0 || len(g.sleeps.durations()) != 1 {
		t.Fatalf("reports %v, waits %v", g.report.all(), g.sleeps.durations())
	}
}

func TestAStalledRefusalBodyIsBoundedByTheRegistrationClientAndRetried(t *testing.T) {
	f := newFakeServer(t, false)
	f.stall = func(attempt int) bool { return attempt == 1 }
	endpoint := productionTunnelEndpoint()
	endpoint.loopback = pairLoopbackPolicy.Client(300 * time.Millisecond)
	g := startGate(t, always(f.record0()), tunnelIdleLimit, endpoint)
	g.serveNode()
	g.start()
	if result := f.waitProbe(); result.err != nil || result.status != http.StatusOK {
		t.Fatalf("%+v", result)
	}
	if len(g.report.all()) != 0 || len(g.sleeps.durations()) != 1 {
		t.Fatalf("reports %v, waits %v", g.report.all(), g.sleeps.durations())
	}
}

func TestACancelledGateEndsOnAStalledRefusalBodyWithoutDialingAgain(t *testing.T) {
	f := newFakeServer(t, false)
	f.stall = func(int) bool { return true }
	g := startGate(t, always(f.record0()), tunnelIdleLimit, productionTunnelEndpoint())
	g.start()
	awaitGate(t, "the first attempt", func() bool { return f.attemptCount() == 1 })
	g.cancel()
	if err := g.waitEnd(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if f.attemptCount() != 1 {
		t.Fatalf("%d attempts", f.attemptCount())
	}
}
