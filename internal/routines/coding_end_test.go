package routines

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/unattended"
)

func (w *codingWorld) claimedRun(r Routine) unattended.Work {
	w.t.Helper()
	turn := w.started(r)
	w.send(turn)
	return turn
}

func (w *codingWorld) send(turn unattended.Work) {
	w.t.Helper()
	w.offer(turn)
	w.inTx(func(tx *sql.Tx) error {
		_, err := unattended.Start(w.t.Context(), tx, turnOf(turn))
		return err
	})
}

func (w *codingWorld) offer(turn unattended.Work) {
	w.t.Helper()
	id := turnOf(turn)
	w.inTx(func(tx *sql.Tx) error {
		_, _, err := unattended.Claim(w.t.Context(), tx, turn, "identity", id, "sent", w.svc.clock())
		return err
	})
	if ok, err := unattended.Offer(w.t.Context(), w.svc.db, id, 1); err != nil || !ok {
		w.t.Fatalf("the turn was not offered: %v", err)
	}
}

func turnOf(turn unattended.Work) string {
	_, attempt, _ := strings.Cut(turn.Item, ":")
	return "c" + itoa(turn.Conversation) + "-a" + attempt
}

func (w *codingWorld) finishTurn(turn unattended.Work) {
	w.t.Helper()
	w.inTx(func(tx *sql.Tx) error {
		_, err := unattended.Finish(w.t.Context(), tx, w.svc.Turns(), turnOf(turn), unattended.Outcome{Known: true, Launched: true, Status: "failed"}, w.svc.clock())
		return err
	})
}

func (w *codingWorld) owes(turn unattended.Work) bool {
	w.t.Helper()
	return w.scalar(`SELECT count(*) FROM unattended_turns WHERE turn = ? AND state <> 'ended' AND stop_reason <> ''`, turnOf(turn)) == 1
}

func (w *codingWorld) lostStart(r Routine, sent func(unattended.Work)) unattended.Work {
	w.t.Helper()
	w.st.lostReply = true
	w.at(firstDue)
	w.runDue()
	run := w.onlyRun(r.ID)
	if run.state != RunStarting {
		w.t.Fatalf("run = %+v", run)
	}
	id := w.linkedConversation(originKey(run.id))
	turn := w.work(id)
	sent(turn)
	w.exec(`UPDATE conversations SET origin_submission = NULL WHERE id = ?`, id)
	w.st.startErr = conversations.ErrRuntimeDown
	return turn
}

func TestARunWhoseStartWasNeverConfirmedButSentItsTurnHasUnknownEffects(t *testing.T) {
	for _, c := range []struct{ over, recorded bool }{{false, true}, {true, true}, {false, false}, {true, false}} {
		w, over := newCodingWorld(t), c.over
		r := w.active(nil)
		sent := w.offer
		if c.recorded {
			sent = w.send
		}
		turn := w.lostStart(r, sent)
		if over {
			w.finishTurn(turn)
		}
		w.at("2026-12-01T11:31:00Z")
		w.runDue()
		if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineEffectsUnknown) {
			t.Fatalf("run = %+v", run)
		}
		if w.owes(turn) == over {
			t.Fatalf("a stop is owed: %v, the turn is over: %v", !over, over)
		}
	}
}

func TestARefusedStartThatSentItsTurnIsKeptWithUnknownEffects(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	turn := w.lostStart(r, w.send)
	w.st.startErr = refuseCalls
	w.at("2026-12-01T11:02:00Z")
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineEffectsUnknown) || !w.owes(turn) {
		t.Fatalf("run = %+v", run)
	}
}

func TestPausingKeepsAnUnconfirmedRunThatSentItsTurn(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	w.lostStart(r, w.send)
	yes := true
	if _, err := w.svc.Update(t.Context(), w.ws, w.bob, r.ID, Patch{Paused: &yes}); err != nil {
		t.Fatal(err)
	}
	if run := w.onlyRun(r.ID); run.state != RunStarting {
		t.Fatalf("run = %+v", run)
	}
}

func TestAChangeDuringARunEndsIt(t *testing.T) {
	title := "Another"
	for name, tc := range map[string]struct {
		change func(*codingWorld, Routine)
		code   apierr.Code
		reason string
		kept   bool
	}{
		"edited": {code: apierr.CodeRoutineAcceptanceEnded, change: func(w *codingWorld, r Routine) {
			if _, err := w.svc.Update(w.t.Context(), w.ws, w.bob, r.ID, Patch{Title: &title}); err != nil {
				w.t.Fatal(err)
			}
		}},
		"edited and accepted again": {code: apierr.CodeRoutineAcceptanceEnded, change: func(w *codingWorld, r Routine) {
			if _, err := w.svc.Update(w.t.Context(), w.ws, w.bob, r.ID, Patch{Title: &title}); err != nil {
				w.t.Fatal(err)
			}
			w.accept(r)
		}},
		"signed in again": {kept: true, code: apierr.CodeRoutineAcceptanceEnded, change: func(w *codingWorld, _ Routine) { w.login++ }},
		"policy": {kept: true, code: apierr.CodeAgentPolicyModelDenied, reason: string(agentpolicy.ReasonModel), change: func(w *codingWorld, _ Routine) {
			w.allowOnly(w.ws, w.ann, "acme/inst")
		}},
		"tool class": {kept: true, code: apierr.CodeAgentPolicyModelDenied, reason: string(agentpolicy.ReasonToolClass), change: func(w *codingWorld, _ Routine) {
			w.denyClass("external")
		}},
		"login withdrawn": {kept: true, code: apierr.CodeRoutineModelUnknown, change: func(w *codingWorld, _ Routine) { w.login = 0 }},
		"admin": {kept: true, code: apierr.CodeRoutineAdminPaused, change: func(w *codingWorld, r Routine) {
			if _, err := w.svc.SetEnabled(w.t.Context(), w.ws, w.ann, r.ID, false); err != nil {
				w.t.Fatal(err)
			}
		}},
	} {
		for when, outcome := range map[string]conversations.Outcome{
			"while it works":        {},
			"just as it ends well":  {Settled: true, Status: "done", Result: conversations.TurnOK},
			"just before it failed": {Settled: true, Status: "done", Result: conversations.TurnFailed},
			"and its turn stopped":  {Settled: true, Status: "unanswered", Result: conversations.TurnStopped},
		} {
			t.Run(name+" "+when, func(t *testing.T) {
				w := newCodingWorld(t)
				r := w.active(nil)
				turn := w.claimedRun(r)
				tc.change(w, r)
				w.st.outcome = outcome
				w.at("2026-12-01T11:02:00Z")
				w.runDue()
				run := w.onlyRun(r.ID)
				if outcome.Succeeded() && tc.kept {
					if run.state != RunDone {
						t.Fatalf("run = %+v", run)
					}
					return
				}
				if run.state != RunFailed || run.code != string(tc.code) || !w.owes(turn) {
					t.Fatalf("run = %+v, owed %v", run, w.owes(turn))
				}
				if !outcome.Settled && len(w.st.stops) != 1 {
					t.Fatalf("%d stops", len(w.st.stops))
				}
				list, err := w.svc.Runs(t.Context(), w.ws, w.bob, r.ID)
				if err != nil || len(list) != 1 || list[0].ErrorReason != tc.reason {
					t.Fatalf("runs = %+v, %v", list, err)
				}
			})
		}
	}
}

func TestARunCutShortWhoseStopFailsKeepsItsReasonAndIsStoppedAgain(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	turn := w.claimedRun(r)
	w.allowOnly(w.ws, w.ann, "acme/inst")
	w.st.stopErr = errors.New("away")
	w.at("2026-12-01T11:02:00Z")
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunRunning || run.code != string(apierr.CodeAgentPolicyModelDenied) {
		t.Fatalf("run = %+v", run)
	}
	if err := w.allowed(turn); !errors.Is(err, ErrRunOver) {
		t.Fatalf("tools of a run cut short = %v", err)
	}
	if !w.owes(turn) {
		t.Fatal("a run cut short owes its turn no stop")
	}
	w.st.stopErr = nil
	w.at("2026-12-01T11:04:00Z")
	w.runDue()
	list, err := w.svc.Runs(t.Context(), w.ws, w.bob, r.ID)
	if err != nil || list[0].State != RunFailed || list[0].ErrorReason != string(agentpolicy.ReasonModel) || len(w.st.stops) != 2 {
		t.Fatalf("runs = %+v, %v, %d stops", list, err, len(w.st.stops))
	}
}

func TestAScheduledPolicyRefusalKeepsItsReason(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	w.allowOnly(w.ws, w.ann, "acme/inst")
	w.at(firstDue)
	w.runDue()
	list, err := w.svc.Runs(t.Context(), w.ws, w.bob, r.ID)
	if err != nil || len(list) != 1 || list[0].ErrorCode != string(apierr.CodeAgentPolicyModelDenied) || list[0].ErrorReason != string(agentpolicy.ReasonModel) {
		t.Fatalf("runs = %+v, %v", list, err)
	}
	if n := w.scalar(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ?`, w.bob, string(notifications.KindRoutineFailed)); n != 1 {
		t.Fatalf("%d notices", n)
	}
}

func TestARunThatEndsOwesItsTurnAStop(t *testing.T) {
	for name, leave := range map[string]func(*codingWorld, Routine){
		"timed out": func(w *codingWorld, _ Routine) { w.at("2026-12-01T11:31:00Z"); w.runDue() },
		"stopped in the chat": func(w *codingWorld, _ Routine) {
			w.st.outcome = conversations.Outcome{Settled: true, Status: "unanswered", Result: conversations.TurnStopped}
			w.at("2026-12-01T11:02:00Z")
			w.runDue()
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			turn := w.claimedRun(r)
			if w.owes(turn) {
				t.Fatal("an open run already owes a stop")
			}
			leave(w, r)
			if !w.owes(turn) {
				t.Fatal("the turn is not owed a stop")
			}
		})
	}
}

func TestAChangeThatEndsARunOwesItsStopAtOnceAndUndoingItGivesNothingBack(t *testing.T) {
	title := "Another"
	for name, tc := range map[string]struct {
		change func(*codingWorld, Routine)
		code   apierr.Code
	}{
		"edited": {code: apierr.CodeRoutineAcceptanceEnded, change: func(w *codingWorld, r Routine) {
			if _, err := w.svc.Update(w.t.Context(), w.ws, w.bob, r.ID, Patch{Title: &title}); err != nil {
				w.t.Fatal(err)
			}
		}},
		"accepted again": {code: apierr.CodeRoutineAcceptanceEnded, change: func(w *codingWorld, r Routine) {
			w.at("2026-12-01T11:01:00Z")
			w.inTx(func(tx *sql.Tx) error {
				_, err := w.svc.accept(w.t.Context(), tx, w.ws, w.bob, r.ID, r.Version, r.Model)
				return err
			})
		}},
		"turned off by an admin and on again": {code: apierr.CodeRoutineAdminPaused, change: func(w *codingWorld, r Routine) {
			if _, err := w.svc.SetEnabled(w.t.Context(), w.ws, w.ann, r.ID, false); err != nil {
				w.t.Fatal(err)
			}
		}},
	} {
		for _, claimed := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, claimed %v", name, claimed), func(t *testing.T) {
				w := newCodingWorld(t)
				r := w.active(nil)
				turn := w.started(r)
				if claimed {
					w.send(turn)
				}
				tc.change(w, r)
				if w.owes(turn) != claimed {
					t.Fatalf("owes a stop: %v", !claimed)
				}
				if tc.code == apierr.CodeRoutineAdminPaused {
					if _, err := w.svc.SetEnabled(t.Context(), w.ws, w.ann, r.ID, true); err != nil {
						t.Fatal(err)
					}
				}
				if err := w.allowed(turn); !errors.Is(err, ErrRunOver) {
					t.Fatalf("allowed after the change = %v", err)
				}
				w.at("2026-12-01T11:02:00Z")
				w.runDue()
				if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(tc.code) {
					t.Fatalf("run = %+v", run)
				}
			})
		}
	}
}

func TestADeletedRoutineOwesItsRunAStop(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	turn := w.claimedRun(r)
	if err := w.svc.Delete(t.Context(), w.ws, w.bob, r.ID); err != nil {
		t.Fatal(err)
	}
	if !w.owes(turn) {
		t.Fatal("the turn of a deleted routine is owed no stop")
	}
	if err := w.allowed(turn); !errors.Is(err, ErrRunOver) {
		t.Fatalf("allowed = %v", err)
	}
}

func TestAnOwnersPauseLetsTheRunFinish(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	turn := w.claimedRun(r)
	yes := true
	if _, err := w.svc.Update(t.Context(), w.ws, w.bob, r.ID, Patch{Paused: &yes}); err != nil {
		t.Fatal(err)
	}
	if err := w.allowed(turn); err != nil || w.owes(turn) {
		t.Fatalf("allowed = %v, owed %v", err, w.owes(turn))
	}
}

func TestARunItsOwnerStoppedSaysSo(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	w.claimedRun(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "unanswered", Result: conversations.TurnStopped}
	w.at("2026-12-01T11:02:00Z")
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineStopped) {
		t.Fatalf("run = %+v", run)
	}
}

func (w *codingWorld) refused(turn unattended.Work, reason string) {
	w.t.Helper()
	w.inTx(func(tx *sql.Tx) error {
		return unattended.Refused(w.t.Context(), tx, w.svc.Turns(), turn, "identity", turnOf(turn), reason, "failed", w.svc.clock())
	})
}

func TestATurnThatWaitedPastTheRunsLimitNeverStarts(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	turn := w.started(r)
	w.at("2026-12-01T11:29:00Z")
	if err := w.allowed(turn); err != nil {
		t.Fatalf("inside the limit = %v", err)
	}
	w.at("2026-12-01T11:31:00Z")
	if err := w.allowed(turn); !errors.Is(err, ErrRunTimedOut) {
		t.Fatalf("allowed = %v", err)
	}
	w.refused(turn, string(code(ErrRunTimedOut)))
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnFailed}
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineTimedOut) {
		t.Fatalf("run = %+v", run)
	}
}

func TestARefusalKeepsItsReasonEvenWhenTheChangeIsUndoneBeforeTheRunEnds(t *testing.T) {
	for reason, want := range map[string][2]string{
		string(agentpolicy.ReasonPersonalCLI): {string(apierr.CodeAgentPolicyModelDenied), string(agentpolicy.ReasonPersonalCLI)},
		string(code(ErrAdminPaused)):          {string(apierr.CodeRoutineAdminPaused), ""},
		string(code(ErrAcceptance)):           {string(apierr.CodeRoutineAcceptanceEnded), ""},
		unattended.ReasonBudget:               {string(apierr.CodeRoutineRunFailed), ""},
		unattended.ReasonSpaceLost:            {string(apierr.CodeRoutineSpaceLost), ""},
		unattended.ReasonOutdated:             {string(apierr.CodeRoutineWorkerOutdated), ""},
	} {
		t.Run(reason, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			w.refused(w.started(r), reason)
			w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnFailed}
			w.at("2026-12-01T11:02:00Z")
			w.runDue()
			list, err := w.svc.Runs(t.Context(), w.ws, w.bob, r.ID)
			if err != nil || list[0].State != RunFailed || list[0].ErrorCode != want[0] || list[0].ErrorReason != want[1] {
				t.Fatalf("runs = %+v, %v", list, err)
			}
		})
	}
}

func TestATurnThatFailedOnItsOwnIsNotCalledATimeout(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	turn := w.claimedRun(r)
	w.at("2026-12-01T11:31:00Z")
	w.finishTurn(turn)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnFailed}
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineRunFailed) {
		t.Fatalf("run = %+v", run)
	}
}

func TestUnknownEffectsAreSaidWhateverElseChanged(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	w.claimedRun(r)
	w.allowOnly(w.ws, w.ann, "acme/inst")
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnEffectsUnknown}
	w.at("2026-12-01T11:02:00Z")
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineEffectsUnknown) {
		t.Fatalf("run = %+v", run)
	}
}
