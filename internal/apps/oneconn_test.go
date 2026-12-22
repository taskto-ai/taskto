package apps

import (
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestAnAppsLifeRunsOnAPoolOfOneConnection(t *testing.T) {
	f := newFX(t)
	dbtest.OnOneConnection(t, f.e.db, func() {
		f.app = f.publishApp(f.alice, f.inspections())
		f.mustSubmit(f.alice, "op-one-0001", "East gate", "fail")
		f.work()
		if cards := f.cards(); len(cards) != 1 || cards[0].Column != "todo" {
			t.Errorf("cards = %+v", cards)
			return
		}
		resolve := action(f.app, "resolve", map[string]any{"id": f.next, "state": "resolved"})
		resolve.Operation = "op-one-0002"
		expect(t, f.alice.do(http.MethodPost, appPath(f.shared, f.app.ID, "/actions"), resolve), http.StatusOK)
		f.work()
		if cards := f.cards(); len(cards) != 1 || cards[0].Column != "done" {
			t.Errorf("cards after resolving = %+v", cards)
			return
		}
		if l := f.effects(f.alice, ""); l.Active != 0 || l.Failed != 0 {
			t.Errorf("effects = %+v", l)
			return
		}
		expect(t, f.history(f.alice, f.shared, f.app, f.next), http.StatusOK)
		expect(t, f.alice.do(http.MethodPatch, appPath(f.shared, f.app.ID, ""), map[string]any{"version": f.view(f.alice, f.shared, f.app).Version, "definition": f.inspections()}), http.StatusOK)
		f.mustSetRoles(f.alice, f.shared, f.app, grant(f.alice.id, access.AppRoles...), grant(f.bob.id, access.AppUser))
	})
}

func TestAHomeItemAndAnAgentConsentAreKeptOnAPoolOfOneConnection(t *testing.T) {
	c := newConsentWorld(t)
	dbtest.OnOneConnection(t, c.e.db, func() {
		c.place(c.bob, c.shared, c.app, KindPin, "", http.StatusCreated)
		expect(t, c.grant(c.alice, mine(c.alice, "own"), "small"), http.StatusOK)
		expect(t, c.revoke(c.alice), http.StatusNoContent)
	})
}

func TestAnIntegrationsApprovalIsAskedOnAPoolOfOneConnection(t *testing.T) {
	i := newInv(t)
	i.allow(i.stripe, i.shared)
	dbtest.OnOneConnection(t, i.e.db, func() { i.mustRequest(i.alice, i.shared, i.app) })
}

func TestADataSourcesApprovalIsAskedOnAPoolOfOneConnection(t *testing.T) {
	x := newSourceWorld(t)
	dbtest.OnOneConnection(t, x.e.db, func() { x.mustRequest(x.alice, x.shared, x.app) })
}
