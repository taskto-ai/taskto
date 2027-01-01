package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/paylink"
	"taskto.ai/taskto/internal/schedule"
)

func calculation(op string, decimals int, fields ...string) *Calculation {
	return &Calculation{Op: op, Fields: fields, Decimals: &decimals}
}

func orderDefinition() Definition {
	return Definition{
		Collection: Collection{Fields: []Field{
			{Name: "item", Type: TypeString},
			{Name: "quantity", Type: TypeNumber},
			{Name: "price", Type: TypeNumber},
			{Name: "total", Type: TypeNumber, Calculation: calculation(CalculateMultiply, 2, "quantity", "price")},
		}},
		Actions: map[string]Action{"add": {Kind: ActionInsert}, "edit": {Kind: ActionUpdate}, "remove": {Kind: ActionDelete}},
		Summaries: map[string]Summary{
			"sum": {Kind: "sum", Field: "total"},
		},
		Components: []json.RawMessage{
			json.RawMessage(`{"id":"root","component":"Column","children":["quantity","price","total","add"]}`),
			json.RawMessage(`{"id":"quantity","component":"TextField","variant":"number","label":"Quantity","value":{"path":"/draft/quantity"}}`),
			json.RawMessage(`{"id":"price","component":"TextField","variant":"number","label":"Price","value":{"path":"/draft/price"}}`),
			json.RawMessage(`{"id":"total","component":"TextField","variant":"number","label":"Total","value":{"path":"/draft/total"}}`),
			json.RawMessage(`{"id":"add","component":"Button","child":"add-label","action":{"event":{"name":"add","context":{"quantity":{"path":"/draft/quantity"},"price":{"path":"/draft/price"},"total":{"path":"/draft/total"}}}}}`),
			json.RawMessage(`{"id":"add-label","component":"Text","text":"Add"}`),
		},
	}
}

func typedTotal() Definition {
	def := orderDefinition()
	def.Collection.Fields[3].Calculation = nil
	return def
}

func (w *world) orders(u *user, s access.Space, def Definition) App {
	w.e.t.Helper()
	rec := u.do(http.MethodPost, appsPath(s, ""), map[string]any{"name": "Orders", "definition": def})
	expect(w.e.t, rec, http.StatusCreated)
	return w.publish(u, s, decode[App](w.e.t, rec))
}

func (w *world) order(u *user, s access.Space, a App, ctx map[string]any) int64 {
	w.e.t.Helper()
	expect(w.e.t, w.act(u, s, a, "add", ctx, nil), http.StatusOK)
	return w.latest(a)
}

func (w *world) wantTotal(a App, id int64, want any) {
	w.e.t.Helper()
	if got := w.rowData(a, id)["total"]; got != want {
		w.e.t.Fatalf("total of record %d = %v, want %v", id, got, want)
	}
}

func TestCalculationsAgreeWithTheSharedCases(t *testing.T) {
	raw, err := os.ReadFile("testdata/calculations.json")
	if err != nil {
		t.Fatal(err)
	}
	var shared struct {
		Collection
		Cases []struct {
			Name      string         `json:"name"`
			Row       map[string]any `json:"row"`
			Want      map[string]any `json:"want"`
			WantError string         `json:"want_error"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &shared); err != nil {
		t.Fatal(err)
	}
	if _, err := shared.checkCalculations(); err != nil {
		t.Fatal(err)
	}
	for _, c := range shared.Cases {
		got, err := shared.settle(c.Row)
		if c.WantError != "" {
			_, params, _ := InvalidCode(err)
			if params["field"] != c.WantError {
				t.Errorf("%s: %v, want a refusal of %s", c.Name, err, c.WantError)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.Name, err)
			continue
		}
		worked := map[string]any{}
		for _, f := range shared.Fields {
			if v, set := got[f.Name]; set && f.calculated() {
				worked[f.Name] = v
			}
		}
		if !reflect.DeepEqual(worked, c.Want) {
			t.Errorf("%s: %v, want %v", c.Name, worked, c.Want)
		}
	}
}

func TestACalculationIsAClosedDeclaration(t *testing.T) {
	checked, err := orderDefinition().Check()
	if err != nil {
		t.Fatal(err)
	}
	if checked.DefinitionVersion != DefinitionVersion || !slices.Contains(checked.Requires, CalculationsCapability) {
		t.Fatalf("version %d, requires %v", checked.DefinitionVersion, checked.Requires)
	}
	set := func(change func(f *Field)) func(*Definition) {
		return func(d *Definition) { change(&d.Collection.Fields[3]) }
	}
	for name, change := range map[string]func(*Definition){
		"an older definition version": func(d *Definition) { d.DefinitionVersion = calculationsVersion - 1 },
		"another type":                set(func(f *Field) { f.Type = TypeString }),
		"required":                    set(func(f *Field) { f.Required = true }),
		"required by a rule":          set(func(f *Field) { f.RequiredWhen = &Rule{Field: "quantity", Op: OpGt, Value: 1.0} }),
		"a limit":                     set(func(f *Field) { f.Max = limit(5) }),
		"an unknown operation":        set(func(f *Field) { f.Calculation.Op = "divide" }),
		"one field":                   set(func(f *Field) { f.Calculation.Fields = []string{"price"} }),
		"too many fields":             set(func(f *Field) { f.Calculation.Fields = slices.Repeat([]string{"price"}, maxCalculationFields+1) }),
		"no decimals":                 set(func(f *Field) { f.Calculation.Decimals = nil }),
		"too many decimals":           set(func(f *Field) { *f.Calculation.Decimals = maxCalculationDecimals + 1 }),
		"negative decimals":           set(func(f *Field) { *f.Calculation.Decimals = -1 }),
		"a text field":                set(func(f *Field) { f.Calculation.Fields[0] = "item" }),
		"a field that isn't there":    set(func(f *Field) { f.Calculation.Fields[0] = "gone" }),
		"itself":                      set(func(f *Field) { f.Calculation.Fields[0] = "total" }),
		"a calculation declared later": func(d *Definition) {
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "later", Type: TypeNumber, Calculation: calculation(CalculateAdd, 0, "quantity", "price")})
			d.Collection.Fields[3].Calculation.Fields[0] = "later"
		},
		"an action that writes it": func(d *Definition) { d.Actions["edit"] = Action{Kind: ActionUpdate, Writes: []string{"total"}} },
		"a schedule that sets it": func(d *Definition) {
			d.Schedules = map[string]Schedule{"daily": {Action: "add", Calendar: schedule.Calendar{Days: []string{"mon"}, At: "09:00", Zone: "UTC"}, Values: map[string]any{"total": 1.0}}}
		},
		"a slider on it": func(d *Definition) {
			d.Components[3] = json.RawMessage(`{"id":"total","component":"Slider","min":0,"max":9,"value":{"path":"/draft/total"}}`)
		},
	} {
		def := orderDefinition()
		change(&def)
		if _, err := def.Check(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want a refusal", name, err)
		}
	}
	for _, raw := range []string{
		`{"op":"add","fields":["a","b"],"decimals":0,"formula":"a+b"}`,
		`{"op":"add","fields":["a",{"op":"add"}],"decimals":0}`,
		`"a*b"`,
	} {
		if err := json.Unmarshal([]byte(raw), &Calculation{}); err == nil {
			t.Errorf("%s was read as a calculation", raw)
		}
	}
}

func TestTheServerWorksOutACalculationOnEveryAction(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, orderDefinition())

	id := w.order(w.alice, s, a, map[string]any{"item": "pen", "quantity": "3", "price": "1.335", "total": "999"})
	w.wantTotal(a, id, 4.01)

	expect(t, w.act(w.alice, s, a, "edit", map[string]any{"id": id, "quantity": 2, "total": 1}, nil), http.StatusOK)
	w.wantTotal(a, id, 2.67)
	expect(t, w.act(w.alice, s, a, "edit", map[string]any{"id": id, "total": 500}, nil), http.StatusOK)
	w.wantTotal(a, id, 2.67)
	expect(t, w.act(w.alice, s, a, "edit", map[string]any{"id": id, "price": ""}, nil), http.StatusOK)
	w.wantTotal(a, id, nil)
	h := decode[History](t, w.history(w.alice, s, a, id))
	if got := operations(h); got != "3:update 2:update 1:insert" {
		t.Fatalf("history = %q: an edit of the calculated field alone writes nothing", got)
	}

	rec := w.act(w.alice, s, a, "add", map[string]any{"quantity": 1e300, "price": 1e300}, nil)
	expectCode(t, rec, http.StatusUnprocessableEntity, string(apierr.CodeAppFieldTooLarge))
	rec = w.act(w.alice, s, a, "add", map[string]any{"quantity": -1e300, "price": 1e300}, nil)
	expectCode(t, rec, http.StatusUnprocessableEntity, string(apierr.CodeAppFieldTooSmall))
	if w.rowCount(a) != 1 {
		t.Fatal("a refused calculation left a record")
	}
}

func TestAnActionsWritesDoNotRefuseAnIgnoredCalculation(t *testing.T) {
	def := orderDefinition()
	def.Actions["edit"] = Action{Kind: ActionUpdate, Writes: []string{"quantity"}}
	ch, err := Plan("app-1", def, ClientAction{Name: "edit", SurfaceID: "app-1", Context: map[string]any{"id": 4.0, "quantity": 2.0, "total": 9.0}})
	if err != nil || !reflect.DeepEqual(ch.Data, map[string]any{"quantity": 2.0}) {
		t.Fatalf("planned %v, %v", ch.Data, err)
	}
}

func TestAnAgentsActionCannotSetACalculation(t *testing.T) {
	w := newWorld(t)
	a := w.orders(w.alice, w.shared, orderDefinition())
	res, err := w.e.s.RunAction(context.Background(), Actor{UserID: w.alice.id, Agent: true}, w.shared.ID, a.ID,
		ActionRun{Action: "add", Context: map[string]any{"quantity": 2.0, "price": 4.0, "total": 1.0}, ExpectedRelease: 1})
	if err != nil {
		t.Fatal(err)
	}
	w.wantTotal(a, res.ID, 8.0)
}

func TestTheSystemWriterRecalculatesAndNeverSetsACalculation(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, orderDefinition())
	id := w.order(w.alice, s, a, map[string]any{"quantity": 2, "price": 5})
	write := func(field string, v any) error {
		_, err := w.e.s.SystemWrite(context.Background(), SystemWrite{Actor: testSystem, SpaceID: s.ID, AppID: a.ID, RecordID: id,
			Action: "payment.succeeded", Declared: []string{field}, Set: map[string]any{field: v}})
		return err
	}
	if err := write("price", 7.0); err != nil {
		t.Fatal(err)
	}
	w.wantTotal(a, id, 14.0)
	if err := write("total", 1.0); !errors.Is(err, ErrSystemField) {
		t.Fatalf("a system write of a calculation = %v", err)
	}
	w.wantTotal(a, id, 14.0)

	insert := func(set map[string]any) (made int64, err error) {
		err = w.e.s.write(context.Background(), func(tx *sql.Tx) error {
			made, err = w.e.s.systemInsertTx(context.Background(), tx, SystemInsertWrite{Actor: testSystem, SpaceID: s.ID, AppID: a.ID, Action: "message.received"},
				func(Definition) (map[string]any, []string, error) { return set, sortedKeys(set), nil })
			return err
		})
		return made, err
	}
	made, err := insert(map[string]any{"quantity": 3.0, "price": 3.0})
	if err != nil {
		t.Fatal(err)
	}
	w.wantTotal(a, made, 9.0)
	if _, err := insert(map[string]any{"quantity": 3.0, "total": 3.0}); !errors.Is(err, ErrSystemField) {
		t.Fatalf("a system insert of a calculation = %v", err)
	}
}

func TestAnIntegrationCannotDeclareAWriteOfACalculation(t *testing.T) {
	def := orderDefinition()
	def.Integrations = map[string]IntegrationSlot{"pay": {Kind: KindPayments, On: map[string]IntegrationHandler{
		EventPaymentSucceeded: {Set: map[string]IntegrationSet{"total": {From: SourceAmount}}},
	}}}
	if _, err := def.Check(); err == nil || !strings.Contains(err.Error(), "worked out by the server") {
		t.Fatalf("check = %v", err)
	}
}

func TestAnApprovedContractNamesTheCalculationOfItsAmount(t *testing.T) {
	def := orderDefinition()
	def.Collection.Fields = append(def.Collection.Fields, Field{Name: "url", Type: TypeString, MaxLength: 2048}, Field{Name: "pid", Type: TypeString, MaxLength: 255})
	def.Integrations = map[string]IntegrationSlot{"pay": {Kind: KindPayments}}
	def.Actions["charge"] = Action{Kind: ActionUpdate, Effects: []Effect{{Kind: EffectCreatePaymentLink, Integration: "pay", AmountField: "total", Currency: "USD", Description: "Order", URLField: "url", IDField: "pid"}}}
	checked, err := def.Check()
	if err != nil {
		t.Fatal(err)
	}
	before := checked.Contracts()["pay"]
	names := []string{}
	for _, f := range before.Fields {
		names = append(names, f.Name)
	}
	if !slices.Equal(names, []string{"pid", "price", "quantity", "total", "url"}) {
		t.Fatalf("the contract's fields = %v", names)
	}
	checked.Collection.Fields[3].Calculation = calculation(CalculateAdd, 2, "quantity", "price")
	if checked.Contracts()["pay"].Hash() == before.Hash() {
		t.Fatal("another calculation of the amount kept the approval")
	}
}

func TestACalculatedAmountIsLockedWhileItsLinkMayBePaid(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, orderDefinition())
	id := w.order(w.alice, s, a, map[string]any{"item": "pen", "quantity": 2, "price": 5})
	w.e.s.WithPaymentLinks(payableRecord{record: id, fields: []paylink.MoneyFields{{Amount: "total"}}})
	expectCode(t, w.act(w.alice, s, a, "edit", map[string]any{"id": id, "price": 6}, nil), http.StatusUnprocessableEntity, string(apierr.CodeAppPaymentLinkOpen))
	expect(t, w.act(w.alice, s, a, "edit", map[string]any{"id": id, "item": "ink"}, nil), http.StatusOK)
	w.wantTotal(a, id, 10.0)

	next := orderDefinition()
	next.Collection.Fields[3].Calculation.Op = CalculateAdd
	cur := w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), next)
	expectCode(t, w.tryPublish(w.alice, s, cur, SchemaChange{ChangeFieldCalculated, "total"}), http.StatusUnprocessableEntity, string(apierr.CodeAppPaymentLinkOpen))
	w.wantTotal(a, id, 10.0)
}

type payableRecord struct {
	paylink.Opener
	record int64
	fields []paylink.MoneyFields
}

func (p payableRecord) PayableMoney(context.Context, paylink.Querier, int64, int64) (map[int64][]paylink.MoneyFields, error) {
	return map[int64][]paylink.MoneyFields{p.record: p.fields}, nil
}

func TestPublishingACalculationRecalculatesTheRecordsThatExist(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, without(orderDefinitionWithoutSum(), "total"))
	first := w.order(w.alice, s, a, map[string]any{"quantity": 2, "price": 5})
	empty := w.order(w.alice, s, a, map[string]any{"quantity": 2})
	gone := w.order(w.alice, s, a, map[string]any{"quantity": 4, "price": 5})
	expect(t, w.act(w.alice, s, a, "remove", map[string]any{"id": gone}, nil), http.StatusOK)

	cur := w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), orderDefinition())
	expect(t, w.tryPublish(w.alice, s, cur), http.StatusOK)
	w.wantTotal(a, first, 10.0)
	w.wantTotal(a, empty, nil)
	h := decode[History](t, w.history(w.alice, s, a, first))
	if operations(h) != "2:update 1:insert" || h.History[0].Action != recalculatedAction || h.History[0].By.Name != "Alice" {
		t.Fatalf("history = %+v", h.History)
	}
	if got := operations(decode[History](t, w.history(w.alice, s, a, empty))); got != "1:insert" {
		t.Fatalf("a record the calculation leaves as it was has the history %q", got)
	}
	if body := w.surfaceBody(w.alice, s, a, ""); !strings.Contains(body, `"sum":"10.00"`) {
		t.Fatalf("the summary of the calculation: %s", body)
	}

	expect(t, w.restore(w.alice, s, a, gone, nil), http.StatusOK)
	w.wantTotal(a, gone, 20.0)
}

func orderDefinitionWithoutSum() Definition {
	def := orderDefinition()
	def.Summaries = nil
	def.Components = slices.Delete(def.Components, 3, 4)
	def.Components[0] = json.RawMessage(`{"id":"root","component":"Column","children":["quantity","price","add"]}`)
	return def
}

func TestReplacingStoredValuesWithACalculationIsAcknowledged(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, typedTotal())
	id := w.order(w.alice, s, a, map[string]any{"quantity": 2, "price": 5, "total": 7})
	w.wantTotal(a, id, 7.0)

	cur := w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), orderDefinition())
	expectCode(t, w.tryPublish(w.alice, s, cur), http.StatusConflict, string(apierr.CodeAppMigrationRequired))
	w.wantTotal(a, id, 7.0)
	expect(t, w.tryPublish(w.alice, s, cur, SchemaChange{ChangeFieldCalculated, "total"}), http.StatusOK)
	w.wantTotal(a, id, 10.0)

	changed := orderDefinition()
	changed.Collection.Fields[3].Calculation = calculation(CalculateAdd, 2, "quantity", "price")
	cur = w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), changed)
	expectCode(t, w.tryPublish(w.alice, s, cur), http.StatusConflict, string(apierr.CodeAppMigrationRequired))
	expect(t, w.tryPublish(w.alice, s, cur, SchemaChange{ChangeFieldCalculated, "total"}), http.StatusOK)
	w.wantTotal(a, id, 7.0)

	expect(t, w.tryRollback(w.alice, s, w.view(w.alice, s, a), 2), http.StatusOK)
	w.wantTotal(a, id, 10.0)
	expect(t, w.tryRollback(w.alice, s, w.view(w.alice, s, a), 1), http.StatusOK)
	w.wantTotal(a, id, 10.0)
}

func TestACalculationTooLargeForARecordStopsThePublish(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, without(orderDefinitionWithoutSum(), "total"))
	w.order(w.alice, s, a, map[string]any{"quantity": 1e300, "price": 1e300})
	cur := w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), orderDefinition())
	expectCode(t, w.tryPublish(w.alice, s, cur), http.StatusBadRequest, string(apierr.CodeAppFieldTooLarge))
	if got := w.view(w.alice, s, a).Live.Number; got != 1 {
		t.Fatalf("live release = %d", got)
	}
}

func TestAPublisherWhoCannotReadTheRecordsNeverRecalculatesThem(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	for _, stored := range []float64{5, 2000000} {
		a := w.orders(w.alice, s, orderDefinition())
		id := w.order(w.alice, s, a, map[string]any{"quantity": stored, "price": 1})
		w.mustSetRoles(w.alice, s, a, grant(w.owner.id, access.AppBuilder, access.AppPublisher), grant(w.alice.id, access.AppRoles...))
		probe := with(orderDefinition(), Field{Name: "probe", Type: TypeNumber, Calculation: calculation(CalculateMultiply, 6, "quantity", "quantity")})
		cur := w.mustPatchDraft(w.owner, s, w.view(w.owner, s, a), probe)
		expectForbidden(t, w.tryPublish(w.owner, s, cur), "read_records")
		w.wantTotal(a, id, stored)

		screen := orderDefinition()
		screen.Components = append(screen.Components, json.RawMessage(`{"id":"note","component":"Text","text":"v2"}`))
		cur = w.mustPatchDraft(w.owner, s, w.view(w.owner, s, a), screen)
		expect(t, w.tryPublish(w.owner, s, cur), http.StatusOK)
	}
}

func TestACalculationThatReadsAChangedOneIsChanged(t *testing.T) {
	chained := with(orderDefinition(), Field{Name: "twice", Type: TypeNumber, Calculation: calculation(CalculateAdd, 2, "total", "total")}).Collection
	other := Collection{Fields: slices.Clone(chained.Fields)}
	other.Fields[3].Calculation = calculation(CalculateAdd, 2, "quantity", "price")
	if chained.sameCalculation(other, "twice") || !chained.sameCalculation(chained, "twice") {
		t.Fatal("a calculation is judged without what it reads")
	}
}

func TestBringingBackARemovedFieldAsCalculatedIsAcknowledged(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, typedTotal())
	id := w.order(w.alice, s, a, map[string]any{"quantity": 2, "price": 5, "total": 7})
	cur := w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), without(orderDefinitionWithoutSum(), "total"))
	expect(t, w.tryPublish(w.alice, s, cur, SchemaChange{ChangeFieldRemoved, "total"}), http.StatusOK)
	cur = w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), orderDefinition())
	expectCode(t, w.tryPublish(w.alice, s, cur), http.StatusConflict, string(apierr.CodeAppMigrationRequired))
	w.wantTotal(a, id, 7.0)
	expect(t, w.tryPublish(w.alice, s, cur, SchemaChange{ChangeFieldCalculated, "total"}), http.StatusOK)
	w.wantTotal(a, id, 10.0)
}

func TestAResultThatMakesAnotherFieldRequiredIsAcknowledged(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	approval := Field{Name: "approval", Type: TypeString, RequiredWhen: &Rule{Field: "total", Op: OpGt, Value: 9.0}}
	a := w.orders(w.alice, s, with(typedTotal(), approval))
	w.order(w.alice, s, a, map[string]any{"quantity": 2, "price": 5})
	cur := w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), with(orderDefinition(), approval))
	expectCode(t, w.tryPublish(w.alice, s, cur), http.StatusConflict, string(apierr.CodeAppMigrationRequired))
	expect(t, w.tryPublish(w.alice, s, cur, SchemaChange{ChangeFieldRequiredWhen, "approval"}), http.StatusOK)
}

func TestARollbackToACalculationReplacesWhatWasTypedAndKeepsItInTheHistory(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, orderDefinition())
	cur := w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), typedTotal())
	expect(t, w.tryPublish(w.alice, s, cur), http.StatusOK)
	id := w.order(w.alice, s, a, map[string]any{"quantity": 2, "price": 5, "total": 7})
	expect(t, w.tryRollback(w.alice, s, w.view(w.alice, s, a), 1), http.StatusOK)
	w.wantTotal(a, id, 10.0)
	h := decode[History](t, w.history(w.alice, s, a, id))
	if operations(h) != "2:update 1:insert" || h.History[0].Action != recalculatedAction {
		t.Fatalf("history = %+v", h.History)
	}
}

func TestAPublishRecalculatesMoreRecordsThanOneBatch(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, without(orderDefinitionWithoutSum(), "total"))
	w.order(w.alice, s, a, map[string]any{"quantity": 2, "price": 5})
	w.sql(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 1200)
		INSERT INTO records (collection_id, data, declared, created_by, created_at, updated_at)
		SELECT r.collection_id, json_set(r.data, '$.quantity', n.i), r.declared, r.created_by, r.created_at, r.updated_at
		FROM (SELECT * FROM records ORDER BY id DESC LIMIT 1) r, n`)
	cur := w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), orderDefinition())
	expect(t, w.tryPublish(w.alice, s, cur), http.StatusOK)
	var wrong, kept, stored, counted int
	if err := w.e.db.QueryRow(`SELECT
		(SELECT count(*) FROM records r JOIN record_collections c ON c.id = r.collection_id WHERE c.app_id = ? AND (r.version <> 2 OR r.data ->> '$.total' IS NOT (r.data ->> '$.quantity') * 5 OR r.updated_action IS NOT ?)),
		(SELECT count(*) FROM record_history h CROSS JOIN records r ON r.id = h.record_id AND h.version = r.version AND h.data = r.data AND h.created_by = r.created_by WHERE h.op = 'update' AND h.action = ?),
		(SELECT sum(length(CAST(data AS BLOB))) FROM records) + (SELECT sum(length(CAST(data AS BLOB))) FROM record_history),
		(SELECT sum(stored_bytes) FROM record_collections)`, a.ID, recalculatedAction, recalculatedAction).Scan(&wrong, &kept, &stored, &counted); err != nil {
		t.Fatal(err)
	}
	if wrong != 0 || kept != 1201 || stored != counted {
		t.Fatalf("%d records wrong, %d in the history, %d bytes stored and %d counted", wrong, kept, stored, counted)
	}
}

func TestASubmissionTakesACalculationDeclaredBeforeWhatItReads(t *testing.T) {
	def := orderDefinition()
	f := def.Collection.Fields
	def.Collection.Fields = []Field{f[3], f[1], f[2]}
	if _, err := submissionForm(1, def.Collection); err != nil {
		t.Fatal(err)
	}
}

func TestAQueuedOfflineChangeIsRecalculatedByTheLiveRelease(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, typedTotal())
	id := w.order(w.alice, s, a, map[string]any{"quantity": 2, "price": 5, "total": 10})
	cur := w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), orderDefinition())
	expect(t, w.tryPublish(w.alice, s, cur), http.StatusOK)

	one := int64(1)
	expect(t, w.actAs(w.alice, s, a, &one, "add", map[string]any{"quantity": 3, "price": 3, "total": 1}), http.StatusOK)
	w.wantTotal(a, w.latest(a), 9.0)
	expect(t, w.actAs(w.alice, s, a, &one, "edit", map[string]any{"id": id, "price": 6, "total": 1}), http.StatusOK)
	w.wantTotal(a, id, 12.0)

	cur = w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), typedTotal())
	expect(t, w.tryPublish(w.alice, s, cur), http.StatusOK)
	two := int64(2)
	expectCode(t, w.actAs(w.alice, s, a, &two, "edit", map[string]any{"id": id, "price": 7}), http.StatusConflict, string(apierr.CodeAppReleaseOutdated))
}

func TestThePreviewWorksOutCalculationsOnItsSampleRows(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, orderDefinition())
	rows := w.mustPreview(w.alice, s, a, PreviewRequest{}).Rows
	if len(rows) != sampleRowCount || rows[0].Data["total"] != 100.0 {
		t.Fatalf("sample rows = %+v", rows)
	}
	rows[0].Data["total"] = 1.0
	act := action(a, "add", map[string]any{"quantity": "2", "price": "2.5", "total": "99"})
	reply := w.mustPreview(w.alice, s, a, PreviewRequest{Rows: rows, Action: &act})
	if got := reply.Rows; got[0].Data["total"] != 100.0 || got[len(got)-1].Data["total"] != 5.0 {
		t.Fatalf("rows after an action = %+v", got)
	}
}

func TestTheScreenIsToldWhichFieldsAreCalculated(t *testing.T) {
	raw, err := json.Marshal(orderDefinition().fieldsModel())
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"total":{"calculation":{"op":"multiply","fields":["quantity","price"],"decimals":2},"editable":false,"required":false}}`; string(raw) != want {
		t.Fatalf("fields model = %s", raw)
	}
}

func calculatedForm() Definition {
	def := orderDefinition()
	def.Collection.Fields = append(def.Collection.Fields, Field{Name: "secret", Type: TypeNumber, Calculation: calculation(CalculateSubtract, 1, "total", "price")})
	parts := def.Components
	parts[0] = json.RawMessage(`{"id":"layout","component":"Column","children":["quantity","price","total","add"]}`)
	def.Components, def.Summaries, def.Entry = nil, nil, "form"
	def.Screens = []Screen{{Name: "form", Root: "layout", Components: parts}}
	return def
}

func TestAPublicFormShowsACalculationAndStoresItsOwn(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, calculatedForm())
	view, err := w.formView(a, "form")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, f := range view.Fields {
		names = append(names, f.Name)
	}
	if !slices.Equal(names, []string{"price", "quantity", "total"}) || view.Fields[2].Calculation == nil {
		t.Fatalf("the form's fields = %+v", view.Fields)
	}
	var publication int64
	if err := w.e.db.QueryRow(`INSERT INTO publications (workspace_id, space_id, space_generation, kind, subject, token_hash, token_hint, title) SELECT workspace_id, id, generation, 'app_form', ?, 'test-hash', 'hint', 'Order' FROM spaces WHERE id = ? RETURNING id`,
		fmt.Sprintf("%d:form", a.ID), s.ID).Scan(&publication); err != nil {
		t.Fatal(err)
	}
	err = w.e.s.write(context.Background(), func(tx *sql.Tx) error {
		return w.e.s.SubmitPublicFormTx(context.Background(), tx, publication, s.ID, a.ID, "form", map[string]any{"quantity": 2.0, "price": 4.0, "total": 1.0})
	})
	if err != nil {
		t.Fatal(err)
	}
	w.wantTotal(a, w.latest(a), 8.0)

	hidden := calculatedForm()
	hidden.Collection.Fields[3].Calculation.Fields[1] = "cost"
	hidden.Collection.Fields = append([]Field{{Name: "cost", Type: TypeNumber}}, hidden.Collection.Fields...)
	if _, err := PublicForm(hidden, "form"); FormProblemCode(err) != ProblemBinding {
		t.Fatalf("a calculation that reads a field outside the form: %v", err)
	}
}

func TestATemplateWithACalculationNeedsTheNewerTemplateVersion(t *testing.T) {
	file := func(version int, def Definition) []byte {
		raw, err := json.Marshal(Template{TemplateVersion: version, ID: "orders", Version: 1, Name: "Orders", Description: "d", RecommendedSpace: "private", Definition: def})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if _, err := ParseTemplate(file(calculationsTemplateVersion, orderDefinition())); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseTemplate(file(calculationsTemplateVersion-1, orderDefinition())); err == nil {
		t.Fatal("an older server would read this template and refuse the whole catalog")
	}
	if _, err := ParseTemplate(file(calculationsTemplateVersion-1, typedTotal())); err != nil {
		t.Fatal(err)
	}
}

func TestAGalleryAppWithACalculationInstallsAndCalculates(t *testing.T) {
	w := newWorld(t)
	raw, err := json.Marshal(Template{TemplateVersion: calculationsTemplateVersion, ID: "expenses", Version: 1, Name: "Orders", Description: "Orders", RecommendedSpace: "shared", Definition: orderDefinition()})
	if err != nil {
		t.Fatal(err)
	}
	a := installExample(t, w, fakeGallery{"expenses": raw})
	a = w.publish(w.alice, w.shared, a)
	w.wantTotal(a, w.order(w.alice, w.shared, a, map[string]any{"quantity": 3, "price": 2}), 6.0)
}

func TestASubmissionKeepsTheCalculationAndNoNames(t *testing.T) {
	got, err := submissionForm(1, orderDefinition().Collection)
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := ParseTemplate([]byte(got.Template))
	if err != nil {
		t.Fatal(err)
	}
	f, _ := tpl.Definition.Collection.field("field_4")
	if tpl.TemplateVersion != calculationsTemplateVersion || !f.calculated() || !slices.Equal(f.Calculation.Fields, []string{"field_2", "field_3"}) || strings.Contains(got.Template, "quantity") {
		t.Fatalf("submission = %s", got.Template)
	}
	plain, err := submissionForm(1, typedTotal().Collection)
	if err != nil {
		t.Fatal(err)
	}
	if tpl, err = ParseTemplate([]byte(plain.Template)); err != nil || tpl.TemplateVersion != calculationsTemplateVersion-1 || tpl.Definition.DefinitionVersion != calculationsVersion-1 {
		t.Fatalf("a submission with no calculation asks for version %d, %d: %v", tpl.TemplateVersion, tpl.Definition.DefinitionVersion, err)
	}
}

func TestACalculationsRecalculationIsRolledBackWithTheRelease(t *testing.T) {
	w := newWorld(t)
	s := w.shared
	a := w.orders(w.alice, s, without(orderDefinitionWithoutSum(), "total"))
	id := w.order(w.alice, s, a, map[string]any{"quantity": 2, "price": 5})
	if _, err := w.e.db.Exec(`CREATE TRIGGER no_recalculation BEFORE UPDATE ON records BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	cur := w.mustPatchDraft(w.alice, s, w.view(w.alice, s, a), orderDefinition())
	if rec := w.tryPublish(w.alice, s, cur); rec.Code == http.StatusOK {
		t.Fatal("published without its recalculation")
	}
	if got := w.view(w.alice, s, a).Live.Number; got != 1 {
		t.Fatalf("live release = %d", got)
	}
	w.wantTotal(a, id, nil)
}
