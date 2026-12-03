package apps

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/sendledger"
)

func (x *inboxWorld) markQueuedByAnAgent(id int64) {
	x.e.t.Helper()
	if _, err := x.e.db.Exec(`UPDATE app_effects SET acted_by_agent = 1 WHERE app_id = ? AND record_id = ?`, x.app.ID, id); err != nil {
		x.e.t.Fatal(err)
	}
}

func (x *inboxWorld) effectList() EffectList {
	x.e.t.Helper()
	rec := x.alice.do(http.MethodGet, appPath(x.shared, x.app.ID, "/effects"), nil)
	expect(x.e.t, rec, http.StatusOK)
	return decode[EffectList](x.e.t, rec)
}

func (x *inboxWorld) save(id int64, reply string) int {
	x.e.t.Helper()
	return x.act(x.alice, x.shared, x.app, "save_reply", map[string]any{"id": id, "reply": reply, "status": "open"}, nil).Code
}

func TestAProviderAcceptedSendOfAnAgentEntryStillCompletes(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	if status := x.send(id, "We open at 9."); status != http.StatusOK {
		t.Fatalf("send: %d", status)
	}
	x.markQueuedByAnAgent(id)
	e, err := scanEffect(x.e.db.QueryRow(`SELECT `+effectColumns+effectFrom+` WHERE e.app_id = ? AND e.record_id = ?`, x.app.ID, id))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.e.s.executeMessage(context.Background(), e, x.sender); err != nil {
		t.Fatal(err)
	}
	if n := len(x.sender.calls()); n != 1 {
		t.Fatalf("the accepted send made %d calls", n)
	}
	x.work()
	if n := len(x.sender.calls()); n != 1 {
		t.Fatalf("recovery called the sender again: %d calls", n)
	}
	if n := x.count(`SELECT count(*) FROM app_effects WHERE app_id = ? AND state = 'done'`, x.app.ID); n != 1 {
		t.Fatalf("%d entries done, the accepted send was not completed", n)
	}
	if d := x.rowData(x.app, id); d["replied_at"] == nil {
		t.Fatalf("the accepted send left no proof: %v", d)
	}
}

func TestARefusedSendOfAnAgentEntryOffersNoRetry(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	if status := x.send(id, "We open at 9."); status != http.StatusOK {
		t.Fatalf("send: %d", status)
	}
	x.markQueuedByAnAgent(id)
	x.work()
	list := x.effectList()
	if len(list.Effects) != 1 || list.Effects[0].Status != StateFailed || list.Effects[0].Error == nil || list.Effects[0].Error.Code != apierr.CodeAppActionNeedsPerson {
		t.Fatalf("effects = %+v", list.Effects)
	}
	if list.Effects[0].CanRetry {
		t.Fatal("the view offers a retry that always fails")
	}
	rec := x.alice.do(http.MethodPost, appPath(x.shared, x.app.ID, fmt.Sprintf("/effects/%d/retry", list.Effects[0].ID)), struct{}{})
	if rec.Code != http.StatusConflict || code(t, rec) != string(apierr.CodeAppEffectNotRetryable) {
		t.Fatalf("retry: %d %s", rec.Code, rec.Body.String())
	}
	if x.effectList().Effects[0].Status != StateFailed {
		t.Fatal("the refused retry requeued the entry")
	}
}

func TestPressingSendWithNoReplyChangesNothing(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	effects, ops := x.effects(), x.operations()
	for name, ctx := range map[string]map[string]any{
		"empty": {"id": id, "reply": "", "status": "reply_queued"},
		"unset": {"id": id, "status": "reply_queued"},
	} {
		rec := x.act(x.alice, x.shared, x.app, "send_reply", ctx, nil)
		if rec.Code != http.StatusUnprocessableEntity || code(t, rec) != string(apierr.CodeAppFieldRequiredWhen) {
			t.Fatalf("%s reply: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if d := x.rowData(x.app, id); d["status"] != "new" {
		t.Fatalf("the record after a press with no reply: %v", d)
	}
	if x.effects() != effects || x.operations() != ops {
		t.Fatal("a press with no reply queued an entry or stored an operation")
	}
	x.work()
	if len(x.sender.calls()) != 0 {
		t.Fatal("a press with no reply reached the sender")
	}
}

func withASendingSuggestion(def Definition) Definition {
	actions := map[string]Action{}
	for name, a := range def.Actions {
		actions[name] = a
	}
	suggest := actions["suggest_reply"]
	suggest.Effects = def.Actions["send_reply"].Effects
	actions["suggest_reply"] = suggest
	def.Actions = actions
	return def
}

func TestARetryOfASavedOperationReturnsItsReceiptWhenAPublishLaterMakesItSend(t *testing.T) {
	x := newInboxWorld(t)
	full := inboxTemplate(t).Definition
	x.publishDefinition(withoutSending(full))
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	agent := Actor{UserID: x.alice.id, Agent: true}
	run := ActionRun{
		Action: "suggest_reply", ExpectedRelease: x.app.Live.Number, Operation: "saved-before-the-publish",
		Context: map[string]any{"id": float64(id), "suggested_reply": "We open at 9."},
	}
	first, err := x.e.s.RunAction(context.Background(), agent, x.shared.ID, x.app.ID, run)
	if err != nil || !first.Changed {
		t.Fatalf("first call: %+v, %v", first, err)
	}
	x.publishDefinition(withASendingSuggestion(full))
	ops := x.operations()
	again, err := x.e.s.RunAction(context.Background(), agent, x.shared.ID, x.app.ID, run)
	if err != nil || !again.Replayed {
		t.Fatalf("retry of the saved operation: %+v, %v", again, err)
	}
	if x.operations() != ops || x.effects() != 0 {
		t.Fatal("the retry stored an operation or queued an entry")
	}
	fresh := run
	fresh.Operation, fresh.ExpectedRelease = "a-new-one", x.app.Live.Number
	if _, err := x.e.s.RunAction(context.Background(), agent, x.shared.ID, x.app.ID, fresh); err == nil {
		t.Fatal("a new run of an action that now sends was accepted")
	}
	if x.operations() != ops {
		t.Fatal("a refused run stored its operation key")
	}
}

func TestALegacyAgentEntryKeepsTheOutcomeTheLedgerRecorded(t *testing.T) {
	cases := []struct {
		name   string
		finish sendledger.SendState
		want   apierr.Code
	}{
		{"nothing recorded", "", apierr.CodeAppActionNeedsPerson},
		{"in flight", sendledger.SendInFlight, apierr.CodeIntegrationOutcomeUnknown},
		{"unknown", sendledger.SendUnknown, apierr.CodeIntegrationOutcomeUnknown},
		{"failed", sendledger.SendFailed, apierr.CodeIntegrationMessageRefused},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := newInboxWorld(t)
			x.approveAndPublish()
			id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
			if status := x.send(id, "We open at 9."); status != http.StatusOK {
				t.Fatalf("send: %d", status)
			}
			x.markQueuedByAnAgent(id)
			var effectID int64
			if err := x.e.db.QueryRow(`SELECT id FROM app_effects WHERE app_id = ? AND record_id = ?`, x.app.ID, id).Scan(&effectID); err != nil {
				t.Fatal(err)
			}
			if tc.finish != "" {
				ledger := sendledger.NewSendLedger(x.e.db)
				reservation, err := ledger.Reserve(context.Background(), x.integration, x.app.ID, id, effectID)
				if err != nil {
					t.Fatal(err)
				}
				if tc.finish != sendledger.SendInFlight {
					if err := ledger.Finish(context.Background(), reservation.ID, tc.finish, ""); err != nil {
						t.Fatal(err)
					}
				}
			}
			x.work()
			list := x.effectList()
			if len(list.Effects) != 1 || list.Effects[0].Error == nil || list.Effects[0].Error.Code != tc.want {
				t.Fatalf("effects = %+v, want %s", list.Effects, tc.want)
			}
			if list.Effects[0].CanRetry || len(x.sender.calls()) != 0 {
				t.Fatalf("can_retry=%v, sender calls=%d", list.Effects[0].CanRetry, len(x.sender.calls()))
			}
		})
	}
}

func outsideScope(t *testing.T, err error) {
	t.Helper()
	if got, _, ok := InvalidCode(err); !ok || got != apierr.CodeAppActionFieldOutsideScope {
		t.Fatalf("got %v, want %s", err, apierr.CodeAppActionFieldOutsideScope)
	}
}

func TestAnActionChangesOnlyTheFieldsItDeclares(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	effects, ops := x.effects(), x.operations()
	agent := Actor{UserID: x.alice.id, Agent: true}
	person := Actor{UserID: x.alice.id}
	for name, actor := range map[string]Actor{"an agent": agent, "a person": person} {
		for field, value := range map[string]any{"status": "closed", "reply": "Typed", "replied_at": "2030-03-01", "from_address": "15559990000"} {
			_, err := x.e.s.RunAction(context.Background(), actor, x.shared.ID, x.app.ID, ActionRun{
				Action: "suggest_reply", ExpectedRelease: x.app.Live.Number,
				Context: map[string]any{"id": float64(id), "suggested_reply": "We open at 9.", field: value},
			})
			t.Run(name+" "+field, func(t *testing.T) { outsideScope(t, err) })
		}
	}
	if d := x.rowData(x.app, id); d["status"] != "new" || d["suggested_reply"] != nil || d["reply"] != nil || d["replied_at"] != nil || d["from_address"] != "15551230000" {
		t.Fatalf("a refused suggestion changed the record: %v", d)
	}
	if x.effects() != effects || x.operations() != ops {
		t.Fatal("a refused action stored an entry or an operation")
	}
	if _, err := x.e.s.RunAction(context.Background(), agent, x.shared.ID, x.app.ID, ActionRun{
		Action: "suggest_reply", ExpectedRelease: x.app.Live.Number,
		Context: map[string]any{"id": float64(id), "suggested_reply": "We open at 9."},
	}); err != nil {
		t.Fatalf("a plain suggestion: %v", err)
	}
	if d := x.rowData(x.app, id); d["suggested_reply"] != "We open at 9." || d["status"] != "new" {
		t.Fatalf("after the suggestion: %v", d)
	}
}

func TestAPersonsSaveCannotSetWhenAReplyWasSent(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	for _, name := range []string{"save_reply", "use_suggestion", "send_reply", "close_message"} {
		rec := x.act(x.alice, x.shared, x.app, name, map[string]any{"id": id, "reply": "Hi", "status": "open", "replied_at": "2030-03-01"}, nil)
		if rec.Code != http.StatusUnprocessableEntity || code(t, rec) != string(apierr.CodeAppActionFieldOutsideScope) {
			t.Fatalf("%s with replied_at: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if d := x.rowData(x.app, id); d["replied_at"] != nil || d["status"] != "new" || d["reply"] != nil {
		t.Fatalf("the record: %v", d)
	}
	if x.effects() != 0 || x.operations() != 0 {
		t.Fatal("a refused save stored an entry or an operation")
	}
	if status := x.save(id, "Typed by a person."); status != http.StatusOK {
		t.Fatalf("a person's save: %d", status)
	}
	if d := x.rowData(x.app, id); d["reply"] != "Typed by a person." || d["status"] != "open" || d["replied_at"] != nil {
		t.Fatalf("after the save: %v", d)
	}
}

func TestADefinitionMayNotLetAnActionWriteWhatOnlyASendCompletes(t *testing.T) {
	base := inboxTemplate(t).Definition
	with := func(name string, a Action) Definition {
		def := base
		def.Actions = map[string]Action{}
		for k, v := range base.Actions {
			def.Actions[k] = v
		}
		def.Actions[name] = a
		return def
	}
	cases := map[string]Definition{
		"the field a send completes": with("save_reply", Action{Kind: ActionUpdate, Writes: []string{"reply", "replied_at"}}),
		"a field that isn't there":   with("save_reply", Action{Kind: ActionUpdate, Writes: []string{"nope"}}),
		"no field at all":            with("save_reply", Action{Kind: ActionUpdate, Writes: []string{}}),
		"a field twice":              with("save_reply", Action{Kind: ActionUpdate, Writes: []string{"reply", "reply"}}),
		"a navigation":               with("back_to_list", Action{Kind: ActionNavigate, Screen: "list", Writes: []string{"reply"}}),
	}
	for name, def := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := def.Check(); err == nil {
				t.Fatal("the definition was accepted")
			}
		})
	}
	if _, err := base.Check(); err != nil {
		t.Fatalf("the template: %v", err)
	}
}

func TestAnAppWithoutWritesKeepsEveryFieldOpenToItsActions(t *testing.T) {
	x := newInboxWorld(t)
	def := withoutSending(inboxTemplate(t).Definition)
	actions := map[string]Action{}
	for name, a := range def.Actions {
		a.Writes = nil
		actions[name] = a
	}
	def.Actions = actions
	x.publishDefinition(def)
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	if _, err := x.e.s.RunAction(context.Background(), Actor{UserID: x.alice.id}, x.shared.ID, x.app.ID, ActionRun{
		Action: "suggest_reply", ExpectedRelease: x.app.Live.Number,
		Context: map[string]any{"id": float64(id), "suggested_reply": "We open at 9.", "status": "closed"},
	}); err != nil {
		t.Fatalf("an action without a scope: %v", err)
	}
	if d := x.rowData(x.app, id); d["status"] != "closed" {
		t.Fatalf("the record: %v", d)
	}
}

func TestARunFromAReleaseWithAnotherScopeIsOutdatedNotRun(t *testing.T) {
	full := inboxTemplate(t).Definition
	unscoped := withoutSending(full)
	unscoped.Actions = map[string]Action{}
	for name, a := range full.Actions {
		a.Writes = nil
		unscoped.Actions[name] = a
	}
	for name, order := range map[string][]Definition{"the live release is narrower": {unscoped, full}, "the listed release is narrower": {full, unscoped}} {
		t.Run(name, func(t *testing.T) {
			x := newInboxWorld(t)
			x.publishDefinition(order[0])
			listed := x.app.Live.Number
			x.publishDefinition(order[1])
			id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
			act := action(x.app, "suggest_reply", map[string]any{"id": id, "suggested_reply": "We open at 9.", "status": "closed"})
			act.Release = &listed
			rec := x.alice.do(http.MethodPost, appPath(x.shared, x.app.ID, "/actions"), act)
			if rec.Code == http.StatusOK {
				t.Fatalf("a run from release %d under live %d: %s", listed, x.app.Live.Number, rec.Body.String())
			}
			if d := x.rowData(x.app, id); d["status"] != "new" {
				t.Fatalf("the record: %v", d)
			}
		})
	}
}

func TestTheTextAPersonSentIsTheTextThatGoesOutWhoeverEditsAfterThePress(t *testing.T) {
	for name, edit := range map[string]func(x *inboxWorld, id int64) error{
		"an agent saves a reply": func(x *inboxWorld, id int64) error {
			_, err := x.e.s.RunAction(context.Background(), Actor{UserID: x.alice.id, Agent: true}, x.shared.ID, x.app.ID, ActionRun{
				Action: "save_reply", ExpectedRelease: x.app.Live.Number,
				Context: map[string]any{"id": float64(id), "reply": "Agent supplied different text.", "status": "open"}})
			return err
		},
		"a person saves a reply": func(x *inboxWorld, id int64) error {
			_, err := x.e.s.RunAction(context.Background(), Actor{UserID: x.alice.id}, x.shared.ID, x.app.ID, ActionRun{
				Action: "save_reply", ExpectedRelease: x.app.Live.Number,
				Context: map[string]any{"id": float64(id), "reply": "Someone typed different text.", "status": "open"}})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newInboxWorld(t)
			x.approveAndPublish()
			id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
			if status := x.send(id, "Person approved this text."); status != http.StatusOK {
				t.Fatalf("send_reply: %d", status)
			}
			if err := edit(x, id); err != nil {
				t.Fatalf("the edit after the press: %v", err)
			}
			x.work()
			calls := x.sender.calls()
			if len(calls) != 1 || calls[0].Text != "Person approved this text." {
				t.Fatalf("the sender was given %+v", calls)
			}
		})
	}
}

func TestAnEntryQueuedBeforeTheTextWasPinnedStillSendsTheRecordsText(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	if status := x.send(id, "Yes, from 9 to 5."); status != http.StatusOK {
		t.Fatalf("send_reply: %d", status)
	}
	if _, err := x.e.db.Exec(`UPDATE app_effects SET payload = json_remove(payload, '$.message.text') WHERE app_id = ?`, x.app.ID); err != nil {
		t.Fatal(err)
	}
	x.work()
	if calls := x.sender.calls(); len(calls) != 1 || calls[0].Text != "Yes, from 9 to 5." {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestADefinitionMayNotMapAnInboundMessageIntoWhatASendCompletes(t *testing.T) {
	def := inboxTemplate(t).Definition
	def.Integrations = map[string]IntegrationSlot{}
	for slot, s := range inboxTemplate(t).Definition.Integrations {
		on := map[string]IntegrationHandler{}
		for event, h := range s.On {
			set := map[string]IntegrationSet{"replied_at": {From: SourceReceivedAt}}
			for k, v := range h.Set {
				set[k] = v
			}
			on[event] = IntegrationHandler{Set: set}
		}
		def.Integrations[slot] = IntegrationSlot{Kind: s.Kind, On: on}
	}
	if _, err := def.Check(); err == nil {
		t.Fatal("an inbound mapping into replied_at was accepted")
	}
}

func TestARunNamingAnotherScopeIsOutdatedBeforeItsFieldsAreChecked(t *testing.T) {
	full := inboxTemplate(t).Definition
	wide := withoutSending(full)
	wide.Actions = map[string]Action{}
	for name, a := range full.Actions {
		if name == "suggest_reply" {
			a.Writes = []string{"suggested_reply", "status"}
		}
		wide.Actions[name] = a
	}
	other := suggestScopedTo(wide, "suggested_reply", "reply")
	for name, order := range map[string][]Definition{
		"the listed release is narrower":     {full, wide},
		"the live release is narrower":       {wide, full},
		"same count, different named fields": {other, wide},
	} {
		t.Run(name, func(t *testing.T) {
			x := newInboxWorld(t)
			x.publishDefinition(order[0])
			listed := x.app.Live.Number
			x.publishDefinition(order[1])
			id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
			act := action(x.app, "suggest_reply", map[string]any{"id": id, "suggested_reply": "We open at 9.", "status": "closed"})
			act.Release = &listed
			rec := x.alice.do(http.MethodPost, appPath(x.shared, x.app.ID, "/actions"), act)
			if rec.Code != http.StatusConflict || code(t, rec) != string(apierr.CodeAppReleaseOutdated) {
				t.Fatalf("a run from release %d under live %d: %d %s", listed, x.app.Live.Number, rec.Code, rec.Body.String())
			}
			if d := x.rowData(x.app, id); d["status"] != "new" || d["suggested_reply"] != nil {
				t.Fatalf("the record: %v", d)
			}
			if x.effects() != 0 || x.operations() != 0 {
				t.Fatal("a refused run stored an entry or an operation")
			}
		})
	}
}

func suggestScopedTo(def Definition, writes ...string) Definition {
	out := def
	out.Actions = map[string]Action{}
	for name, a := range def.Actions {
		if name == "suggest_reply" {
			a.Writes = writes
		}
		out.Actions[name] = a
	}
	return out
}

func TestARunNamingAReleaseWithTheSameWritesIsRefusedForItsField(t *testing.T) {
	full := inboxTemplate(t).Definition
	both := suggestScopedTo(withoutSending(full), "suggested_reply", "status")
	reversed := suggestScopedTo(withoutSending(full), "status", "suggested_reply")
	for name, order := range map[string][]Definition{
		"the same list":                      {full, withoutSending(full)},
		"the same fields in another order":   {both, reversed},
		"the same fields reordered, flipped": {reversed, both},
	} {
		t.Run(name, func(t *testing.T) {
			x := newInboxWorld(t)
			x.publishDefinition(order[0])
			listed := x.app.Live.Number
			x.publishDefinition(order[1])
			id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
			act := action(x.app, "suggest_reply", map[string]any{"id": id, "suggested_reply": "We open at 9.", "reply": "Typed by the agent."})
			act.Release = &listed
			rec := x.alice.do(http.MethodPost, appPath(x.shared, x.app.ID, "/actions"), act)
			if rec.Code != http.StatusUnprocessableEntity || code(t, rec) != string(apierr.CodeAppActionFieldOutsideScope) {
				t.Fatalf("a run from release %d under live %d: %d %s", listed, x.app.Live.Number, rec.Code, rec.Body.String())
			}
			if d := x.rowData(x.app, id); d["reply"] != nil || d["suggested_reply"] != nil {
				t.Fatalf("the record: %v", d)
			}
		})
	}
}

func TestAnInvalidValueUnderAnotherScopeIsRefusedForTheValueNotOutdated(t *testing.T) {
	full := inboxTemplate(t).Definition
	wide := suggestScopedTo(withoutSending(full), "suggested_reply", "status")
	for name, order := range map[string][]Definition{"the listed release is narrower": {full, wide}, "the live release is narrower": {wide, full}} {
		t.Run(name, func(t *testing.T) {
			x := newInboxWorld(t)
			x.publishDefinition(order[0])
			listed := x.app.Live.Number
			x.publishDefinition(order[1])
			id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
			act := action(x.app, "suggest_reply", map[string]any{"id": id, "suggested_reply": 42})
			act.Release = &listed
			rec := x.alice.do(http.MethodPost, appPath(x.shared, x.app.ID, "/actions"), act)
			if rec.Code != http.StatusUnprocessableEntity || code(t, rec) == string(apierr.CodeAppReleaseOutdated) {
				t.Fatalf("a run from release %d under live %d: %d %s", listed, x.app.Live.Number, rec.Code, rec.Body.String())
			}
			if d := x.rowData(x.app, id); d["suggested_reply"] != nil {
				t.Fatalf("the record: %v", d)
			}
		})
	}
}
