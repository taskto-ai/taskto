package apps

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/datasource"
	"taskto.ai/taskto/internal/hostmetrics"
)

type hostWorld struct {
	*world
	reads  int
	onRead func()
}

func newHostWorld(t *testing.T) *hostWorld {
	t.Helper()
	x := &hostWorld{world: newWorld(t)}
	snap := hostmetrics.Snapshot{
		Latest:    hostmetrics.Sample{MemUsedBytes: 4 << 30, MemTotalBytes: 16 << 30, Load1: 0.5, HasCPU: true, CPUPercent: 12.5},
		HasLatest: true,
		Disk:      hostmetrics.Disk{UsedBytes: 30 << 30, TotalBytes: 120 << 30}, HasDisk: true,
	}
	x.e.s.WithPlatform(Platform{Sources: datasource.Sources{}.WithHost(func(context.Context) (hostmetrics.Snapshot, error) {
		x.reads++
		if hook := x.onRead; hook != nil {
			x.onRead = nil
			hook()
		}
		return snap, nil
	}, auth.OperatorCheck(x.e.db))})
	return x
}

func hostDefinition(t *testing.T) Definition {
	t.Helper()
	d := example(t)
	d.DataSources = map[string]DataSourceSlot{"monitor": {Kind: "host_metrics", Read: []string{"cpu_percent", "memory_percent", "disk_percent"}}}
	return d
}

func (x *hostWorld) create(u *user, s access.Space) App {
	x.e.t.Helper()
	rec := u.do(http.MethodPost, appsPath(s, ""), map[string]any{"name": "Monitor", "definition": hostDefinition(x.e.t)})
	expect(x.e.t, rec, http.StatusCreated)
	return decode[App](x.e.t, rec)
}

func (x *hostWorld) request(u *user, s access.Space, a App) DataSourceApproval {
	x.e.t.Helper()
	rec := u.do(http.MethodGet, appPath(s, a.ID, "/data-sources"), nil)
	expect(x.e.t, rec, http.StatusOK)
	hash := decode[DataSourceStatus](x.e.t, rec).Slots[0].ContractHash
	rec = u.do(http.MethodPost, appPath(s, a.ID, "/data-sources/monitor/request"), map[string]any{"contract_hash": hash})
	expect(x.e.t, rec, http.StatusOK)
	return decode[DataSourceApproval](x.e.t, rec)
}

func (x *hostWorld) decide(u *user, workspace, approval int64, verb string) *httptest.ResponseRecorder {
	x.e.t.Helper()
	return u.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/data-source-approvals/%d/%s", workspace, approval, verb), map[string]any{})
}

func (x *hostWorld) publish(u *user, s access.Space, a App) {
	x.e.t.Helper()
	cur := decode[App](x.e.t, u.do(http.MethodGet, appPath(s, a.ID, ""), nil))
	expect(x.e.t, u.do(http.MethodPost, appPath(s, a.ID, "/publish"), map[string]any{"version": cur.Version, "acknowledge": []SchemaChange{}}), http.StatusOK)
}

func (x *hostWorld) values(u *user, s access.Space, a App, route string) map[string]any {
	x.e.t.Helper()
	rec := u.do(http.MethodGet, appPath(s, a.ID, route), nil)
	expect(x.e.t, rec, http.StatusOK)
	slot, ok := sourcesOf(x.e.t, decode[[]map[string]any](x.e.t, rec))["monitor"].(map[string]any)
	if !ok {
		x.e.t.Fatalf("no monitor slot in %s", rec.Body)
	}
	return slot
}

func (x *hostWorld) count(query string, args ...any) (n int) {
	x.e.t.Helper()
	if err := x.e.db.QueryRow(query, args...).Scan(&n); err != nil {
		x.e.t.Fatal(err)
	}
	return n
}

func (x *hostWorld) approvedAndPublished() App {
	x.e.t.Helper()
	app := x.create(x.alice, x.shared)
	expect(x.e.t, x.decide(x.owner, x.ws, x.request(x.alice, x.shared, app).ID, "approve"), http.StatusOK)
	x.publish(x.alice, x.shared, app)
	return app
}

func TestAWorkspaceAdminWhoIsNotTheOperatorCannotApproveTheServerMonitor(t *testing.T) {
	x := newHostWorld(t)
	app := x.create(x.stranger, x.otherShared)
	req := x.request(x.stranger, x.otherShared, app)
	approvals := func() int {
		return x.count(`SELECT count(*) FROM audit_events WHERE action = 'app_data_source_approved'`)
	}

	expectCode(t, x.decide(x.stranger, x.other, req.ID, "approve"), http.StatusForbidden, "operator_only")
	if got := x.count(`SELECT count(*) FROM app_data_source_approvals WHERE id = ? AND status = 'requested'`, req.ID); got != 1 {
		t.Fatalf("a refused approval changed the request")
	}
	if approvals() != 0 {
		t.Fatal("a refused approval was audited as an approval")
	}
	if rec := x.decide(x.owner, x.other, req.ID, "approve"); rec.Code == http.StatusOK {
		t.Fatal("the operator approved a request of a workspace they are no admin of")
	}

	if _, err := x.e.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, x.other, x.owner.id); err != nil {
		t.Fatal(err)
	}
	expect(t, x.decide(x.owner, x.other, req.ID, "approve"), http.StatusOK)
	if approvals() != 1 {
		t.Fatalf("the operator's approval was audited %d times", approvals())
	}

	expect(t, x.decide(x.stranger, x.other, req.ID, "revoke"), http.StatusOK)
	second := x.request(x.stranger, x.otherShared, app)
	expect(t, x.decide(x.stranger, x.other, second.ID, "reject"), http.StatusOK)
}

func TestAnAdminWhoIsNotTheOperatorDoesNotSeeTheServerMonitorEvenInAnAppTheOperatorApproved(t *testing.T) {
	x := newHostWorld(t)
	app := x.create(x.stranger, x.otherShared)
	req := x.request(x.stranger, x.otherShared, app)
	if _, err := x.e.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, x.other, x.owner.id); err != nil {
		t.Fatal(err)
	}
	x.e.addMember(x.stranger, x.otherShared, x.owner, access.RoleViewer)
	expect(t, x.decide(x.owner, x.other, req.ID, "approve"), http.StatusOK)
	x.publish(x.stranger, x.otherShared, app)

	for _, route := range []string{"/surface", "/data-sources/values"} {
		if slot := x.values(x.stranger, x.otherShared, app, route); slot[UnavailableKey] != true || slot["cpu_percent"] != nil {
			t.Errorf("%s: an admin of the workspace who is not the operator got %v", route, slot)
		}
	}
	if x.reads != 0 {
		t.Fatalf("the host was read %d times for someone who may not see it", x.reads)
	}
	if slot := x.values(x.owner, x.otherShared, app, "/surface"); slot["cpu_percent"] != 12.5 {
		t.Fatalf("the operator got %v", slot)
	}
}

func TestOnlyTheOperatorSeesTheServerMonitorInASharedApp(t *testing.T) {
	x := newHostWorld(t)
	app := x.approvedAndPublished()
	for _, route := range []string{"/surface", "/data-sources/values"} {
		slot := x.values(x.owner, x.shared, app, route)
		if slot["cpu_percent"] != 12.5 || slot["memory_percent"] != 25.0 || slot["disk_percent"] != 25.0 || slot[UnavailableKey] != nil {
			t.Errorf("%s: the operator got %v", route, slot)
		}
	}
	reads := x.reads
	for name, u := range map[string]*user{"an editor": x.alice, "a viewer": x.bob} {
		for _, route := range []string{"/surface", "/data-sources/values"} {
			slot := x.values(u, x.shared, app, route)
			if slot[UnavailableKey] != true || len(slot) != 1 {
				t.Errorf("%s, %s: got %v", name, route, slot)
			}
		}
	}
	if x.reads != reads {
		t.Fatalf("the host was read %d times for people who may not see it", x.reads-reads)
	}
	rec := x.mallory.do(http.MethodGet, appPath(x.shared, app.ID, "/data-sources/values"), nil)
	expect(t, rec, http.StatusNotFound)
}

func TestARevokedServerMonitorShowsNothingToTheOperatorEither(t *testing.T) {
	x := newHostWorld(t)
	app := x.approvedAndPublished()
	if slot := x.values(x.owner, x.shared, app, "/surface"); slot["cpu_percent"] != 12.5 {
		t.Fatalf("before the revocation: %v", slot)
	}
	var id int64
	if err := x.e.db.QueryRow(`SELECT id FROM app_data_source_approvals WHERE app_id = ?`, app.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	expect(t, x.decide(x.owner, x.ws, id, "revoke"), http.StatusOK)
	if slot := x.values(x.owner, x.shared, app, "/surface"); slot[UnavailableKey] != true || slot["cpu_percent"] != nil {
		t.Fatalf("after the revocation: %v", slot)
	}
}

func TestSomeoneWhoStopsBeingTheOperatorDuringAReadGetsNoValues(t *testing.T) {
	x := newHostWorld(t)
	app := x.approvedAndPublished()
	x.onRead = func() {
		if _, err := x.e.db.Exec(`UPDATE memberships SET role = 'member' WHERE user_id = ? AND workspace_id = ?`, x.owner.id, x.ws); err != nil {
			t.Error(err)
		}
	}
	if slot := x.values(x.owner, x.shared, app, "/surface"); slot[UnavailableKey] != true || slot["cpu_percent"] != nil {
		t.Fatalf("values were released to someone demoted while the host was read: %v", slot)
	}
	if slot := x.values(x.owner, x.shared, app, "/data-sources/values"); slot[UnavailableKey] != true {
		t.Fatalf("a demoted operator still reads: %v", slot)
	}
}

func (x *hostWorld) asToken(secret string, method, path string, body any) *httptest.ResponseRecorder {
	x.e.t.Helper()
	bare := &user{e: x.e}
	return bare.doWith(map[string]string{"Authorization": "Bearer " + secret}, method, path, body)
}

func (x *hostWorld) mintToken(u *user) string {
	x.e.t.Helper()
	rec := u.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", x.ws), map[string]any{"name": "monitor"})
	expect(x.e.t, rec, http.StatusCreated)
	return decode[struct{ Token string }](x.e.t, rec).Token
}

func TestAnAccessTokenOfTheOperatorNeverReceivesHostMetricsAndNeverTouchesTheSampler(t *testing.T) {
	x := newHostWorld(t)
	app := x.approvedAndPublished()
	secret := x.mintToken(x.owner)
	if slot := x.values(x.owner, x.shared, app, "/surface"); slot["cpu_percent"] != 12.5 {
		t.Fatalf("the operator's session got %v", slot)
	}
	reads := x.reads

	slotOf := func(rec *httptest.ResponseRecorder) map[string]any {
		t.Helper()
		expect(t, rec, http.StatusOK)
		slot, ok := sourcesOf(t, decode[[]map[string]any](t, rec))["monitor"].(map[string]any)
		if !ok {
			t.Fatalf("no monitor slot in %s", rec.Body)
		}
		return slot
	}
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"surface": x.asToken(secret, http.MethodGet, appPath(x.shared, app.ID, "/surface"), nil),
		"values":  x.asToken(secret, http.MethodGet, appPath(x.shared, app.ID, "/data-sources/values"), nil),
		"action": x.asToken(secret, http.MethodPost, appPath(x.shared, app.ID, "/actions"),
			action(app, "add_expense", map[string]any{"description": "Lunch", "amount": "12.25"})),
	} {
		slot := slotOf(rec)
		if slot[UnavailableKey] != true || len(slot) != 1 || strings.Contains(rec.Body.String(), "cpu_percent\":12") {
			t.Errorf("%s: a token got %v", name, slot)
		}
	}
	if x.reads != reads {
		t.Fatalf("the sampler was read %d times for access tokens", x.reads-reads)
	}
}

func TestSomeoneDemotedJustBeforeTheFinalSnapshotGetsNoValues(t *testing.T) {
	for _, route := range []string{"/surface", "/data-sources/values"} {
		t.Run(route, func(t *testing.T) {
			x := newHostWorld(t)
			app := x.approvedAndPublished()
			x.onRead = func() {
				x.e.dbHooks.BeforeBegin(func() {
					x.e.dbHooks.BeforeBegin(nil)
					if _, err := x.e.db.Exec(`UPDATE memberships SET role = 'member' WHERE user_id = ? AND workspace_id = ?`, x.owner.id, x.ws); err != nil {
						t.Error(err)
					}
				})
			}
			if slot := x.values(x.owner, x.shared, app, route); slot[UnavailableKey] != true || slot["cpu_percent"] != nil {
				t.Fatalf("values were released to someone demoted before the final snapshot: %v", slot)
			}
		})
	}
}
