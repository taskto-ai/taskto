package conversations

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func (r *sharedReading) leavesTeamSpace() {
	r.t.Helper()
	r.exec("DELETE FROM space_members WHERE space_id = ? AND user_id = ?", teamSpace, r.reader.id)
}

func (r *sharedReading) teamSteps(said string) map[string][]any {
	link := fmt.Sprintf("[%s](/w/%d/knowledge/%d:%s.md)", said, r.ws, teamSpace, said)
	return map[string][]any{
		"a document":                {asks(1, stepCallPart("c1", "read_doc", inSpace(teamSpace, said))), answers(2, "c1", "read_doc", saidIn(teamSpace, said))},
		"a link":                    {asks(1, stepCallPart("c1", "ask_question", map[string]any{"text": link})), answers(2, "c1", "ask_question", "asked")},
		"a change of a CLI turn":    cliAnswers(map[string]any{"changes": []any{map[string]any{"kind": "card", "space": teamSpace, "title": said}}}),
		"an app a CLI turn changed": cliAnswers(map[string]any{"apps": []any{map[string]any{"id": 4, "space": teamSpace, "name": said}}}),
	}
}

func TestAReaderSeesTheAgentsWorkInATeamSpaceOnlyWhileTheyCanOpenIt(t *testing.T) {
	states := map[string]struct {
		change func(r *sharedReading)
		shows  bool
	}{
		"a member": {func(*sharedReading) {}, true},
		"never a member, and an admin of the workspace": {func(r *sharedReading) {
			r.leavesTeamSpace()
			r.exec("UPDATE memberships SET role = 'admin' WHERE user_id = ? AND workspace_id = ?", r.reader.id, r.ws)
		}, false},
		"removed":               {(*sharedReading).leavesTeamSpace, false},
		"removed, then back":    {func(r *sharedReading) { r.leavesTeamSpace(); r.e.joinsTeamSpace(r.reader.id) }, true},
		"only others are there": {func(r *sharedReading) { r.leavesTeamSpace(); r.e.joinsTeamSpace(r.owner.id) }, false},
		"a space put away":      {func(r *sharedReading) { r.exec("UPDATE spaces SET archived_at = created_at WHERE id = ?", teamSpace) }, true},
	}
	for name, state := range states {
		t.Run(name, func(t *testing.T) {
			eachReader(t, func(t *testing.T, r *sharedReading) {
				state.change(r)
				for what, steps := range r.teamSteps(hush) {
					for where, got := range r.everywhere(steps...) {
						if strings.Contains(got, hush) != state.shows {
							t.Errorf("%s, the %s = %s, want it shown: %t", what, where, got, state.shows)
						}
					}
				}
			})
		})
	}
}

func TestAnIdleChatFollowsTheReadersAccessToATeamSpace(t *testing.T) {
	eachReader(t, func(t *testing.T, r *sharedReading) {
		ticks := make(chan time.Time)
		r.e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return ticks, func() {} }
		steps := r.teamSteps(hush)["a document"]
		fresh := func() string {
			t.Helper()
			r.watches++
			r.e.rt.watch(t, r.watches).send(t, valueLine(steps...))
			for {
				if ev := r.stream.next(); ev.data != "" {
					return ev.data
				}
			}
		}
		quiet := func(when string) {
			t.Helper()
			ticks <- time.Time{}
			if ev := r.stream.next(); ev.comment != "heartbeat" {
				t.Fatalf("%s the stream sent %+v, want only its heartbeat", when, ev)
			}
		}
		if got := r.sends(valueLine(steps...)); !strings.Contains(got, hush) {
			t.Fatalf("a member's snapshot = %s, want the step", got)
		}
		quiet("with nothing changed")

		r.leavesTeamSpace()
		r.e.svc.LeftSpace(teamSpace, r.reader.id)
		r.e.rt.watch(t, r.watches+1)
		quiet("while the fresh snapshot is on its way")
		if n := r.e.rt.opened(); n != r.watches+2 {
			t.Fatalf("the stream opened %d watches, want no other while it waits for one", n)
		}
		if got := fresh(); !strings.HasPrefix(got, `{"type":"value"`) || strings.Contains(got, hush) {
			t.Fatalf("once removed from the space the stream sent %s, want a fresh snapshot without the step", got)
		}
		quiet("once the step is gone")

		r.e.joinsTeamSpace(r.reader.id)
		ticks <- time.Time{}
		if got := fresh(); !strings.Contains(got, hush) {
			t.Fatalf("once back in the space the stream sent %s, want the step again", got)
		}
	})
}

func TestAStepThatNamesTheReadersOwnPrivateSpaceIsWithheld(t *testing.T) {
	eachReader(t, func(t *testing.T, r *sharedReading) {
		var own int64
		if err := r.e.db.QueryRow("SELECT id FROM spaces WHERE owner_id = ? AND workspace_id = ?", r.reader.id, r.ws).Scan(&own); err != nil {
			t.Fatal(err)
		}
		for where, got := range r.everywhere(asks(1, stepCallPart("c1", "read_doc", inSpace(own, hush)))) {
			if strings.Contains(got, hush) {
				t.Errorf("the %s = %s, want only shared spaces to show", where, got)
			}
		}
	})
}
