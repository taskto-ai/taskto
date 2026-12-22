package apps

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/msgsend"
	"taskto.ai/taskto/internal/paylink"
)

type channelSender struct {
	channels []string
	err      error
	asked    int
}

func (c *channelSender) SendMessage(context.Context, msgsend.Request) (msgsend.Sent, error) {
	return msgsend.Sent{}, errors.New("not used")
}

func (c *channelSender) ReplyChannels(context.Context, *sql.Tx, int64, int64, int64) ([]string, error) {
	c.asked++
	return c.channels, c.err
}

type plainSender struct{}

func (plainSender) SendMessage(context.Context, msgsend.Request) (msgsend.Sent, error) {
	return msgsend.Sent{}, errors.New("not used")
}

func TestAReplyEffectNeedsAnIntegrationThatCanReplyOnASupportedChannelToPublishOrRollBack(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	one := b.fresh(b.alice, b.shared, b.app).Live.Number
	app := b.fresh(b.alice, b.shared, b.app)
	expect(t, b.alice.do(http.MethodPatch, appPath(b.shared, app.ID, ""), map[string]any{"version": app.Version, "definition": sendDefinition(t)}), http.StatusOK)
	status := b.status(b.alice, b.shared, b.app)
	reqRec := b.request(b.alice, b.shared, b.app, "inbox", status.Slots[0].ContractHash)
	expect(t, reqRec, http.StatusOK)
	approval := decode[IntegrationApproval](t, reqRec)
	expect(t, b.approve(b.owner, approval.ID, b.stripe), http.StatusOK)

	use := func(sender msgsend.Sender) {
		p := b.e.s.platform
		p.Messages = sender
		b.e.s.WithPlatform(p)
	}
	refused := func(rec *httptest.ResponseRecorder, what string) {
		t.Helper()
		expect(t, rec, http.StatusConflict)
		if got := code(t, rec); got != string(apierr.CodeAppReplyChannel) {
			t.Fatalf("%s: code %q", what, got)
		}
	}
	draft := func() App { return b.fresh(b.alice, b.shared, b.app) }

	use(nil)
	refused(b.tryPublish(b.alice, b.shared, draft()), "no sender registered")
	use(plainSender{})
	refused(b.tryPublish(b.alice, b.shared, draft()), "a sender that cannot name its channels")
	lister := &channelSender{}
	use(lister)
	refused(b.tryPublish(b.alice, b.shared, draft()), "no channel")
	lister.channels = []string{inbound.ChannelInstagram}
	refused(b.tryPublish(b.alice, b.shared, draft()), "a channel replies are not sent on")
	lister.channels = []string{inbound.ChannelWhatsApp, inbound.ChannelInstagram}
	refused(b.tryPublish(b.alice, b.shared, draft()), "a list with a channel replies are not sent on")
	lister.channels, lister.err = []string{inbound.ChannelWhatsApp}, errors.New("database")
	if rec := b.tryPublish(b.alice, b.shared, draft()); rec.Code == http.StatusOK {
		t.Fatalf("a failed lookup published: %s", rec.Body.String())
	}
	if draft().Live.Number != one {
		t.Fatal("a refused publish changed the live release")
	}
	lister.err = nil
	expect(t, b.tryPublish(b.alice, b.shared, draft()), http.StatusOK)
	two := draft().Live.Number
	if two == one {
		t.Fatal("the reply release is not live")
	}

	expect(t, b.tryRollback(b.alice, b.shared, draft(), one), http.StatusOK)
	lister.channels = nil
	refused(b.tryRollback(b.alice, b.shared, draft(), two), "a rollback to a reply release")
	if draft().Live.Number != one {
		t.Fatal("a refused rollback changed the live release")
	}
	lister.channels = []string{inbound.ChannelWhatsApp}
	expect(t, b.tryRollback(b.alice, b.shared, draft(), two), http.StatusOK)
	expect(t, b.tryRollback(b.alice, b.shared, draft(), one), http.StatusOK)
	lister.channels = []string{inbound.ChannelEmail}
	expect(t, b.tryRollback(b.alice, b.shared, draft(), two), http.StatusOK)

	before := lister.asked
	app = draft()
	expect(t, b.alice.do(http.MethodPatch, appPath(b.shared, app.ID, ""), map[string]any{"version": app.Version, "definition": inboxDef(t)}), http.StatusOK)
	expect(t, b.tryPublish(b.alice, b.shared, draft()), http.StatusOK)
	if lister.asked != before {
		t.Fatal("an app that sends nothing asked the integration for its channels")
	}
}

func TestThePlatformTakesBothDirectionsFromTheIntegrationService(t *testing.T) {
	var svc IntegrationService = integrationStub{}
	p := Platform{}.WithIntegrations(svc)
	if p.Payments == nil || p.Messages == nil {
		t.Fatalf("payments %v, messages %v", p.Payments, p.Messages)
	}
}

type integrationStub struct {
	paylink.Opener
	plainSender
}

func TestAReplyReleaseWhoseChannelFieldCannotHoldTheIntegrationsChannelIsRefused(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	one := b.fresh(b.alice, b.shared, b.app).Live.Number
	app := b.fresh(b.alice, b.shared, b.app)
	def := sendDefinition(t)
	for i, f := range def.Collection.Fields {
		if f.Name == "channel" {
			def.Collection.Fields[i].Options = []string{inbound.ChannelWhatsApp, inbound.ChannelInstagram}
		}
	}
	expect(t, b.alice.do(http.MethodPatch, appPath(b.shared, app.ID, ""), map[string]any{"version": app.Version, "definition": def}), http.StatusOK)
	status := b.status(b.alice, b.shared, b.app)
	approval := decode[IntegrationApproval](t, b.request(b.alice, b.shared, b.app, "inbox", status.Slots[0].ContractHash))
	expect(t, b.approve(b.owner, approval.ID, b.stripe), http.StatusOK)
	lister := &channelSender{channels: []string{inbound.ChannelEmail}}
	p := b.e.s.platform
	p.Messages = lister
	b.e.s.WithPlatform(p)
	rec := b.tryPublish(b.alice, b.shared, b.fresh(b.alice, b.shared, b.app))
	expect(t, rec, http.StatusConflict)
	if got := code(t, rec); got != string(apierr.CodeAppReplyChannel) {
		t.Fatalf("code %q", got)
	}
	lister.channels = []string{inbound.ChannelWhatsApp}
	expect(t, b.tryPublish(b.alice, b.shared, b.fresh(b.alice, b.shared, b.app)), http.StatusOK)
	two := b.fresh(b.alice, b.shared, b.app).Live.Number
	expect(t, b.tryRollback(b.alice, b.shared, b.fresh(b.alice, b.shared, b.app), one), http.StatusOK)
	lister.channels = []string{inbound.ChannelEmail}
	rolled := b.tryRollback(b.alice, b.shared, b.fresh(b.alice, b.shared, b.app), two)
	expect(t, rolled, http.StatusConflict)
	if got := code(t, rolled); got != string(apierr.CodeAppReplyChannel) {
		t.Fatalf("rollback code %q", got)
	}
	text := b.fresh(b.alice, b.shared, b.app)
	for i, f := range def.Collection.Fields {
		if f.Name == "channel" {
			def.Collection.Fields[i] = Field{Name: "channel", Type: TypeString, MaxLength: 16, Required: true}
		}
	}
	expect(t, b.alice.do(http.MethodPatch, appPath(b.shared, text.ID, ""), map[string]any{"version": text.Version, "definition": def}), http.StatusOK)
	again := b.status(b.alice, b.shared, b.app)
	next := decode[IntegrationApproval](t, b.request(b.alice, b.shared, b.app, "inbox", again.Slots[0].ContractHash))
	expect(t, b.approve(b.owner, next.ID, b.stripe), http.StatusOK)
	lister.channels = []string{"sms"}
	refusedAgain := b.tryPublish(b.alice, b.shared, b.fresh(b.alice, b.shared, b.app))
	expect(t, refusedAgain, http.StatusConflict)
	if got := code(t, refusedAgain); got != string(apierr.CodeAppReplyChannel) {
		t.Fatalf("a channel replies are not sent on: code %q", got)
	}
	lister.channels = []string{inbound.ChannelEmail}
	expect(t, b.tryPublish(b.alice, b.shared, b.fresh(b.alice, b.shared, b.app)), http.StatusOK)
	more := b.fresh(b.alice, b.shared, b.app)
	for i, f := range def.Collection.Fields {
		if f.Name == "channel" {
			def.Collection.Fields[i].MaxLength = 20
		}
	}
	expect(t, b.alice.do(http.MethodPatch, appPath(b.shared, more.ID, ""), map[string]any{"version": more.Version, "definition": def}), http.StatusOK)
	changed := b.status(b.alice, b.shared, b.app)
	last := decode[IntegrationApproval](t, b.request(b.alice, b.shared, b.app, "inbox", changed.Slots[0].ContractHash))
	expect(t, b.approve(b.owner, last.ID, b.stripe), http.StatusOK)
	lister.channels = []string{"sms"}
	other := b.tryPublish(b.alice, b.shared, b.fresh(b.alice, b.shared, b.app))
	expect(t, other, http.StatusConflict)
	if got := code(t, other); got != string(apierr.CodeAppReplyChannel) {
		t.Fatalf("a channel replies are not sent on: code %q", got)
	}
	lister.channels = []string{inbound.ChannelInstagram}
	expect(t, b.tryPublish(b.alice, b.shared, b.fresh(b.alice, b.shared, b.app)), http.StatusOK)
}
