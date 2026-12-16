//go:build unix

package cliaccounts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

type waitingReply struct {
	*httptest.ResponseRecorder
	notice func()
}

func (w *waitingReply) Write(b []byte) (int, error) {
	if w.notice != nil && bytes.Contains(b, []byte(waitingComputer)) {
		call := w.notice
		w.notice = nil
		call()
	}
	return w.ResponseRecorder.Write(b)
}

func TestWindowsNodeWaitBeforeStart(t *testing.T) {
	for _, mode := range []string{"reconnect", "stop", "timeout", "workspace", "moved", "account", "capability", "platform", "owner", "model", "late-stop", "late-loss"} {
		t.Run(mode, func(t *testing.T) {
			e := newTurnEnv(t)
			n := e.realNode(e.owner.id, clitest.Scenario{})
			n.setBoot("first", "windows")
			account := e.accountOnNode(n, "claude", cliworker.Claude, 1)
			e.addAccount(e.owner.id, cliworker.Claude, 2, "connected")
			server := e.counting()
			conv := e.conversation(e.owner)
			update := func(query string, args ...any) {
				if _, err := e.db.Exec(query, args...); err != nil {
					t.Fatal(err)
				}
			}
			update(`UPDATE nodes SET os='windows' WHERE id=?`, n.id)
			link := e.link()
			link.drop(n.id)
			clock := e.clock()
			rec := &waitingReply{ResponseRecorder: httptest.NewRecorder()}
			rec.notice = func() {
				if e.rows() != 0 || len(n.requests()) != 0 || e.sessionOf(conv, "claude") != "" {
					t.Fatal("work before reconnect")
				}
				switch mode {
				case "stop":
					code, _, body := e.post(conv, "/cli/stop", map[string]string{"turn": "first"})
					if code != 204 {
						t.Fatal(code, body)
					}
				case "timeout":
					clock.advance(nodeWaitBudget)
				case "workspace":
					update(`DELETE FROM node_workspaces WHERE node_id=?`, n.id)
				case "moved":
					update(`UPDATE cli_accounts SET node_id=NULL WHERE id=?`, account.id)
				case "account":
					update(`UPDATE cli_accounts SET state='reconnect' WHERE id=?`, account.id)
				case "capability":
					n.mu.Lock()
					n.missing = map[cliworker.CLI]bool{cliworker.Claude: true}
					n.mu.Unlock()
				case "platform":
					n.setBoot("linux", "linux")
				case "model":
					e.svc.SetModelWriter((&modelCalls{revision: startRevision + 1}).writer())
				case "late-stop", "late-loss":
					n.mu.Lock()
					n.healthed = func(*http.Request) {
						if mode == "late-stop" {
							e.svc.markStopped(fmtID(conv, "first"))
							return
						}
						if _, err := e.db.Exec(`UPDATE nodes SET loss_epoch=loss_epoch+1 WHERE id=?`, n.id); err != nil {
							t.Error(err)
						}
					}
					n.mu.Unlock()
				case "owner":
					update(`UPDATE users SET node_loss_epoch=node_loss_epoch+1 WHERE id=?`, e.owner.id)
				}
				link.set(n.id, n.remote())
			}
			rev := int64(startRevision)
			data, err := json.Marshal(turnBody{Turn: "first", CLI: "claude", Model: "default", Prompt: "hello", ModelRevision: &rev})
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, "/cli/turn", bytes.NewReader(data))
			r.Header.Set("Authorization", fmt.Sprintf("Bearer conv-%d", conv))
			e.tools.ServeHTTP(rec, r)
			if rec.notice != nil || server.starts.Load() != 0 {
				t.Fatal("did not wait on the selected computer", rec.Body.String())
			}
			want := cliworker.StatusFailed
			switch mode {
			case "stop", "late-stop":
				want = cliworker.StatusStopped
			case "reconnect":
				want = cliworker.StatusOK
				if len(n.starts()) != 1 {
					t.Fatal("wrong start count", n.paths())
				}
			}
			if mode != "reconnect" && (len(n.starts()) != 0 || e.rows() != 0 || e.sessionOf(conv, "claude") != "") {
				t.Fatal("started without authority", n.paths())
			}
			var last cliworker.Event
			dec := json.NewDecoder(rec.Body)
			for dec.More() {
				if err := dec.Decode(&last); err != nil {
					t.Fatal(err)
				}
			}
			if last.Type != cliworker.EventDone || last.Status != want {
				t.Fatal(last)
			}
		})
	}
}

func TestWindowsNodeWaitEndsWithRequest(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	if _, err := e.db.Exec(`UPDATE nodes SET os='windows' WHERE id=?`, n.id); err != nil {
		t.Fatal(err)
	}
	e.link().drop(n.id)
	conv := e.conversation(e.owner)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, events, _ := e.postWith(ctx, conv, "/cli/turn", turnBody{Turn: "first", CLI: "claude", Model: "default", Prompt: "hello"})
	if len(events) == 0 || events[0].Text != waitingComputer || events[0].Code != cliworker.NoticeNodeReconnecting || ctx.Err() == nil || e.rows() != 0 || len(n.requests()) != 0 {
		t.Fatal(events)
	}
}
