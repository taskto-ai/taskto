package nodes

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/auth"
)

const owner = "192.0.2.1:1"

func (f *fixture) granted(workspaces ...int64) PairedNode {
	f.t.Helper()
	n := f.pair(1, "192.0.2.2:1")
	body := fmt.Sprintf(`{"password":%q,"workspaces":%s}`, testPassword, ids(workspaces))
	if w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), body, 1, owner); w.Code != 204 {
		f.t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	return n
}

func ids(workspaces []int64) string {
	parts := make([]string, len(workspaces))
	for i, ws := range workspaces {
		parts[i] = fmt.Sprint(ws)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func (f *fixture) put(user int, node int64, body string, headers ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.request("PUT", fmt.Sprintf("/api/me/nodes/%d/workspaces", node), body, user, owner, headers...)
}

func (f *fixture) withPassword(workspaces ...int64) string {
	return fmt.Sprintf(`{"workspaces":%s,"password":%q}`, ids(workspaces), testPassword)
}

func (f *fixture) changeRows() int {
	f.t.Helper()
	return f.count(`SELECT count(*) FROM audit_events WHERE action='node_workspaces_changed'`)
}

func (f *fixture) unchanged(node int64, want []int64, rows int) {
	f.t.Helper()
	if got := grants(f.t, f.s.db, node); !slices.Equal(got, want) {
		f.t.Fatalf("grants %v, want %v", got, want)
	}
	if got := f.changeRows(); got != rows {
		f.t.Fatalf("%d change rows, want %d", got, rows)
	}
}

func (f *fixture) twoFactor() []string {
	f.t.Helper()
	sealed, err := f.s.key.Seal([]byte("12345678901234567890"), []byte("taskto auth totp v1 user 1"))
	if err != nil {
		f.t.Fatal(err)
	}
	mustExec(f.t, f.s.db, `INSERT INTO user_totp(user_id,secret,enabled_at) VALUES(1,?,'2026-01-01T00:00:00Z')`, sealed)
	codes := []string{"abcd-efgh-jkmn", "pqrs-tvwx-yz01", "2345-6789-abcd"}
	for _, code := range codes {
		raw := strings.ReplaceAll(code, "-", "")
		mac := hex.EncodeToString(f.s.key.MAC("auth recovery code v1", []byte("1:"+raw)))
		mustExec(f.t, f.s.db, `INSERT INTO user_recovery_codes(user_id,code_hash,created_at) VALUES(1,?,'2026-01-01T00:00:00Z')`, mac)
	}
	return codes
}

func (f *fixture) usedCodes() int {
	f.t.Helper()
	return f.count(`SELECT count(*) FROM user_recovery_codes WHERE used_at IS NOT NULL`)
}

func codeOf(w *httptest.ResponseRecorder) string {
	for _, c := range []string{"current_password_required", "wrong_password", "wrong_two_factor_code", "reauth_unavailable", "too_many_passwords", "too_many_two_factor_codes", "token_refused", "not_found", "invalid_json"} {
		if strings.Contains(w.Body.String(), `"`+c+`"`) {
			return c
		}
	}
	return w.Body.String()
}

func TestAddingAWorkspaceNeedsThePasswordAndChangesNothingWithoutIt(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1, 3)
	rows := f.changeRows()
	for name, c := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"no password":              {`{"workspaces":[1,2,3]}`, 400, "current_password_required"},
		"empty password":           {`{"workspaces":[1,2,3],"password":""}`, 400, "current_password_required"},
		"wrong password":           {`{"workspaces":[1,2,3],"password":"wrong"}`, 403, "wrong_password"},
		"mixed, wrong password":    {`{"workspaces":[2],"password":"wrong"}`, 403, "wrong_password"},
		"only a code, no password": {`{"workspaces":[1,2,3],"code":"abcd-efgh-jkmn"}`, 400, "current_password_required"},
	} {
		w := f.put(1, n.NodeID, c.body)
		if w.Code != c.status || codeOf(w) != c.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		f.unchanged(n.NodeID, []int64{1, 3}, rows)
	}
	if w := f.put(1, n.NodeID, f.withPassword(1, 2, 3)); w.Code != 204 {
		t.Fatalf("right password: %d %s", w.Code, w.Body)
	}
	if got := grants(t, f.s.db, n.NodeID); !slices.Equal(got, []int64{1, 2, 3}) || f.changeRows() != rows+1 {
		t.Fatalf("grants %v, %d change rows", got, f.changeRows())
	}
	if w := f.put(1, n.NodeID, f.withPassword(2)); w.Code != 204 {
		t.Fatalf("mixed with the password: %d %s", w.Code, w.Body)
	}
	f.unchanged(n.NodeID, []int64{2}, rows+3)
}

func TestAMixedChangeWithAWrongPasswordKeepsTheRemovalToo(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1, 3)
	rows := f.changeRows()
	if w := f.put(1, n.NodeID, `{"workspaces":[2],"password":"wrong"}`); w.Code != 403 {
		t.Fatalf("%d", w.Code)
	}
	f.unchanged(n.NodeID, []int64{1, 3}, rows)
}

func TestRemovingOrKeepingTheSameSetNeedsNoPasswordAndChargesNoBudget(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1, 3)
	f.twoFactor()
	rows := f.changeRows()
	for range 12 {
		if w := f.put(1, n.NodeID, `{"workspaces":[1,3],"password":"wrong","code":"nope"}`); w.Code != 204 {
			t.Fatalf("the same set: %d %s", w.Code, w.Body)
		}
	}
	f.unchanged(n.NodeID, []int64{1, 3}, rows)
	if w := f.put(1, n.NodeID, `{"workspaces":[1]}`); w.Code != 204 {
		t.Fatalf("a removal: %d %s", w.Code, w.Body)
	}
	f.unchanged(n.NodeID, []int64{1}, rows+1)
	if f.usedCodes() != 0 {
		t.Fatal("a removal used up a second-step code")
	}
	if w := f.put(1, n.NodeID, `{"workspaces":[]}`); w.Code != 204 {
		t.Fatalf("clear: %d %s", w.Code, w.Body)
	}
	f.unchanged(n.NodeID, []int64{}, rows+2)
	for range 12 {
		if w := f.put(1, n.NodeID, `{"workspaces":[],"password":"wrong"}`); w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
	if w := f.put(1, n.NodeID, `{"workspaces":[1],"password":"wrong"}`); w.Code != 403 {
		t.Fatalf("an addition after the removals still asks for the password: %d", w.Code)
	}
}

func TestAddingWithTwoFactorOnNeedsAnUnusedCodeEachTime(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	codes := f.twoFactor()
	rows := f.changeRows()
	body := func(code string, ws ...int64) string {
		return fmt.Sprintf(`{"workspaces":%s,"password":%q,"code":%q}`, ids(ws), testPassword, code)
	}
	for _, code := range []string{"", "0000-0000-0000", "123456"} {
		w := f.put(1, n.NodeID, body(code, 1, 2))
		if w.Code != 403 || codeOf(w) != "wrong_two_factor_code" {
			t.Errorf("%q: %d %s", code, w.Code, w.Body)
		}
	}
	f.unchanged(n.NodeID, []int64{1}, rows)
	if f.usedCodes() != 0 {
		t.Fatal("a wrong code was spent")
	}
	if w := f.put(1, n.NodeID, body(codes[0], 1, 2)); w.Code != 204 {
		t.Fatalf("a right code: %d %s", w.Code, w.Body)
	}
	if f.usedCodes() != 1 {
		t.Fatal("the code was not used")
	}
	if w := f.put(1, n.NodeID, body(codes[0], 1, 2, 3)); w.Code != 403 {
		t.Fatalf("the same code twice: %d", w.Code)
	}
	f.unchanged(n.NodeID, []int64{1, 2}, rows+1)
	if w := f.put(1, n.NodeID, `{"workspaces":[1]}`); w.Code != 204 {
		t.Fatalf("removing needs no code: %d", w.Code)
	}
	if f.usedCodes() != 1 {
		t.Fatal("a removal used a code")
	}
}

func TestALateRefusalAfterAValidCodeRollsTheCodeBack(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	codes := f.twoFactor()
	rows := f.changeRows()
	body := fmt.Sprintf(`{"workspaces":[1,2],"password":%q,"code":%q}`, testPassword, codes[0])
	mustExec(t, f.s.db, `CREATE TRIGGER fail_audit BEFORE INSERT ON audit_events WHEN NEW.workspace_id=2 BEGIN SELECT RAISE(ABORT,'refused'); END`)
	if w := f.put(1, n.NodeID, body); w.Code != 500 {
		t.Fatalf("an audit failure: %d %s", w.Code, w.Body)
	}
	f.unchanged(n.NodeID, []int64{1}, rows)
	if f.usedCodes() != 0 {
		t.Fatal("the code stayed used after the change rolled back")
	}
	mustExec(t, f.s.db, `DROP TRIGGER fail_audit`)
	if w := f.put(1, n.NodeID, body); w.Code != 204 {
		t.Fatalf("the same code again: %d %s", w.Code, w.Body)
	}
}

func TestAWorkspaceTheCallerIsNotInIsRefusedAfterAValidPasswordAndChangesNothing(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1, 3)
	rows := f.changeRows()
	for _, ws := range [][]int64{{1, 3, 4}, {2, 4}, {1, 3, 2, 2}, {0}, {-1}} {
		if w := f.put(1, n.NodeID, f.withPassword(ws...)); w.Code != 404 {
			t.Errorf("%v: %d %s", ws, w.Code, w.Body)
		}
		f.unchanged(n.NodeID, []int64{1, 3}, rows)
	}
}

func TestAnotherPersonsOrAbsentOrPendingOrRemovedNodeIsNotFoundBeforeAnyCredential(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	pending := f.pair(1, "192.0.2.3:1")
	gone := f.granted(1)
	if w := f.request("DELETE", fmt.Sprintf("/api/me/nodes/%d", gone.NodeID), "", 1, owner); w.Code != 204 {
		t.Fatal(w.Code)
	}
	bodies := []string{`{}`, `[`, `{"workspaces":[2]}`, f.withPassword(2), `{"workspaces":[2],"password":"wrong"}`}
	for _, c := range []struct {
		user int
		node int64
	}{{2, n.NodeID}, {2, n.NodeID + 1000}, {1, n.NodeID + 1000}, {1, gone.NodeID}} {
		for _, body := range bodies {
			for range 12 {
				if w := f.put(c.user, c.node, body); w.Code != 404 {
					t.Fatalf("user %d node %d %s: %d", c.user, c.node, body, w.Code)
				}
			}
		}
	}
	for range 12 {
		if w := f.put(1, pending.NodeID, `{"workspaces":[1],"password":"wrong"}`); w.Code != 404 {
			t.Fatalf("a pending node: %d", w.Code)
		}
	}
	if w := f.request("POST", "/api/me/nodes/pairing", pairBody, 2, owner); w.Code != 201 {
		t.Fatalf("the other person's budget was spent: %d", w.Code)
	}
	if w := f.put(1, n.NodeID, f.withPassword(1, 2)); w.Code != 204 {
		t.Fatalf("the owner's budget was spent: %d %s", w.Code, w.Body)
	}
	if got := grants(t, f.s.db, n.NodeID); !slices.Equal(got, []int64{1, 2}) {
		t.Fatal(got)
	}
	if len(grants(t, f.s.db, pending.NodeID)) != 0 || len(grants(t, f.s.db, gone.NodeID)) != 0 {
		t.Fatal("a refused node was granted")
	}
}

func TestAnAccessTokenCannotWidenAComputer(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	rows := f.changeRows()
	token := "Bearer " + auth.AccessTokenPrefix + "x"
	for _, body := range []string{f.withPassword(1, 2), `{"workspaces":[]}`} {
		w := f.put(1, n.NodeID, body, "Authorization", token)
		if w.Code != 403 || codeOf(w) != "token_refused" {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	f.unchanged(n.NodeID, []int64{1}, rows)
}

func TestAnAccountWithNoPasswordCannotAddButCanStillRemove(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1, 3)
	rows := f.changeRows()
	mustExec(t, f.s.db, `UPDATE users SET password_hash='' WHERE id=1`)
	for _, body := range []string{`{"workspaces":[1,2,3]}`, f.withPassword(1, 2, 3)} {
		if w := f.put(1, n.NodeID, body); w.Code != 403 || codeOf(w) != "reauth_unavailable" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	f.unchanged(n.NodeID, []int64{1, 3}, rows)
	if w := f.put(1, n.NodeID, `{"workspaces":[1]}`); w.Code != 204 {
		t.Fatalf("a removal: %d %s", w.Code, w.Body)
	}
}

func TestTheLongestPasswordFitsAndAnOversizedBodyChangesNothing(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	rows := f.changeRows()
	long := `{"workspaces":[1,2],"password":"` + strings.Repeat(`\u0001`, 1024) + `"}`
	if len(long) < 4097 {
		t.Fatal(len(long))
	}
	if w := f.put(1, n.NodeID, long); w.Code != 403 || codeOf(w) != "wrong_password" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	over := `{"workspaces":[1,2]}` + strings.Repeat(" ", 16<<10)
	if w := f.put(1, n.NodeID, over); w.Code != 400 {
		t.Fatalf("%d", w.Code)
	}
	f.unchanged(n.NodeID, []int64{1}, rows)
}

func TestAddingSharesThePasswordBucketsWithCreatingAndConfirming(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	pending := f.pair(1, "192.0.2.3:1")
	rows := f.changeRows()
	for range 5 {
		if w := f.request("POST", "/api/me/nodes/pairing", `{"password":"wrong"}`, 1, owner); w.Code != 403 {
			t.Fatalf("create: %d", w.Code)
		}
	}
	for range 5 {
		if w := f.put(1, n.NodeID, `{"workspaces":[1,2],"password":"wrong"}`); w.Code != 403 {
			t.Fatalf("put: %d", w.Code)
		}
	}
	w := f.put(1, n.NodeID, `{"workspaces":[1,2],"password":"wrong"}`)
	if w.Code != 429 || codeOf(w) != "too_many_passwords" || w.Header().Get("Retry-After") == "" {
		t.Fatalf("the eleventh wrong password: %d %s %v", w.Code, w.Body, w.Header())
	}
	if w := f.put(1, n.NodeID, f.withPassword(1, 2)); w.Code != 429 {
		t.Fatalf("a right password with the bucket full: %d", w.Code)
	}
	confirm := fmt.Sprintf(`{"password":%q,"workspaces":[1]}`, testPassword)
	if w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", pending.NodeID), confirm, 1, owner); w.Code != 429 || codeOf(w) != "too_many_passwords" {
		t.Fatalf("confirming with the bucket filled by creating and adding: %d %s", w.Code, w.Body)
	}
	f.unchanged(n.NodeID, []int64{1}, rows)
}

func TestARemovalBetweenTheOwnershipAndGrantReadsSpendsNoPasswordBudget(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	rows := f.changeRows()
	base := New(f.s.db, f.s.key)
	base.now = f.s.now
	var path string
	if err := base.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	f.s.db = hooked(t, path, onceOnGrantRead(func() {
		if err := base.Revoke(context.Background(), 1, n.NodeID); err != nil {
			t.Error(err)
		}
	}))
	if w := f.put(1, n.NodeID, `{"workspaces":[1,2],"password":"wrong"}`); w.Code != 404 {
		t.Fatalf("an addition to a computer removed mid-request: %d %s", w.Code, w.Body)
	}
	for i := range 10 {
		if w := f.request("POST", "/api/me/nodes/pairing", `{"password":"wrong"}`, 1, owner); w.Code != 403 {
			t.Fatalf("wrong password %d after the removed computer: %d %s", i+1, w.Code, w.Body)
		}
	}
	if got := f.count(`SELECT count(*) FROM node_workspaces WHERE node_id=?`, n.NodeID); got != 0 {
		t.Fatalf("%d grants left", got)
	}
	if got := f.changeRows(); got < rows {
		t.Fatal(got)
	}
}

func TestTheWriteChecksAgainThatNothingIsAddedWhenThePasswordWasNotAsked(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1, 3)
	rows := f.changeRows()
	mustExec(t, f.s.db, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=3`, n.NodeID)
	err := f.s.write(t.Context(), func(tx *sql.Tx) error {
		return discardLost(f.s.setWorkspacesIn(t.Context(), tx, 1, n.NodeID, []int64{1, 3}, false))
	})
	if !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("want a refusal asking for the password, got %v", err)
	}
	f.unchanged(n.NodeID, []int64{1}, rows)
	err = f.s.write(t.Context(), func(tx *sql.Tx) error {
		return discardLost(f.s.setWorkspacesIn(t.Context(), tx, 1, n.NodeID, []int64{}, false))
	})
	if err != nil {
		t.Fatalf("a removal: %v", err)
	}
	w := httptest.NewRecorder()
	nodeFail(w, ErrReauthRequired)
	if w.Code != 400 || codeOf(w) != "current_password_required" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestRemovingStillWorksWithEveryBudgetFullAndASpentCodeIsHarmlessOnASameSetRequest(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1, 3)
	codes := f.twoFactor()
	for range 10 {
		if w := f.put(1, n.NodeID, `{"workspaces":[1,2,3],"password":"wrong"}`); w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
	if w := f.put(1, n.NodeID, f.withPassword(1, 2, 3)); w.Code != 429 {
		t.Fatalf("the bucket should be full: %d", w.Code)
	}
	rows := f.changeRows()
	spent := fmt.Sprintf(`{"workspaces":[1,3],"password":%q,"code":%q}`, testPassword, codes[0])
	for range 2 {
		if w := f.put(1, n.NodeID, spent); w.Code != 204 {
			t.Fatalf("the same set with a code: %d %s", w.Code, w.Body)
		}
	}
	if f.usedCodes() != 0 {
		t.Fatal("a request that adds nothing used a code")
	}
	if w := f.put(1, n.NodeID, `{"workspaces":[3]}`); w.Code != 204 {
		t.Fatalf("a removal with the bucket full: %d %s", w.Code, w.Body)
	}
	f.unchanged(n.NodeID, []int64{3}, rows+1)
}

func TestAConfirmedComputerWithNoWorkspaceCanBeGivenOneWithThePassword(t *testing.T) {
	f := newFixture(t)
	n := f.granted()
	rows := f.changeRows()
	if w := f.put(1, n.NodeID, `{"workspaces":[1],"password":"wrong"}`); w.Code != 403 {
		t.Fatalf("%d", w.Code)
	}
	f.unchanged(n.NodeID, []int64{}, rows)
	if w := f.put(1, n.NodeID, f.withPassword(1)); w.Code != 204 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	f.unchanged(n.NodeID, []int64{1}, rows+1)
}

func TestAComputerOfAStaleIdentityIsNotFoundBeforeAnyPasswordIsChecked(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	mustExec(t, f.s.db, `UPDATE nodes SET identity='stale' WHERE id=?`, n.NodeID)
	for range 12 {
		if w := f.put(1, n.NodeID, `{"workspaces":[1,2],"password":"wrong"}`); w.Code != 404 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
}

func TestADuplicateIsRefusedBeforeAnyPasswordIsChecked(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	rows := f.changeRows()
	for range 12 {
		if w := f.put(1, n.NodeID, `{"workspaces":[1,2,2],"password":"wrong"}`); w.Code != 404 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if w := f.put(1, n.NodeID, f.withPassword(1, 2)); w.Code != 204 {
		t.Fatalf("a duplicate spent the password budget: %d", w.Code)
	}
	if w := f.put(1, n.NodeID, `{"workspaces":[]}`); w.Code != 204 {
		t.Fatal(w.Code)
	}
	f.unchanged(n.NodeID, []int64{}, rows+3)
}

func TestAMixedReplacementCommitsOneAuditRowPerChangeAndARefusedOneKeepsTheCode(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1, 3)
	codes := f.twoFactor()
	base := len(changes(t, f.s.db))
	body := func(ws ...int64) string {
		return fmt.Sprintf(`{"workspaces":%s,"password":%q,"code":%q}`, ids(ws), testPassword, codes[0])
	}
	if w := f.put(1, n.NodeID, body(2, 4)); w.Code != 404 {
		t.Fatalf("a workspace the caller is not in, with an addition and a removal: %d %s", w.Code, w.Body)
	}
	if got := grants(t, f.s.db, n.NodeID); !slices.Equal(got, []int64{1, 3}) || len(changes(t, f.s.db)) != base || f.usedCodes() != 0 {
		t.Fatalf("a refusal left something: %v %v %d", got, changes(t, f.s.db)[base:], f.usedCodes())
	}
	if w := f.put(1, n.NodeID, body(2)); w.Code != 204 {
		t.Fatalf("the code could not be used again: %d %s", w.Code, w.Body)
	}
	if got := changes(t, f.s.db)[base:]; !slices.Equal(got, []string{"1:0", "3:0", "2:1"}) {
		t.Fatalf("audit %v", got)
	}
}

func TestAConfirmedComputerCannotBeGivenWorkspacesByConfirmingAgain(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	rows := f.changeRows()
	body := `{"password":"` + testPassword + `","workspaces":[1,2]}`
	if w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), body, 1, owner); w.Code != 404 {
		t.Fatalf("%d", w.Code)
	}
	f.unchanged(n.NodeID, []int64{1}, rows)
}

func racingFixture(t *testing.T, concurrently func(f *fixture, node *PairedNode)) (*fixture, *PairedNode) {
	t.Helper()
	var f *fixture
	node := &PairedNode{}
	f = newFixtureHooked(t, afterTheGrantReadBeforeTheWrite(func() { concurrently(f, node) }))
	return f, node
}

func (f *fixture) grantRaw(node int64, workspace int64) {
	f.t.Helper()
	mustExec(f.t, f.raw, `INSERT INTO node_workspaces(node_id,workspace_id,user_id) VALUES(?,?,1)`, node, workspace)
}

func TestARequestWhoseAdditionAnotherTabAlreadyMadeSpendsNoCodeAndWritesNothing(t *testing.T) {
	f, node := racingFixture(t, func(f *fixture, n *PairedNode) { f.grantRaw(n.NodeID, 3) })
	*node = f.granted(1)
	f.twoFactor()
	rows := f.changeRows()
	w := f.put(1, node.NodeID, f.withPassword(1, 3))
	if w.Code != 204 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	f.unchanged(node.NodeID, []int64{1, 3}, rows)
	if f.usedCodes() != 0 {
		t.Fatal("a code was spent on a change that added nothing")
	}
}

func TestARemovalAskedWithAnAdditionAnotherTabMadeIsStillApplied(t *testing.T) {
	f, node := racingFixture(t, func(f *fixture, n *PairedNode) { f.grantRaw(n.NodeID, 3) })
	*node = f.granted(1)
	f.twoFactor()
	rows := f.changeRows()
	w := f.put(1, node.NodeID, f.withPassword(3))
	if w.Code != 204 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	f.unchanged(node.NodeID, []int64{3}, rows+1)
	if f.usedCodes() != 0 {
		t.Fatal("a code was spent on a change that added nothing")
	}
}

func TestAComputerRemovedWhileThePasswordIsCheckedIsNotFoundAndNothingIsWritten(t *testing.T) {
	f, node := racingFixture(t, func(f *fixture, n *PairedNode) {
		if err := New(f.raw, f.s.key).Revoke(context.Background(), 1, n.NodeID); err != nil {
			t.Error(err)
		}
	})
	*node = f.granted(1)
	f.twoFactor()
	w := f.put(1, node.NodeID, f.withPassword(1, 3))
	if w.Code != 404 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := f.count(`SELECT count(*) FROM node_workspaces WHERE node_id=?`, node.NodeID); got != 0 {
		t.Fatalf("%d grants", got)
	}
	if f.usedCodes() != 0 {
		t.Fatal("a code was spent")
	}
}
