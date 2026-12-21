package directory_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/directory"
	"taskto.ai/taskto/internal/directory/testgoogle"
	"taskto.ai/taskto/internal/schedule"
)

func (s *stack) members(workspace int64) int {
	s.t.Helper()
	return int(s.one(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND source = 'scim'`, workspace))
}

func (s *stack) addPeople(n int) {
	s.t.Helper()
	for i := 1; i <= n; i++ {
		s.fake.Add(person(fmt.Sprintf("2%04d", i), fmt.Sprintf("p%d@example.test", i)))
	}
}

func midPull(t *testing.T, afterWrite int, act func(s *stack, id string)) (*stack, string) {
	t.Helper()
	var s *stack
	var id string
	fired := false
	s = newStackWith(t, schedule.Options{}, func(p directory.Provisioner) directory.Provisioner {
		return &hooked{Provisioner: p, after: func(n int) {
			if n == afterWrite && !fired {
				fired = true
				act(s, id)
			}
		}}
	})
	s.dir.SetLimits(1000, 1)
	s.addPeople(6)
	id = s.connect()
	return s, id
}

func TestAPullStopsWritingOnceTheConnectionIsDisconnected(t *testing.T) {
	s, _ := midPull(t, 2, func(s *stack, id string) {
		if err := s.dir.Disconnect(context.Background(), s.ws, s.owner, id); err != nil {
			t.Error(err)
		}
	})
	s.run()
	if got := s.members(s.ws); got != 2 {
		t.Fatalf("%d people were provisioned, want the 2 written before the disconnect", got)
	}
	if st := s.status(s.ws); st.Connection != directory.StateNotSet {
		t.Fatalf("%+v", st)
	}
}

func TestAPullStopsWritingOnceTheConnectionIsReplaced(t *testing.T) {
	s, _ := midPull(t, 2, func(s *stack, id string) {
		if _, err := s.dir.Connect(context.Background(), s.ws, s.owner, credentials(), id); err != nil {
			t.Error(err)
		}
		s.exec(`UPDATE scheduled_jobs SET run_at = '2999-01-01T00:00:00.000Z' WHERE kind = ?`, string(directory.Kind))
	})
	s.run()
	if got := s.members(s.ws); got != 2 {
		t.Fatalf("%d people were provisioned, want the 2 written before the replacement", got)
	}
	if st := s.status(s.ws); st.LastOutcome != nil || st.LastError != nil || st.Created != 0 {
		t.Fatalf("the replaced run recorded its outcome on the new connection: %+v", st)
	}
}

func TestAPullStopsWritingWhenAnotherConnectionHoldsTheRowEvenIfTheJobStillHoldsItsClaim(t *testing.T) {
	s, _ := midPull(t, 2, func(s *stack, _ string) {
		s.exec(`UPDATE directory_connections SET connection_id = 'another-tenant' WHERE workspace_id = ?`, s.ws)
	})
	s.run()
	if got := s.members(s.ws); got != 2 {
		t.Fatalf("%d people were provisioned, want 2", got)
	}
	if st := s.status(s.ws); st.LastOutcome != nil {
		t.Fatalf("the run recorded on a connection it didn't read: %+v", st)
	}
}

func TestAPersonMissingFromTheListingIsOnlyRemovedWhenGoogleSaysTheyAreDeleted(t *testing.T) {
	s := newStack(t)
	s.addPeople(4)
	s.connect()
	s.run()
	if s.members(s.ws) != 4 {
		t.Fatal("the first pull")
	}

	s.fake.Hide("20001")
	s.pull()
	if _, ok := s.memberOf(s.ws, "p1@example.test"); !ok {
		t.Fatal("a person who is not in the listing, without Google saying they are deleted, was removed")
	}
	if st := s.status(s.ws); st.Removed != 0 || st.Skipped != 1 {
		t.Fatalf("%+v", st)
	}

	s.fake.Update("20001", func(u *testgoogle.User) { u.Hidden, u.Deleted = false, true })
	s.pull()
	if _, ok := s.memberOf(s.ws, "p1@example.test"); ok {
		t.Fatal("a person Google lists as deleted stayed")
	}
	if st := s.status(s.ws); st.Removed != 1 {
		t.Fatalf("%+v", st)
	}
}

func TestAViewThatHidesMostPeopleRemovesNobody(t *testing.T) {
	s := newStack(t)
	s.addPeople(10)
	s.connect()
	s.run()
	for i := 1; i <= 8; i++ {
		s.fake.Hide(fmt.Sprintf("2%04d", i))
	}
	s.pull()
	if s.members(s.ws) != 10 {
		t.Fatal("people hidden from a delegated admin's view were removed")
	}
}

func TestAPullThatWouldRemoveTooManyPeopleRemovesNobodyAndSaysSo(t *testing.T) {
	s := newStack(t)
	s.addPeople(10)
	s.connect()
	s.run()

	for i := 1; i <= 4; i++ {
		s.fake.Delete(fmt.Sprintf("2%04d", i))
	}
	s.pull()
	st := s.status(s.ws)
	if st.LastError == nil || *st.LastError != "removals_held" || st.Removed != 0 {
		t.Fatalf("%+v", st)
	}
	if s.members(s.ws) != 10 {
		t.Fatal("a held pull removed people")
	}

	s.fake.Update("20001", func(u *testgoogle.User) { u.Deleted = false })
	s.fake.Update("20002", func(u *testgoogle.User) { u.Deleted = false })
	s.pull()
	if st := s.status(s.ws); st.Removed != 2 || st.LastError != nil || s.members(s.ws) != 8 {
		t.Fatalf("a removal of 2 of 10 was held: %+v", st)
	}
}

func TestARemovalWithinTheShareIsNotHeld(t *testing.T) {
	s := newStack(t)
	s.addPeople(30)
	s.connect()
	s.run()
	for i := 1; i <= 5; i++ {
		s.fake.Delete(fmt.Sprintf("2%04d", i))
	}
	s.pull()
	if st := s.status(s.ws); st.Removed != 5 || st.LastError != nil {
		t.Fatalf("%+v", st)
	}
}

func TestAPersonSCIMProvisionedIsNeverSeenChangedOrRemovedByThePull(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	if _, _, err := s.auth.ProvisionUser(ctx, s.ws, auth.ProvisionInput{
		Issuer: directory.GoogleIssuer, ExternalID: "scim-1", Email: "scim@example.test", Name: "Scim Person", Active: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.auth.ProvisionUser(ctx, s.ws, auth.ProvisionInput{
		Issuer: directory.GoogleIssuer, ExternalID: "scim-2", Email: "scim2@example.test", Name: "Scim Two", Active: true}); err != nil {
		t.Fatal(err)
	}
	s.addPeople(3)
	s.fake.Add(testgoogle.User{ID: "scim-2", Email: "scim2@example.test", Name: "Scim Two", Suspended: true})
	s.connect()
	s.run()
	s.fake.Add(testgoogle.User{ID: "scim-1", Email: "scim@example.test", Name: "Scim Person", Deleted: true})
	s.pull()

	for _, email := range []string{"scim@example.test", "scim2@example.test"} {
		if src, ok := s.memberOf(s.ws, email); !ok || src != "scim" {
			t.Fatalf("%s: %q %v", email, src, ok)
		}
	}
	if n := s.one(`SELECT count(*) FROM scim_users WHERE workspace_id = ? AND source = 'scim' AND deleted_at IS NULL`, s.ws); n != 2 {
		t.Fatalf("the pull changed the rows SCIM made: %d", n)
	}
	if n := s.one(`SELECT count(*) FROM scim_users WHERE workspace_id = ? AND source = 'directory' AND deleted_at IS NULL`, s.ws); n != 3 {
		t.Fatalf("directory rows = %d", n)
	}
	page, err := s.auth.ProvisionedUsers(ctx, s.ws, "", 0, 100)
	if err != nil || page.Total != 2 {
		t.Fatalf("the SCIM routes' listing: %+v %v", page, err)
	}
	for _, u := range page.Users {
		if u.ExternalID != "scim-1" && u.ExternalID != "scim-2" {
			t.Fatalf("a SCIM listing shows a person the pull manages: %+v", u)
		}
	}
	if err := s.auth.RemoveProvisionedUser(ctx, s.ws, s.one(`SELECT user_id FROM scim_users WHERE source = 'directory' LIMIT 1`)); err == nil {
		t.Fatal("a SCIM token removed a person the pull manages")
	}
}

func TestThePullKeepsGoingWhenTheAdminWhoConnectedLeaves(t *testing.T) {
	s := newStack(t)
	second := s.addUser("second-admin@example.test")
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, s.ws, second)
	s.fake.Add(person("31001", "before@example.test"))
	s.connect()
	s.run()

	s.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, s.ws, s.owner)
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND user_id = ?`, string(directory.Kind), s.owner); n != 1 {
		t.Fatal("the schema dropped the pull with its admin")
	}
	s.fake.Add(person("31002", "after@example.test"))
	s.pull()
	if _, ok := s.memberOf(s.ws, "after@example.test"); !ok {
		t.Fatal("the pull stopped when the admin who connected left")
	}
	if st := s.status(s.ws); st.LastOutcome == nil || *st.LastOutcome != "ok" {
		t.Fatalf("%+v", st)
	}
}

func TestTheReconciliationHandsAPullWhoseOwnerIsGoneToAnotherAdmin(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	second := s.addUser("second-admin@example.test")
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, s.ws, second)
	s.connect()
	s.exec(`DELETE FROM scheduled_jobs WHERE kind = ?`, string(directory.Kind))
	s.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, s.ws, s.owner)

	if err := s.dir.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND user_id = ? AND state = 'pending'`, string(directory.Kind), second); n != 1 {
		t.Fatal("the pull wasn't handed to another admin")
	}
	if err := s.dir.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(directory.Kind)); n != 1 {
		t.Fatal("reconciling twice made two jobs")
	}
}

func TestAPullThatFailedForGoodIsArmedAgainButOneWhoseConsentWasRevokedIsNot(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	s.fake.Add(person("32001", "someone@example.test"))
	s.connect()
	s.run()

	s.exec(`UPDATE scheduled_jobs SET state = 'failed', last_error = 'gave up' WHERE kind = ?`, string(directory.Kind))
	if err := s.dir.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state = 'pending'`, string(directory.Kind)); n != 1 {
		t.Fatal("a pull that failed for good stayed failed")
	}

	s.fake.RevokeConsent()
	s.pull()
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state = 'failed'`, string(directory.Kind)); n != 1 {
		t.Fatal("the revoked consent didn't end the pull")
	}
	if err := s.dir.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state = 'pending'`, string(directory.Kind)); n != 0 {
		t.Fatal("a revoked consent was armed again without the admin")
	}
}

func TestAFirstSyncLargerThanOneTryFinishesAcrossTries(t *testing.T) {
	s := newStack(t)
	s.dir.SetLimits(2, 1)
	s.addPeople(5)
	s.connect()

	s.run()
	st := s.status(s.ws)
	if st.LastError == nil || *st.LastError != "incomplete" || st.Created != 2 {
		t.Fatalf("the first try: %+v", st)
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state = 'pending' AND retry_at IS NOT NULL`, string(directory.Kind)); n != 1 {
		t.Fatal("the rest wasn't left to the next try")
	}
	for range 2 {
		s.exec(`UPDATE scheduled_jobs SET retry_at = run_at WHERE kind = ?`, string(directory.Kind))
		s.run()
	}
	if got := s.members(s.ws); got != 5 {
		t.Fatalf("%d people after three tries, want 5", got)
	}
	if st := s.status(s.ws); st.LastError != nil || st.LastOutcome == nil || *st.LastOutcome != "ok" {
		t.Fatalf("the last try: %+v", st)
	}
}

func TestAPullThatRunsPastTheTimeLimitRecordsItInTheStatus(t *testing.T) {
	s := newStackWith(t, schedule.Options{Timeout: 150 * time.Millisecond, Lease: 5 * time.Second}, nil)
	s.addPeople(2)
	s.connect()
	s.fake.Delay(700 * time.Millisecond)
	s.run()
	st := s.status(s.ws)
	if st.LastError == nil || *st.LastError != "timed_out" {
		t.Fatalf("%+v", st)
	}
	if n := s.one(`SELECT count(*) FROM scheduled_jobs WHERE kind = ? AND state = 'pending' AND retry_at IS NOT NULL`, string(directory.Kind)); n != 1 {
		t.Fatal("a timed out try wasn't set to be retried")
	}
}

func TestPeopleSkippedAheadOfANewOneDoNotSpendTheWriteBudget(t *testing.T) {
	s := newStack(t)
	s.dir.SetLimits(2, 1)
	for i := 1; i <= 5; i++ {
		manual := s.addUser(fmt.Sprintf("p%d@example.test", i))
		s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, s.ws, manual)
	}
	s.addPeople(5)
	s.fake.Add(person("29999", "new@example.test"))
	s.connect()

	for range 3 {
		s.exec(`UPDATE scheduled_jobs SET retry_at = run_at WHERE kind = ?`, string(directory.Kind))
		s.run()
		if _, ok := s.memberOf(s.ws, "new@example.test"); ok {
			break
		}
	}
	if _, ok := s.memberOf(s.ws, "new@example.test"); !ok {
		t.Fatalf("the person after more skipped people than one try's budget was never created: %+v", s.status(s.ws))
	}
	if st := s.status(s.ws); st.Created != 1 || st.Skipped != 5 {
		t.Fatalf("%+v", st)
	}
}

func TestADisconnectDuringTheDeletedListingRemovesNobody(t *testing.T) {
	s := newStack(t)
	s.addPeople(6)
	id := s.connect()
	s.run()
	if s.members(s.ws) != 6 {
		t.Fatal("the first pull")
	}
	s.fake.Delete("20001")
	s.fake.Add(person("29001", "late@example.test"))
	s.fake.OnDeletedListing(func() {
		if err := s.dir.Disconnect(context.Background(), s.ws, s.owner, id); err != nil {
			t.Error(err)
		}
	})
	s.pull()
	if _, ok := s.memberOf(s.ws, "p1@example.test"); !ok {
		t.Fatal("a person was removed after the connection ended during the deleted-user listing")
	}
	if got := s.members(s.ws); got != 7 {
		t.Fatalf("%d people left, want the 6 and the one created before the disconnect", got)
	}
}

func TestTheRemovalShareCountsActivePeopleOnly(t *testing.T) {
	s := newStack(t)
	s.addPeople(40)
	s.connect()
	s.run()
	for i := 1; i <= 30; i++ {
		s.fake.Suspend(fmt.Sprintf("2%04d", i))
	}
	s.pull()
	if st := s.status(s.ws); st.Deactivated != 30 {
		t.Fatalf("%+v", st)
	}
	for i := 1; i <= 4; i++ {
		s.fake.Delete(fmt.Sprintf("2%04d", i))
	}
	s.pull()
	st := s.status(s.ws)
	if st.LastError == nil || *st.LastError != "removals_held" || st.Removed != 0 {
		t.Fatalf("deactivated rows diluted the removal share: %+v", st)
	}
}

func TestAPullStopsWritingOnceTheWorkspaceDeletionIsRequested(t *testing.T) {
	s, _ := midPull(t, 2, func(s *stack, _ string) {
		s.exec(`UPDATE workspaces SET is_setup = 0 WHERE id = ?`, s.ws)
		s.exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
			SELECT id, created_at, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces WHERE id = ?`, s.ws)
	})
	s.run()
	if got := s.members(s.ws); got != 2 {
		t.Fatalf("%d people were provisioned, want the 2 written before the request", got)
	}
	if st := s.status(s.ws); st.LastOutcome != nil || st.LastError != nil {
		t.Fatalf("a pull that stopped for the request recorded an outcome: %+v", st)
	}
}
