package budgets

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/usage"
)

func (w *world) join(group, user int64) {
	w.t.Helper()
	w.exec(`INSERT INTO scim_group_members (group_id, user_id) VALUES (?, ?)`, group, user)
}

func (w *world) leave(group, user int64) {
	w.t.Helper()
	w.exec(`DELETE FROM scim_group_members WHERE group_id = ? AND user_id = ?`, group, user)
}

func (w *world) groupCap(group int64, amount string) {
	w.t.Helper()
	if err := w.svc.SetGroupCap(context.Background(), w.ws, w.ann, group, amount); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) spendDollars(dollars int64) {
	w.t.Helper()
	n := w.scalar(`SELECT count(*) FROM agent_usage_daily WHERE user_id = ? AND day LIKE '2026-12-%'`, w.bob)
	w.spent(w.ws, w.bob, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(n)).Format("2006-01-02"), "ws1-openai", "big", usage.FundingWorkspaceKey, dollars*1_000_000)
}

func (w *world) capOfBob() (string, string) {
	w.t.Helper()
	out, err := w.svc.Overview(context.Background(), w.ws)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, p := range out.People {
		if p.User == w.bob {
			if p.EffectiveCap == nil {
				return "", p.CapSource
			}
			return *p.EffectiveCap, p.CapSource
		}
	}
	w.t.Fatal("bob is not in the overview")
	return "", ""
}

func (w *world) wantCap(amount, source string) {
	w.t.Helper()
	if got, src := w.capOfBob(); got != amount || src != source {
		w.t.Fatalf("effective cap = %q from %q, want %q from %q", got, src, amount, source)
	}
	mine, err := w.svc.Mine(context.Background(), w.ws, w.bob)
	if err != nil {
		w.t.Fatal(err)
	}
	wantMine := source
	if source == SourceUnlimited {
		wantMine = SourceNone
	}
	if mine.CapSource != wantMine || (amount == "") != (mine.Cap == nil) || (mine.Cap != nil && *mine.Cap != amount) {
		w.t.Fatalf("mine = %+v, want %q from %q", mine, amount, wantMine)
	}
}

func TestTheNarrowestGroupCapWinsWhateverTheOrderOfTheRowsAndAGroupWithNoCapSaysNothing(t *testing.T) {
	for name, caps := range map[string][]string{"ascending": {"50", "100", ""}, "descending": {"", "100", "50"}, "middle first": {"100", "", "50"}} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			ctx := context.Background()
			for i, amount := range caps {
				group := w.group(w.ws, "Team "+string(rune('A'+i)))
				w.join(group, w.bob)
				if amount != "" {
					w.groupCap(group, amount)
				}
			}
			w.wantCap("50", SourceGroup)
			w.spendDollars(49)
			res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
			if err != nil {
				t.Fatalf("under the narrowest cap: %v", err)
			}
			res.Release(ctx)
			w.spendDollars(1)
			if e := exceeded(t, func() error { _, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey)); return err }()); e.Cap != "50" {
				t.Errorf("refusal cap = %q, want 50", e.Cap)
			}
		})
	}
}

func TestAGroupCapAndTheDefaultBindAsTheSmallerOfTheTwo(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	group := w.group(w.ws, "Sales")
	w.join(group, w.bob)
	w.groupCap(group, "50")
	w.wantCap("50", SourceGroup)
	if err := w.svc.SetCap(ctx, w.ws, w.ann, nil, "40"); err != nil {
		t.Fatal(err)
	}
	w.wantCap("40", SourceDefault)
	w.spendDollars(40)
	if e := exceeded(t, func() error { _, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey)); return err }()); e.Cap != "40" {
		t.Errorf("a group cap above the default was not clipped: %q", e.Cap)
	}
	w.groupCap(group, "30")
	w.wantCap("30", SourceGroup)
	if e := exceeded(t, func() error { _, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey)); return err }()); e.Cap != "30" {
		t.Errorf("a group cap below the default did not bind: %q", e.Cap)
	}
	w.groupCap(group, "40")
	w.wantCap("40", SourceGroup)
}

func TestAPersonsOwnCapOrExemptionIsNotClippedByAGroup(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	group := w.group(w.ws, "Sales")
	w.join(group, w.bob)
	w.groupCap(group, "50")
	w.spendDollars(60)
	refused(t, w.admit())

	w.cap("200")
	w.wantCap("200", SourcePerson)
	if err := w.admit(); err != nil {
		t.Fatalf("a personal cap above the group's: %v", err)
	}
	if err := w.svc.SetUnlimited(ctx, w.ws, w.ann, w.bob); err != nil {
		t.Fatal(err)
	}
	w.wantCap("", SourceUnlimited)
	if err := w.admit(); err != nil {
		t.Fatalf("an exemption over a group cap: %v", err)
	}
	w.cap("0")
	w.wantCap("0", SourcePerson)
	refused(t, w.admit())
	if err := w.svc.ClearCap(ctx, w.ws, w.ann, &w.bob); err != nil {
		t.Fatal(err)
	}
	w.wantCap("50", SourceGroup)
	refused(t, w.admit())
}

func TestLeavingAGroupChangesTheNextAdmissionAndNeverAHeldReservation(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	group := w.group(w.ws, "Sales")
	w.join(group, w.bob)
	w.groupCap(group, "5")
	held, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	if err != nil || held == nil {
		t.Fatalf("first admission: %v", err)
	}
	w.spendDollars(5)
	refused(t, w.admit())
	before := w.heldAmounts()
	spend := w.spend().Cost.String()
	w.leave(group, w.bob)
	w.wantCap("", SourceNone)
	if err := w.admit(); err != nil {
		t.Fatalf("after leaving the group: %v", err)
	}
	if got := w.heldAmounts(); len(got) != len(before) || got[0] != before[0] || w.spend().Cost.String() != spend {
		t.Errorf("reservations %v, want %v unchanged; spend %s, want %s", got, before, w.spend().Cost, spend)
	}
	held.Release(ctx)
	if w.reservations() != 0 {
		t.Error("the held reservation was not released by its own handle")
	}
	w.join(group, w.bob)
	refused(t, w.admit())
}

func TestADeletedGroupAClearedCapAndAReactivatedPersonApplyAtTheVeryNextCall(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	group := w.group(w.ws, "Sales")
	w.join(group, w.bob)
	w.groupCap(group, "1")
	w.spendDollars(2)
	refused(t, w.admit())

	if err := w.svc.ClearGroupCap(ctx, w.ws, w.ann, group); err != nil {
		t.Fatal(err)
	}
	if err := w.admit(); err != nil {
		t.Fatalf("after clearing the cap: %v", err)
	}
	w.groupCap(group, "1")
	refused(t, w.admit())
	w.exec(`DELETE FROM scim_groups WHERE id = ?`, group)
	if err := w.admit(); err != nil {
		t.Fatalf("after deleting the group: %v", err)
	}

	again := w.group(w.ws, "Support")
	w.join(again, w.bob)
	w.groupCap(again, "1")
	refused(t, w.admit())
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob)
	w.wantMembersWithoutBob()
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.bob)
	refused(t, w.admit())
}

func (w *world) wantMembersWithoutBob() {
	w.t.Helper()
	out, err := w.svc.Overview(context.Background(), w.ws)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, p := range out.People {
		if p.User == w.bob {
			w.t.Fatal("a person who left is in the overview")
		}
	}
}

func TestAGroupOfAnotherWorkspaceNeverAppliesEvenToAPersonInBoth(t *testing.T) {
	w := newWorld(t)
	foreign := w.group(w.other, "Support")
	w.join(foreign, w.bob)
	if err := w.svc.SetGroupCap(context.Background(), w.other, w.ann, foreign, "1"); err != nil {
		t.Fatal(err)
	}
	w.spendDollars(5)
	if err := w.admit(); err != nil {
		t.Fatalf("a cap of workspace B refused a turn of workspace A: %v", err)
	}
	w.wantCap("", SourceNone)
	other, err := w.svc.Overview(context.Background(), w.other)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, p := range other.People {
		if p.User == w.bob {
			found = true
			if p.EffectiveCap == nil || *p.EffectiveCap != "1" || p.CapSource != SourceGroup || p.CapGroup == nil || p.CapGroup.ID != foreign {
				t.Errorf("bob in workspace B = %+v", p)
			}
		}
	}
	if !found {
		t.Fatal("bob is missing from workspace B")
	}
	native := w.group(w.ws, "Sales")
	w.join(native, w.bob)
	w.groupCap(native, "9")
	w.wantCap("9", SourceGroup)
}

func TestConcurrentAdmissionsUnderAGroupCapAdmitExactlyWhatFits(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	group := w.group(w.ws, "Sales")
	w.join(group, w.bob)
	w.groupCap(group, "1")
	var wg sync.WaitGroup
	var mu sync.Mutex
	admitted := 0
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
			if err == nil && res != nil {
				mu.Lock()
				admitted++
				mu.Unlock()
				return
			}
			if _, ok := AsExceeded(err); !ok {
				t.Errorf("err = %v", err)
			}
		}()
	}
	wg.Wait()
	if admitted != 4 || w.reservations() != 4 {
		t.Errorf("%d admitted and %d held under a group cap of 1, want exactly 4", admitted, w.reservations())
	}
}

func TestGroupCapAlertsFireOncePerThresholdAndFollowTheEffectiveCap(t *testing.T) {
	w := newWorld(t)
	wide := w.group(w.ws, "Wide")
	w.join(wide, w.bob)
	w.groupCap(wide, "100")
	w.spendDollars(70)
	if err := w.admit(); err != nil {
		t.Fatal(err)
	}
	if w.notices(w.bob, "budget_reached") != 0 {
		t.Fatal("an alert under 80% of the group cap")
	}
	w.spendDollars(10)
	for i := 0; i < 3; i++ {
		if err := w.admit(); err != nil {
			t.Fatal(err)
		}
	}
	if w.notices(w.bob, "budget_reached") != 1 || w.notices(w.ann, "budget_member_reached") != 1 {
		t.Fatalf("at 80%%: person %d, admin %d", w.notices(w.bob, "budget_reached"), w.notices(w.ann, "budget_member_reached"))
	}
	narrow := w.group(w.ws, "Narrow")
	w.join(narrow, w.bob)
	w.groupCap(narrow, "85")
	if err := w.admit(); err != nil {
		t.Fatal(err)
	}
	if w.notices(w.bob, "budget_reached") != 1 {
		t.Fatal("80% was sent again after the person joined a lower-capped group")
	}
	w.spendDollars(6)
	refused(t, w.admit())
	refused(t, w.admit())
	if w.notices(w.bob, "budget_reached") != 2 || w.notices(w.ann, "budget_member_reached") != 2 {
		t.Fatalf("at 100%% of the narrower cap: person %d, admin %d", w.notices(w.bob, "budget_reached"), w.notices(w.ann, "budget_member_reached"))
	}
	w.leave(narrow, w.bob)
	w.leave(wide, w.bob)
	if err := w.admit(); err != nil {
		t.Fatal(err)
	}
	if got := w.notices(w.bob, "budget_reached"); got != 2 {
		t.Fatalf("an alert after leaving every group: %d", got)
	}
	w.now = time.Date(2027, 1, 3, 9, 0, 0, 0, time.UTC)
	w.join(wide, w.bob)
	w.spent(w.ws, w.bob, "2027-01-02", "ws1-openai", "big", usage.FundingWorkspaceKey, 80_000_000)
	if err := w.admit(); err != nil {
		t.Fatal(err)
	}
	if w.notices(w.bob, "budget_reached") != 3 {
		t.Fatal("80% of the group cap was not sent again in a new month")
	}
}

func TestACapOfZeroInAGroupSendsNoAlertAndRefusesEveryWorkspaceTurn(t *testing.T) {
	w := newWorld(t)
	group := w.group(w.ws, "Frozen")
	w.join(group, w.bob)
	w.groupCap(group, "0")
	w.spendDollars(1)
	refused(t, w.admit())
	if w.notices(w.bob, "budget_reached") != 0 || w.scalar(`SELECT count(*) FROM usage_budget_alerts`) != 0 {
		t.Fatal("a cap of 0 sent an alert")
	}
}

func TestAGroupCapKeepsUnpricedOwnAccountPairedAndMonthRulesOfAPersonalCap(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	group := w.group(w.ws, "Sales")
	w.join(group, w.bob)
	w.groupCap(group, "1")
	w.spendDollars(2)
	refused(t, w.admit())
	for _, funding := range []usage.Funding{usage.FundingPersonalProvider, usage.FundingPersonalCLILogin, usage.FundingPairedComputer} {
		if res, err := w.svc.Reserve(ctx, w.turn(funding)); err != nil || res != nil {
			t.Errorf("%s turn: %v, %v, want no reservation and no refusal", funding, res, err)
		}
	}
	unpriced := w.turn(usage.FundingWorkspaceKey)
	unpriced.Model = "mystery"
	if res, err := w.svc.Reserve(ctx, unpriced); err != nil || res != nil {
		t.Errorf("an unpriced model: %v, %v, want it let through", res, err)
	}
	w.now = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := w.admit(); err != nil {
		t.Fatalf("a new UTC month under the group cap: %v", err)
	}
}

func TestAMemberReadsOnlyTheSourceOfTheirCapAndNeverAGroup(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	group := w.group(w.ws, "Secret Sales Team")
	w.join(group, w.bob)
	w.groupCap(group, "7")
	mine, err := w.svc.Mine(ctx, w.ws, w.bob)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(mine)
	if err != nil {
		t.Fatal(err)
	}
	if mine.CapSource != SourceGroup || strings.Contains(string(raw), "Secret") || strings.Contains(string(raw), "group_id") || strings.Contains(string(raw), "cap_group") {
		t.Errorf("a member's reply: %s", raw)
	}
	annMine, err := w.svc.Mine(ctx, w.ws, w.ann)
	if err != nil || annMine.CapSource != SourceNone || annMine.Cap != nil {
		t.Errorf("another member's reply: %+v, %v", annMine, err)
	}
	if _, err := w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey)); err != nil {
		t.Fatal(err)
	}
	w.spendDollars(8)
	_, err = w.svc.Reserve(ctx, w.turn(usage.FundingWorkspaceKey))
	api := exceeded(t, err).API()
	if raw, _ := json.Marshal(api.Params); strings.Contains(string(raw), "Secret") || strings.Contains(string(raw), "group") {
		t.Errorf("the refusal names a group: %s", raw)
	}
	out, err := w.svc.Overview(ctx, w.ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range out.People {
		if p.User == w.bob && (p.CapGroup == nil || p.CapGroup.ID != group || p.CapGroup.Name != "Secret Sales Team") {
			t.Errorf("the admin's view of bob = %+v", p)
		}
		if p.User == w.ann && p.CapGroup != nil {
			t.Errorf("a group on a person who is in none: %+v", p)
		}
	}
}
