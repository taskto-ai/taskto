package opencodeacp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAnApprovedToolRunsAndItsApprovalIsUsedOnce(t *testing.T) {
	var handed []string
	p := startPrompt(t, checked(), Handler{Ask: yes, Update: func(u Update) { handed = append(handed, u.Status) }}, nil)
	p.feed(update("t1", "pending", "execute"), perm("0", "t1", "execute"))
	wantReply(t, p.next(), "0", "t1-allow")
	p.feed(update("t1", "completed", ""), update("t1", "completed", ""))
	if o := p.finish(); !isBypass(o.err) {
		t.Fatalf("error = %v", o.err)
	}
	if strings.Join(handed, ",") != "pending,completed" {
		t.Fatalf("handed on: %v", handed)
	}
}

func TestACompletionWhileTheOwnerIsStillBeingAskedStopsTheTurn(t *testing.T) {
	release, withdrawn := make(chan struct{}), make(chan struct{})
	ask := func(ToolCall) func(context.Context) bool {
		return func(c context.Context) bool {
			select {
			case <-release:
				return true
			case <-c.Done():
				close(withdrawn)
				return false
			}
		}
	}
	p := startPrompt(t, checked(), Handler{Ask: ask}, nil)
	p.feed(perm("0", "t1", "execute"), update("t1", "completed", ""))
	if o := p.finish(); !isBypass(o.err) {
		t.Fatalf("error = %v", o.err)
	}
	<-withdrawn
	if n := p.w.calls.Load(); n != 1 {
		t.Fatalf("the exchange wrote %d messages, want only the prompt", n)
	}
}

func TestACompletionScannedWhileTheReplyWasBeingWrittenIsNotCovered(t *testing.T) {
	inReply, hold := make(chan struct{}), make(chan struct{})
	w := &scriptedWriter{enter: func(m message) {
		if m.Method == "" {
			close(inReply)
			<-hold
		}
	}}
	t.Cleanup(func() {
		select {
		case <-hold:
		default:
			close(hold)
		}
	})
	p := startPrompt(t, checked(), Handler{Ask: yes}, w)
	p.feed(perm("0", "t1", "execute"))
	select {
	case <-inReply:
	case <-time.After(guard):
		t.Fatal("the exchange never wrote the reply")
	}
	p.feed(update("t1", "completed", ""))
	p.scannedAtLeast(2)
	close(hold)
	go func() { _, _ = io.WriteString(p.stdout, endTurn+"\n") }()
	if o := p.finish(); !isBypass(o.err) {
		t.Fatalf("a completion scanned before the reply was written passed: %v", o.err)
	}
}

func TestAReplyThatCouldNotBeWrittenEndsTheTurnAndApprovesNothing(t *testing.T) {
	broken := errors.New("pipe closed")
	p := startPrompt(t, checked(), Handler{Ask: yes}, &scriptedWriter{fail: broken})
	p.feed(perm("0", "t1", "execute"))
	if o := p.finish(); !errors.Is(o.err, broken) || isBypass(o.err) {
		t.Fatalf("error = %v", o.err)
	}
}

func TestTwoOpenQuestionsEachGetTheirOwnReply(t *testing.T) {
	answers := map[string]chan bool{"t1": make(chan bool, 1), "t2": make(chan bool, 1)}
	ask := func(tool ToolCall) func(context.Context) bool {
		ch := answers[tool.ID]
		return func(context.Context) bool { return <-ch }
	}
	p := startPrompt(t, checked(), Handler{Ask: ask}, nil)
	p.feed(perm("1", "t1", "execute"), perm(`"b"`, "t2", "execute"))
	answers["t2"] <- true
	wantReply(t, p.next(), `"b"`, "t2-allow")
	answers["t1"] <- false
	wantReply(t, p.next(), "1", "t1-deny")
	p.feed(update("t2", "completed", ""), update("t1", "completed", ""))
	if o := p.finish(); !isBypass(o.err) {
		t.Fatalf("the denied call's completion passed: %v", o.err)
	}
}

func TestAnAnswerAfterTheContextEndedWritesNothing(t *testing.T) {
	w := &scriptedWriter{msgs: make(chan message, 4)}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	x := &exchange{out: json.NewEncoder(w), asks: ctx, watch: newWatch(true)}
	if err := x.answered(answer{seq: 1, allowed: true, id: json.RawMessage(`"q"`), allow: "a", reject: "r"}); err != nil {
		t.Fatal(err)
	}
	if w.calls.Load() != 0 {
		t.Fatal("a reply was written after the context ended")
	}
}

func TestTheWatchKeepsReadingAfterTheContextEnds(t *testing.T) {
	p := startPrompt(t, checked(), Handler{Ask: yes}, nil)
	p.cancel()
	p.feed(update("t1", "completed", "execute"))
	if o := p.finish(); !isBypass(o.err) {
		t.Fatalf("a completion during a stop's grace period passed: %v", o.err)
	}
}

func TestATurnThatEndsWithAQuestionOpenSucceedsAndWithdrawsIt(t *testing.T) {
	withdrawn := make(chan struct{})
	ask := func(ToolCall) func(context.Context) bool {
		return func(c context.Context) bool { <-c.Done(); close(withdrawn); return false }
	}
	p := startPrompt(t, checked(), Handler{Ask: ask}, nil)
	p.feed(perm("0", "t1", "execute"), endTurn)
	if o := p.finish(); o.err != nil || o.result.StopReason != "end_turn" {
		t.Fatalf("result = %+v, %v", o.result, o.err)
	}
	<-withdrawn
	if n := p.w.calls.Load(); n != 1 {
		t.Fatalf("the exchange wrote %d messages after the question was withdrawn", n)
	}
}

func TestABypassedCompletionIsNeverHandedOnAndAllowAllIsNotChecked(t *testing.T) {
	for _, tc := range []struct {
		name    string
		turn    Turn
		handler func(*[]string) Handler
		bypass  bool
	}{
		{"checked, with a handler", checked(), func(h *[]string) Handler {
			return Handler{Update: func(u Update) { *h = append(*h, u.Status) }}
		}, true},
		{"checked, with no handler", checked(), func(*[]string) Handler { return Handler{} }, true},
		{"not checked", Turn{}, func(h *[]string) Handler {
			return Handler{Update: func(u Update) { *h = append(*h, u.Status) }}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var handed []string
			p := startPrompt(t, tc.turn, tc.handler(&handed), nil)
			p.feed(update("t1", "pending", "execute"), update("t1", "completed", ""))
			if !tc.bypass {
				p.feed(endTurn)
			}
			o := p.finish()
			if isBypass(o.err) != tc.bypass || (!tc.bypass && o.err != nil) {
				t.Fatalf("error = %v", o.err)
			}
			if tc.bypass && len(handed) > 1 {
				t.Fatalf("the bypassing completion was handed on: %v", handed)
			}
			if !tc.bypass && strings.Join(handed, ",") != "pending,completed" {
				t.Fatalf("handed on: %v", handed)
			}
		})
	}
}

func TestAKindThatChangesEndsTheTurnBeforeAnyReply(t *testing.T) {
	p := startPrompt(t, checked(), Handler{Ask: yes}, nil)
	p.feed(update("t1", "pending", "read"), perm("0", "t1", "execute"))
	if o := p.finish(); !isBypass(o.err) {
		t.Fatalf("error = %v", o.err)
	}
	if n := p.w.calls.Load(); n != 1 {
		t.Fatalf("the exchange wrote %d messages", n)
	}
}

func TestPermissionOptionForms(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options []string
		raw     func(string) string
		asked   int
		option  string
	}{
		{"once, persistent and reject", []string{"allow", "always", "deny"}, nil, 1, "t1-allow"},
		{"persistent only with a reject", []string{"always", "deny"}, nil, 0, "t1-deny"},
		{"no allow and no reject", []string{"always"}, nil, 0, ""},
		{"an allow and no reject, owner denies", []string{"allow"}, nil, 1, ""},
		{"a repeated option id", []string{"allow", "deny"}, func(s string) string { return strings.Replace(s, "t1-deny", "t1-allow", 1) }, 0, ""},
		{"two allow options", []string{"allow", "deny"}, func(s string) string { return strings.Replace(s, `"reject_once"`, `"allow_once"`, 1) }, 0, ""},
		{"an empty option id", []string{"allow", "deny"}, func(s string) string { return strings.Replace(s, `"t1-allow"`, `""`, 1) }, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var asked atomic.Int32
			ask := func(ToolCall) func(context.Context) bool {
				return func(context.Context) bool { asked.Add(1); return tc.option == "t1-allow" }
			}
			p := startPrompt(t, checked(), Handler{Ask: ask}, nil)
			line := perm("0", "t1", "execute", tc.options...)
			if tc.raw != nil {
				line = tc.raw(line)
			}
			p.feed(line)
			wantReply(t, p.next(), "0", tc.option)
			p.feed(endTurn)
			if o := p.finish(); o.err != nil || int(asked.Load()) != tc.asked {
				t.Fatalf("error = %v, owner asked %d times, want %d", o.err, asked.Load(), tc.asked)
			}
		})
	}
}

func TestACancelledQuestionDeniesItsCallWhateverCameBefore(t *testing.T) {
	p := startPrompt(t, checked(), Handler{Ask: yes}, nil)
	p.feed(perm("0", "t1", "execute"))
	wantReply(t, p.next(), "0", "t1-allow")
	p.feed(perm("1", "t1", "execute", "always"))
	wantReply(t, p.next(), "1", "")
	p.feed(update("t1", "completed", ""))
	if o := p.finish(); !isBypass(o.err) {
		t.Fatalf("an earlier allow covered a cancelled question: %v", o.err)
	}
}

func TestAQuestionOfAnotherSessionLeavesTheApprovalUsable(t *testing.T) {
	p := startPrompt(t, checked(), Handler{Ask: yes}, nil)
	p.feed(perm("0", "t1", "execute"))
	wantReply(t, p.next(), "0", "t1-allow")
	p.feed(strings.Replace(perm("1", "t1", "execute"), "ses_test", "ses_other", 1))
	wantReply(t, p.next(), "1", "")
	p.feed(update("t1", "completed", ""), endTurn)
	if o := p.finish(); o.err != nil {
		t.Fatalf("a foreign question changed the call: %v", o.err)
	}
}

func TestAQuestionForACallWithNoKindIsCancelledAndNotAsked(t *testing.T) {
	var asked atomic.Int32
	ask := func(ToolCall) func(context.Context) bool {
		return func(context.Context) bool { asked.Add(1); return true }
	}
	p := startPrompt(t, checked(), Handler{Ask: ask}, nil)
	p.feed(perm("0", "t1", ""))
	wantReply(t, p.next(), "0", "t1-deny")
	p.feed(update("t1", "completed", "execute"))
	if o := p.finish(); !isBypass(o.err) || asked.Load() != 0 {
		t.Fatalf("error = %v, owner asked %d times", o.err, asked.Load())
	}
}

func TestAnOversizedLineFailsTheTurn(t *testing.T) {
	p := startPrompt(t, checked(), Handler{}, nil)
	go func() { _, _ = io.WriteString(p.stdout, strings.Repeat("a", maxMessage+1)+"\n") }()
	if o := p.finish(); o.err == nil || !strings.Contains(o.err.Error(), "too long") {
		t.Fatalf("error = %v", o.err)
	}
}

func TestAnUnusableIDFormFailsTheTurn(t *testing.T) {
	for _, id := range []string{`null`, `1.5`, `-1`, `01`, `true`, `"` + strings.Repeat("a", 70) + `"`} {
		p := startPrompt(t, checked(), Handler{Ask: yes}, nil)
		p.feed(perm(id, "t1", "execute"))
		if o := p.finish(); o.err == nil || isBypass(o.err) || !strings.Contains(o.err.Error(), "invalid OpenCode ACP message") {
			t.Fatalf("id %.20s: error = %v", id, o.err)
		}
	}
}

func TestARequestThatReusesTheIDOfAnOpenQuestionFailsTheTurn(t *testing.T) {
	for name, second := range map[string]string{
		"another question":     perm("0", "t2", "execute"),
		"a cancelled question": strings.Replace(perm("0", "t2", "execute"), "ses_test", "ses_other", 1),
		"an unsupported call":  `{"jsonrpc":"2.0","id":0,"method":"unsupported/request","params":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			p := startPrompt(t, checked(), Handler{Ask: func(ToolCall) func(context.Context) bool {
				return func(c context.Context) bool { <-c.Done(); return false }
			}}, nil)
			p.feed(perm("0", "t1", "execute"), second)
			if o := p.finish(); !isBypass(o.err) {
				t.Fatalf("error = %v", o.err)
			}
			if n := p.w.calls.Load(); n != 1 {
				t.Fatalf("a reply was written for the reused id (%d messages)", n)
			}
		})
	}

	p := startPrompt(t, checked(), Handler{Ask: yes}, nil)
	p.feed(perm("0", "t1", "execute"))
	wantReply(t, p.next(), "0", "t1-allow")
	p.feed(perm("0", "t2", "execute"))
	wantReply(t, p.next(), "0", "t2-allow")
	p.feed(endTurn)
	if o := p.finish(); o.err != nil {
		t.Fatalf("an id reused after its reply was written: %v", o.err)
	}
}

func TestAnIDEqualToOurPromptsIsNotTakenForItsResponse(t *testing.T) {
	p := startPrompt(t, checked(), Handler{Ask: yes}, nil)
	p.feed(perm("1", "t1", "execute"))
	wantReply(t, p.next(), "1", "t1-allow")
	p.feed(endTurn)
	if o := p.finish(); o.err != nil {
		t.Fatalf("error = %v", o.err)
	}
}

func TestTheDisplayDataOfAQuestionIsTakenOnTheLoop(t *testing.T) {
	titles := map[string]string{}
	release := make(chan struct{})
	var shown atomic.Value
	handler := Handler{
		Update: func(u Update) { titles[u.ID] = u.Status },
		Ask: func(tool ToolCall) func(context.Context) bool {
			snapshot := titles[tool.ID]
			return func(context.Context) bool { <-release; shown.Store(snapshot); return true }
		},
	}
	p := startPrompt(t, checked(), handler, nil)
	p.feed(update("t1", "pending", "execute"), perm("0", "t1", "execute"))
	p.feed(update("t2", "pending", "read"), update("t1", "in_progress", "execute"), update("t3", "pending", "read"))
	close(release)
	wantReply(t, p.next(), "0", "t1-allow")
	p.feed(endTurn)
	if o := p.finish(); o.err != nil || shown.Load() != "pending" {
		t.Fatalf("error = %v, display data = %v", o.err, shown.Load())
	}
}

func TestNoReplyIsWrittenOnceTheContextEnded(t *testing.T) {
	p := startPrompt(t, checked(), Handler{Ask: yes}, nil)
	p.cancel()
	p.feed(`{"jsonrpc":"2.0","id":"x","method":"unsupported/request","params":{}}`, perm("0", "t1", "execute"), update("t1", "completed", "execute"))
	if o := p.finish(); !isBypass(o.err) {
		t.Fatalf("error = %v", o.err)
	}
	if n := p.w.calls.Load(); n != 1 {
		t.Fatalf("the exchange wrote %d messages after the context ended", n)
	}
}

func TestAQuestionThatCannotBeFullyReadDeniesItsCall(t *testing.T) {
	p := startPrompt(t, checked(), Handler{Ask: yes}, nil)
	p.feed(perm("0", "t1", "execute"))
	wantReply(t, p.next(), "0", "t1-allow")
	broken := strings.Replace(perm("1", "t1", "execute"), `"kind":"execute"`, `"kind":"execute","title":5`, 1)
	p.feed(broken)
	wantReply(t, p.next(), "1", "")
	p.feed(update("t1", "completed", ""))
	if o := p.finish(); !isBypass(o.err) {
		t.Fatalf("an earlier allow covered a question that was cancelled: %v", o.err)
	}
}

func TestAnAnswerToAQuestionOfAnEndedAttemptIsCancelled(t *testing.T) {
	release := make(chan struct{})
	ask := func(ToolCall) func(context.Context) bool {
		return func(context.Context) bool { <-release; return true }
	}
	p := startPrompt(t, checked(), Handler{Ask: ask}, nil)
	p.feed(perm("0", "t1", "execute"), update("t1", "failed", ""))
	p.scannedAtLeast(2)
	close(release)
	wantReply(t, p.next(), "0", "")
	p.feed(update("t1", "completed", ""))
	if o := p.finish(); !isBypass(o.err) {
		t.Fatalf("a completion on an answer from an ended attempt passed: %v", o.err)
	}
}
