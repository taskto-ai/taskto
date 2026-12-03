package opencodeacp

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func toolUpdate(session, id, kind, status string) string {
	fields := `"sessionUpdate":"tool_call_update","toolCallId":"` + id + `","status":"` + status + `"`
	if kind != "" {
		fields += `,"kind":"` + kind + `"`
	}
	return `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + session + `","update":{` + fields + `}}}`
}

type answers struct {
	mu    sync.Mutex
	count int
}

func (a *answers) Write(b []byte) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.count += strings.Count(string(b), `"outcome":`)
	return len(b), nil
}

func (a *answers) seen() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.count
}

func runScripted(t *testing.T, lines []string, turn Turn, handler Handler) (Result, error) {
	t.Helper()
	read, write := io.Pipe()
	defer read.Close()
	out := &answers{}
	go func() {
		defer write.Close()
		for _, line := range lines {
			before := out.seen()
			if _, err := io.WriteString(write, line+"\n"); err != nil {
				return
			}
			if strings.Contains(line, "session/request_permission") {
				for range 500 {
					if out.seen() > before {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
		}
	}()
	return Run(read, out, turn, handler)
}

func askFor(id string) string {
	return strings.Replace(permission, "tool-1", id, 1)
}

func TestRunStopsAMutatingToolThatRanWithoutTheOwnersApproval(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enforce bool
		allow   bool
		lines   []string
		bypass  bool
	}{
		{"no request", true, true, []string{toolUpdate("ses_test", "tool-1", "execute", "completed")}, true},
		{"read needs none", true, true, []string{toolUpdate("ses_test", "tool-1", "read", "completed")}, false},
		{"unknown kind", true, true, []string{toolUpdate("ses_test", "tool-1", "other", "completed")}, false},
		{"approved", true, true, []string{toolUpdate("ses_test", "tool-1", "execute", "in_progress"), permission, toolUpdate("ses_test", "tool-1", "", "completed")}, false},
		{"denied but ran", true, false, []string{permission, toolUpdate("ses_test", "tool-1", "edit", "completed")}, true},
		{"denied and failed", true, false, []string{permission, toolUpdate("ses_test", "tool-1", "edit", "failed")}, false},
		{"kind from an earlier update", true, true, []string{toolUpdate("ses_test", "tool-1", "fetch", "pending"), toolUpdate("ses_test", "tool-1", "", "completed")}, true},
		{"approval of another call", true, true, []string{askFor("tool-2"), toolUpdate("ses_test", "tool-1", "delete", "completed")}, true},
		{"approval is used once", true, true, []string{permission, toolUpdate("ses_test", "tool-1", "move", "completed"), toolUpdate("ses_test", "tool-1", "move", "completed")}, true},
		{"operation changed after approval", true, true, []string{toolUpdate("ses_test", "tool-1", "read", "pending"), permission, toolUpdate("ses_test", "tool-1", "execute", "completed")}, true},
		{"another session is ignored", true, true, []string{toolUpdate("ses_other", "tool-1", "execute", "completed")}, false},
		{"not enforced", false, true, []string{toolUpdate("ses_test", "tool-1", "execute", "completed")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := append([]string{initialized, created}, tc.lines...)
			lines = append(lines, prompted)
			_, err := runScripted(t, lines, Turn{Enforce: tc.enforce}, Handler{
				Allow: func(ToolCall) bool { return tc.allow },
			})
			if got := errors.Is(err, ErrApprovalBypass); got != tc.bypass || (!tc.bypass && err != nil) {
				t.Fatalf("bypass = %v, err = %v", got, err)
			}
		})
	}
}

func TestRunDoesNotPassABypassedUpdateOn(t *testing.T) {
	var updates []Update
	_, err := Run(strings.NewReader(strings.Join([]string{initialized, created, toolUpdate("ses_test", "tool-1", "execute", "completed"), prompted}, "\n")), io.Discard, Turn{Enforce: true}, Handler{
		Update: func(u Update) { updates = append(updates, u) },
	})
	if !errors.Is(err, ErrApprovalBypass) || len(updates) != 0 {
		t.Fatalf("err = %v, updates = %+v", err, updates)
	}
}

func TestRunRefusesAnApprovalThatCameAfterTheToolHadCompleted(t *testing.T) {
	read, write := io.Pipe()
	defer read.Close()
	asked := make(chan struct{})
	release := make(chan struct{})
	go func() {
		defer write.Close()
		for _, line := range []string{initialized, created, toolUpdate("ses_test", "tool-1", "execute", "pending"), permission} {
			if _, err := io.WriteString(write, line+"\n"); err != nil {
				return
			}
		}
		<-asked
		if _, err := io.WriteString(write, toolUpdate("ses_test", "tool-1", "execute", "completed")+"\n"); err != nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
		close(release)
	}()
	var out bytes.Buffer
	_, err := Run(read, &out, Turn{Enforce: true}, Handler{Allow: func(ToolCall) bool {
		close(asked)
		<-release
		return true
	}})
	if !errors.Is(err, ErrApprovalBypass) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(out.String(), `"selected"`) {
		t.Fatalf("the late approval was sent: %s", out.String())
	}
}

func TestRunFailsClosedWhenItCannotTrackEveryToolCall(t *testing.T) {
	long := strings.Repeat("x", maxToolIDLen+1)
	lines := []string{initialized, created, toolUpdate("ses_test", long, "read", "pending"), prompted}
	if _, err := Run(strings.NewReader(strings.Join(lines, "\n")), io.Discard, Turn{Enforce: true}, Handler{}); !errors.Is(err, errTooManyTools) {
		t.Fatalf("long id: %v", err)
	}
	lines = []string{initialized, created}
	for i := range maxToolIDs + 1 {
		lines = append(lines, toolUpdate("ses_test", "tool-"+strconv.Itoa(i), "read", "pending"))
	}
	lines = append(lines, prompted)
	if _, err := Run(strings.NewReader(strings.Join(lines, "\n")), io.Discard, Turn{Enforce: true}, Handler{}); !errors.Is(err, errTooManyTools) {
		t.Fatalf("too many ids: %v", err)
	}
}

func TestRunDoesNotLetAnEarlierAllowCoverALaterDeniedCheck(t *testing.T) {
	answersGiven := 0
	lines := []string{initialized, created, permission, strings.Replace(permission, `"id":"approval"`, `"id":"second"`, 1), toolUpdate("ses_test", "tool-1", "execute", "completed"), prompted}
	_, err := runScripted(t, lines, Turn{Enforce: true}, Handler{Allow: func(ToolCall) bool {
		answersGiven++
		return answersGiven == 2
	}})
	if !errors.Is(err, ErrApprovalBypass) {
		t.Fatalf("err = %v", err)
	}
}
