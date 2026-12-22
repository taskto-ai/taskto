package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/msgsend"
)

const inboxContractHash = "4d3ab56f48fedb7bc28a189a0f5a8c5ebc5afba6478383fa35842d8232e4df3b"

func inboxTemplate(t *testing.T) Template {
	t.Helper()
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range all {
		if tpl.ID == "inbox" {
			return tpl
		}
	}
	t.Fatal("no inbox template")
	return Template{}
}

type replySender struct {
	mu       sync.Mutex
	requests []msgsend.Request
}

func (r *replySender) SendMessage(_ context.Context, req msgsend.Request) (msgsend.Sent, error) {
	if req.Channel == inbound.ChannelInstagram {
		return msgsend.Sent{}, &msgsend.Error{Code: apierr.CodeIntegrationInstagramReply, Definite: true}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req)
	return msgsend.Sent{ProviderID: fmt.Sprintf("accepted-%d", len(r.requests))}, nil
}

func (r *replySender) ReplyChannels(context.Context, *sql.Tx, int64, int64, int64) ([]string, error) {
	return []string{inbound.ChannelWhatsApp}, nil
}

func (r *replySender) calls() []msgsend.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.requests)
}

type inboxWorld struct {
	*inv
	app         App
	integration int64
	sender      *replySender
	received    int
}

func newInboxWorld(t *testing.T) *inboxWorld {
	t.Helper()
	w := newWorld(t)
	sender := &replySender{}
	p := w.e.s.platform
	p.ProviderKinds = func(provider string) []string {
		if provider == "mailbox" {
			return []string{KindMessages}
		}
		return nil
	}
	p.Messages = sender
	w.e.s.WithPlatform(p)
	i := &inv{world: w}
	x := &inboxWorld{inv: i, sender: sender}
	x.integration = i.integration(w.ws, "mailbox", "business")
	i.allow(x.integration, w.shared)
	x.app = w.mustInstall(w.alice, w.shared, "inbox", nil)
	return x
}

func (x *inboxWorld) approveAndPublish() {
	x.e.t.Helper()
	st := x.status(x.alice, x.shared, x.app)
	if len(st.Slots) != 1 || st.Slots[0].Slot != "messages" || st.Slots[0].ContractHash != inboxContractHash {
		x.e.t.Fatalf("slots = %+v", st.Slots)
	}
	reqRec := x.request(x.alice, x.shared, x.app, "messages", st.Slots[0].ContractHash)
	expect(x.e.t, reqRec, http.StatusOK)
	expect(x.e.t, x.approve(x.owner, decode[IntegrationApproval](x.e.t, reqRec).ID, x.integration), http.StatusOK)
	expect(x.e.t, x.tryPublish(x.alice, x.shared, x.view(x.alice, x.shared, x.app)), http.StatusOK)
	x.app = x.view(x.alice, x.shared, x.app)
}

func (x *inboxWorld) publishDefinition(def Definition) {
	x.e.t.Helper()
	app := x.view(x.alice, x.shared, x.app)
	expect(x.e.t, x.alice.do(http.MethodPatch, appPath(x.shared, app.ID, ""), map[string]any{"version": app.Version, "definition": def}), http.StatusOK)
	st := x.status(x.alice, x.shared, x.app)
	if st.Slots[0].Status != ApprovalApproved {
		reqRec := x.request(x.alice, x.shared, x.app, "messages", st.Slots[0].ContractHash)
		expect(x.e.t, reqRec, http.StatusOK)
		expect(x.e.t, x.approve(x.owner, decode[IntegrationApproval](x.e.t, reqRec).ID, x.integration), http.StatusOK)
	}
	expect(x.e.t, x.tryPublish(x.alice, x.shared, x.view(x.alice, x.shared, x.app)), http.StatusOK)
	x.app = x.view(x.alice, x.shared, x.app)
}

func withoutSending(def Definition) Definition {
	actions := map[string]Action{}
	for name, a := range def.Actions {
		a.Effects = nil
		actions[name] = a
	}
	def.Actions = actions
	return def
}

func TestAnAgentIsRefusedWhicheverReleaseHasTheSendingAction(t *testing.T) {
	full := inboxTemplate(t).Definition
	plain := withoutSending(full)
	for name, order := range map[string][]Definition{"the live release sends": {plain, full}, "the listed release sends": {full, plain}} {
		t.Run(name, func(t *testing.T) {
			x := newInboxWorld(t)
			x.publishDefinition(order[0])
			listed := x.app.Live.Number
			x.publishDefinition(order[1])
			id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
			effects, ops := x.effects(), x.operations()
			_, err := x.e.s.RunAction(context.Background(), Actor{UserID: x.alice.id, Agent: true}, x.shared.ID, x.app.ID, ActionRun{
				Action: "send_reply", ExpectedRelease: listed, Context: map[string]any{"id": float64(id), "reply": "Hi", "status": "reply_queued"}})
			if got, _, ok := InvalidCode(err); !ok || got != apierr.CodeAppActionNeedsPerson {
				t.Fatalf("an agent's send_reply from release %d (live %d): %v", listed, x.app.Live.Number, err)
			}
			if x.effects() != effects || x.operations() != ops {
				t.Fatal("a refused send stored an entry or an operation")
			}
			x.work()
			if len(x.sender.calls()) != 0 {
				t.Fatalf("the sender was called: %+v", x.sender.calls())
			}
		})
	}
}

func (x *inboxWorld) receive(channel, from, body string) int64 {
	x.e.t.Helper()
	x.received++
	res, err := x.e.s.WriteMessage(context.Background(), inbound.Write{
		WorkspaceID: x.ws, IntegrationID: x.integration, AppID: x.app.ID, Slot: "messages", MessageID: int64(x.received),
		Message: inbound.Message{
			ProviderID: fmt.Sprintf("message-%d", x.received), Channel: channel, ThreadKey: "thread", FromAddress: from,
			FromName: "Ana", Body: body, OccurredAt: time.Date(2030, 3, 1, 12, 0, 0, 0, time.UTC),
		},
		ReceivedAt: time.Date(2030, 3, 1, 12, 5, 0, 0, time.UTC),
	})
	if err != nil || !res.Written {
		x.e.t.Fatalf("receive = %+v, %v", res, err)
	}
	return res.RecordID
}

func (x *inboxWorld) send(id int64, reply string) int {
	x.e.t.Helper()
	return x.act(x.alice, x.shared, x.app, "send_reply",
		map[string]any{"id": id, "reply": reply, "status": "reply_queued"}, nil).Code
}

func (x *inboxWorld) work() { x.e.s.drain(context.Background()) }

func (x *inboxWorld) effects() int {
	return x.count(`SELECT count(*) FROM app_effects WHERE app_id = ?`, x.app.ID)
}

func (x *inboxWorld) operations() int {
	return x.count(`SELECT count(*) FROM app_operations WHERE app_id = ?`, x.app.ID)
}

func TestTheInboxTemplateDeclaresOneMessagesSlotAndPromisesNoEmail(t *testing.T) {
	tpl := inboxTemplate(t)
	def := tpl.Definition
	if len(def.Integrations) != 1 || def.Integrations["messages"].Kind != KindMessages {
		t.Fatalf("integrations = %+v", def.Integrations)
	}
	if tpl.RecommendedSpace != "shared" || tpl.Roles == nil ||
		!slices.Equal(tpl.Roles.Installer, []access.AppRole{access.AppBuilder, access.AppPublisher, access.AppDataManager}) ||
		!slices.Equal(tpl.Roles.Members, []access.AppRole{access.AppDataManager}) {
		t.Fatalf("space %q, roles %+v", tpl.RecommendedSpace, tpl.Roles)
	}
	raw := strings.ToLower(mustJSON(t, tpl))
	for _, word := range []string{"meta", "graph", "http", "token", "secret", "webhook", "integration_id", "email"} {
		if strings.Contains(raw, word) {
			t.Errorf("the template names %q", word)
		}
	}
	channel, _ := def.Collection.field("channel")
	if !slices.Equal(channel.Options, []string{inbound.ChannelWhatsApp, inbound.ChannelInstagram}) {
		t.Fatalf("channels = %v", channel.Options)
	}
	for name, action := range def.Actions {
		if (name == "send_reply") != (len(action.Effects) == 1 && action.Effects[0].Kind == EffectSendMessage) || len(action.Effects) > 1 {
			t.Errorf("%s has effects %+v: only send_reply sends", name, action.Effects)
		}
	}
	gated := false
	for _, c := range def.Screens[1].Components {
		var gate struct {
			ID    string `json:"id"`
			When  Rule   `json:"when"`
			Child string `json:"child"`
		}
		if err := json.Unmarshal(c, &gate); err != nil {
			t.Fatal(err)
		}
		if gate.ID == "detail-send-when" {
			gated = gate.When.Field == "channel" && gate.When.Op == OpEq && gate.When.Value == inbound.ChannelWhatsApp && gate.Child == "detail-send"
		}
	}
	if !gated {
		t.Fatal("the send button is not shown for WhatsApp messages only")
	}

	contract := def.contract("messages")
	if !slices.Equal(contract.Operations, []string{"receive", "send"}) ||
		!slices.Equal(contract.Sends, []string{"channel", "from_address", "reply"}) ||
		!slices.Equal(contract.Events, []string{EventMessageReceived}) ||
		len(contract.Messages) != 1 || contract.Messages[0].Action != "send_reply" || contract.Messages[0].ToField != "from_address" ||
		contract.Messages[0].SentAtField != "replied_at" || contract.Messages[0].MaxLength != 4096 {
		t.Fatalf("the contract: %+v", contract)
	}
	var writes []string
	for _, w := range contract.Writes {
		writes = append(writes, w.Field)
	}
	for _, w := range contract.Writes {
		if w.Field == "replied_at" && (!slices.Equal(w.From, []string{"message.sent_at"}) || len(w.Values) != 0) {
			t.Fatalf("replied_at is written by more than the send's completion: %+v", w)
		}
	}
	want := []string{"attachment_count", "body", "channel", "from_address", "from_name", "received_at", "replied_at", "status", "subject", "thread_key"}
	if !slices.Equal(writes, want) {
		t.Fatalf("writes = %v, want %v", writes, want)
	}
	if len(contract.Truncates) != 1 || contract.Truncates[0].Field != "body" || contract.Truncates[0].MaxLength != 10000 {
		t.Fatalf("truncates = %+v", contract.Truncates)
	}
	if got := contract.Hash(); got != inboxContractHash {
		t.Fatalf("the contract's hash is %s: if the change is intended, pin it in inboxContractHash", got)
	}
}

func TestAnInboxInstallBindsNothingAndCannotPublishUntilApproved(t *testing.T) {
	x := newInboxWorld(t)
	if x.app.Live != nil || x.app.Rows != 0 {
		t.Fatalf("installed = %+v", x.app)
	}
	for _, table := range []string{"app_integration_approvals", "app_effects", "app_message_receipts"} {
		if got := x.tableCount(table); got != 0 {
			t.Errorf("%s has %d rows after installing", table, got)
		}
	}
	if got := x.count(`SELECT count(*) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, x.app.ID); got != 0 {
		t.Errorf("the copy has %d records", got)
	}
	rec := x.tryPublish(x.alice, x.shared, x.view(x.alice, x.shared, x.app))
	expect(t, rec, http.StatusConflict)
	if code(t, rec) != string(apierr.CodeAppIntegrationUnapproved) {
		t.Fatalf("publishing an unbound copy: %s", rec.Body.String())
	}
	expect(t, x.bob.do(http.MethodPost, installPath(x.alicePrivate, "inbox"), map[string]any{}), http.StatusNotFound)
}

func TestAReplyGoesOnceToTheNumberTheMessageCameFromAndNeverOnAnEdit(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	if d := x.rowData(x.app, id); d["status"] != "new" || d["suggested_reply"] != nil || d["replied_at"] != nil {
		t.Fatalf("a new message: %v", d)
	}

	if status := x.send(id, "Yes, from 9 to 5."); status != http.StatusOK {
		t.Fatalf("send_reply: %d", status)
	}
	x.work()
	calls := x.sender.calls()
	if len(calls) != 1 || calls[0].To != "15551230000" || calls[0].Channel != inbound.ChannelWhatsApp || calls[0].Text != "Yes, from 9 to 5." {
		t.Fatalf("calls = %+v", calls)
	}
	d := x.rowData(x.app, id)
	if d["status"] != "reply_queued" || d["reply"] != "Yes, from 9 to 5." || d["replied_at"] == nil {
		t.Fatalf("after the send: %v", d)
	}

	effects := x.effects()
	if status := x.send(id, "Yes, from 9 to 5."); status != http.StatusOK {
		t.Fatalf("the same press again: %d", status)
	}
	x.work()
	if len(x.sender.calls()) != 1 || x.effects() != effects {
		t.Fatalf("a second press with nothing changed sent %d times and queued %d entries", len(x.sender.calls()), x.effects()-effects)
	}

	edited := x.receive(inbound.ChannelWhatsApp, "15551230001", "Hello")
	if _, err := x.e.db.Exec(`UPDATE records SET data = json_set(data, '$.from_address', '15559990000') WHERE id = ?`, edited); err != nil {
		t.Fatal(err)
	}
	if status := x.send(edited, "Hi"); status != http.StatusOK {
		t.Fatalf("send on an edited address: %d", status)
	}
	x.work()
	if len(x.sender.calls()) != 1 {
		t.Fatalf("a record whose address was edited sent to %+v", x.sender.calls())
	}
	if n := x.count(`SELECT count(*) FROM app_effects WHERE app_id = ? AND record_id = ? AND state = 'failed' AND error_code = ?`,
		x.app.ID, edited, string(apierr.CodeIntegrationMessageRefused)); n != 1 {
		t.Fatalf("%d refused entries for the edited record", n)
	}
	if d := x.rowData(x.app, edited); d["replied_at"] != nil {
		t.Fatalf("a refused reply was stamped as sent: %v", d)
	}

	instagram := x.receive(inbound.ChannelInstagram, "ig-user-1", "Hello there")
	if status := x.send(instagram, "Hi"); status != http.StatusOK {
		t.Fatalf("send on an Instagram message: %d", status)
	}
	x.work()
	if len(x.sender.calls()) != 1 {
		t.Fatalf("an Instagram message was accepted: %+v", x.sender.calls())
	}
	if n := x.count(`SELECT count(*) FROM app_effects WHERE app_id = ? AND record_id = ? AND state = 'failed' AND error_code = ?`,
		x.app.ID, instagram, string(apierr.CodeIntegrationInstagramReply)); n != 1 {
		t.Fatalf("%d entries of the Instagram message failed with %s", n, apierr.CodeIntegrationInstagramReply)
	}
	if d := x.rowData(x.app, instagram); d["replied_at"] != nil {
		t.Fatalf("an Instagram reply was stamped as sent: %v", d)
	}
}

func TestAnAgentSuggestsAReplyButNeverSendsOne(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	agent := Actor{UserID: x.alice.id, Agent: true}
	run := func(name string, ctx map[string]any) (ActionResult, error) {
		return x.e.s.RunAction(context.Background(), agent, x.shared.ID, x.app.ID,
			ActionRun{Action: name, Context: ctx, ExpectedRelease: x.app.Live.Number})
	}

	res, err := run("suggest_reply", map[string]any{"id": float64(id), "suggested_reply": "We open at 9."})
	if err != nil || !res.Changed || res.EffectsQueued != 0 {
		t.Fatalf("suggest_reply = %+v, %v", res, err)
	}
	d := x.rowData(x.app, id)
	if d["suggested_reply"] != "We open at 9." || d["reply"] != nil || d["status"] != "new" || d["replied_at"] != nil {
		t.Fatalf("after a suggestion: %v", d)
	}

	rows, effects, ops := x.count(`SELECT version FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE app_id IS NOT NULL AND name = 'records') AND id = ?`, id), x.effects(), x.operations()
	_, err = run("send_reply", map[string]any{"id": float64(id), "reply": "We open at 9.", "status": "reply_queued"})
	if got, _, ok := InvalidCode(err); !ok || got != apierr.CodeAppActionNeedsPerson {
		t.Fatalf("an agent's send_reply: %v", err)
	}
	if x.count(`SELECT version FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE app_id IS NOT NULL AND name = 'records') AND id = ?`, id) != rows || x.effects() != effects || x.operations() != ops {
		t.Fatal("a refused send changed the record, queued an entry or stored an operation")
	}
	x.work()
	if len(x.sender.calls()) != 0 {
		t.Fatalf("the agent's send reached the sender: %+v", x.sender.calls())
	}

	list, err := x.e.s.Actions(context.Background(), agent, x.shared.ID, x.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for _, a := range list.Actions {
		allowed[a.Name] = a.Allowed
	}
	if allowed["send_reply"] || !allowed["suggest_reply"] {
		t.Fatalf("the agent is offered %v", allowed)
	}
	own, err := x.e.s.Actions(context.Background(), Actor{UserID: x.alice.id}, x.shared.ID, x.app.ID)
	if err != nil || !slices.ContainsFunc(own.Actions, func(a ActionInfo) bool { return a.Name == "send_reply" && a.Allowed }) {
		t.Fatalf("a person is not offered send_reply: %+v, %v", own, err)
	}

	token := x.alice.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", x.ws), map[string]any{"name": "laptop"})
	expect(t, token, http.StatusCreated)
	bearer := map[string]string{"Authorization": "Bearer " + decode[struct{ Token string }](t, token).Token}
	for _, release := range []*int64{nil, &x.app.Live.Number} {
		act := action(x.app, "send_reply", map[string]any{"id": id, "reply": "We open at 9.", "status": "reply_queued"})
		act.Release = release
		rec := x.alice.doWith(bearer, http.MethodPost, appPath(x.shared, x.app.ID, "/actions"), act)
		if rec.Code != http.StatusUnprocessableEntity || code(t, rec) != string(apierr.CodeAppActionNeedsPerson) {
			t.Fatalf("a token's send_reply (release %v): %d %s", release, rec.Code, rec.Body.String())
		}
	}
	if x.effects() != effects || x.operations() != ops {
		t.Fatal("a token's refused send stored an entry or an operation")
	}

	if status := x.send(id, "We open at 9."); status != http.StatusOK {
		t.Fatalf("the person's send: %d", status)
	}
	x.work()
	if calls := x.sender.calls(); len(calls) != 1 || calls[0].To != "15551230000" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestAnAgentMayNotRunASendingActionOfEitherReleaseItNames(t *testing.T) {
	sends := Definition{Actions: map[string]Action{"reply": {Kind: ActionUpdate, Effects: []Effect{{Kind: EffectSendMessage}}}}}
	plain := Definition{Actions: map[string]Action{"reply": {Kind: ActionUpdate}}}
	for name, defs := range map[string][]Definition{"live sends": {plain, sends}, "listed release sends": {sends, plain}, "both send": {sends, sends}} {
		err := agentMayRun("reply", defs...)
		if got, _, ok := InvalidCode(err); !ok || got != apierr.CodeAppActionNeedsPerson {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := agentMayRun("reply", plain, plain); err != nil {
		t.Fatalf("an action that sends nothing: %v", err)
	}
}

func TestAPendingSendQueuedByAnAgentNeverReachesTheSender(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	if status := x.send(id, "We open at 9."); status != http.StatusOK {
		t.Fatalf("send: %d", status)
	}
	if _, err := x.e.db.Exec(`UPDATE app_effects SET acted_by_agent = 1 WHERE app_id = ? AND record_id = ?`, x.app.ID, id); err != nil {
		t.Fatal(err)
	}
	x.work()
	if len(x.sender.calls()) != 0 {
		t.Fatalf("an entry the agent queued reached the sender: %+v", x.sender.calls())
	}
	if n := x.count(`SELECT count(*) FROM app_effects WHERE app_id = ? AND state = 'failed' AND error_code = ?`, x.app.ID, string(apierr.CodeAppActionNeedsPerson)); n != 1 {
		t.Fatalf("%d entries failed with %s", n, apierr.CodeAppActionNeedsPerson)
	}
}

func TestTheInboxIsReadByTheSpacesMembersAndByNobodyElse(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	for _, reader := range []*user{x.alice, x.bob} {
		rec := x.records(reader, x.shared, x.app)
		expect(t, rec, http.StatusOK)
		if !strings.Contains(rec.Body.String(), "Are you open today?") {
			t.Fatalf("a member of the space doesn't read the message: %s", rec.Body.String())
		}
	}
	expect(t, x.bob.do(http.MethodPost, appPath(x.shared, x.app.ID, "/actions"),
		action(x.app, "send_reply", map[string]any{"id": id, "reply": "Hi", "status": "reply_queued"})), http.StatusForbidden)
	expect(t, x.records(x.mallory, x.shared, x.app), http.StatusNotFound)
	expect(t, x.mallory.do(http.MethodPost, appPath(x.shared, x.app.ID, "/actions"),
		action(x.app, "send_reply", map[string]any{"id": id, "reply": "Hi", "status": "reply_queued"})), http.StatusNotFound)
	x.work()
	if len(x.sender.calls()) != 0 {
		t.Fatalf("a refused request sent: %+v", x.sender.calls())
	}
}
