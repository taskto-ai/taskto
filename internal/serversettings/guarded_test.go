package serversettings

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/config"
)

func (w *world) proven(s *Service, actor int64, proof Proof, changes ...Change) (List, error) {
	w.t.Helper()
	tx, err := w.db.BeginTx(context.Background(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	list, finish, err := s.ApplyProven(context.Background(), tx, actor, changes, proof)
	if err != nil {
		return List{}, err
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
	finish()
	return list, nil
}

func refusal(t *testing.T, err error, kind Kind, reason Reason) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Kind != kind || e.Reason != reason {
		t.Fatalf("got %v, want kind %q reason %q", err, kind, reason)
	}
}

func viaProxy(forwarded ...string) *http.Request {
	r := httptest.NewRequest(http.MethodPatch, "/", nil)
	r.RemoteAddr = "192.0.2.10:4444"
	for _, f := range forwarded {
		r.Header.Add("X-Forwarded-For", f)
	}
	return r
}

var editableNow = []string{"trusted_proxies", "provider_egress_workspace", "provider_egress_personal", "integration_egress", "app_gallery_url", "app_gallery_key", "app_gallery_egress"}

func TestAGuardedSettingIsNotWrittenWithoutProof(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	for _, name := range editableNow {
		err := s.Update(context.Background(), w.op, []Change{Set(name, "public")})
		refusal(t, err, KindProof, "")
		_, err = s.Apply(context.Background(), w.op, []Change{Clear(name)})
		refusal(t, err, KindProof, "")
	}
	if w.rows() != 0 || w.events() != 0 {
		t.Fatalf("wrote %d rows and %d events", w.rows(), w.events())
	}
}

func TestWideningEgressNeedsTheTypedPhraseAndNarrowingDoesNot(t *testing.T) {
	steps := []struct {
		name    string
		change  Change
		phrase  string
		widened bool
		refused bool
	}{
		{"from any to public", Set("provider_egress_workspace", "public"), "", false, false},
		{"public to a private range, no phrase", Set("provider_egress_workspace", "10.0.0.0/8"), "", true, true},
		{"public to a private range, wrong phrase", Set("provider_egress_workspace", "10.0.0.0/8"), "yes", true, true},
		{"public to a private range", Set("provider_egress_workspace", "10.0.0.0/8"), EgressPhrase, true, false},
		{"the same range split in two", Set("provider_egress_workspace", "10.0.0.0/9,10.128.0.0/9"), "", false, false},
		{"a smaller range", Set("provider_egress_workspace", "10.1.0.0/16"), "", false, false},
		{"a listed name", Set("provider_egress_workspace", "10.1.0.0/16,intranet.example.org"), "", true, true},
		{"back to any by clearing", Clear("provider_egress_workspace"), "", true, true},
		{"back to any by clearing, with the phrase", Clear("provider_egress_workspace"), EgressPhrase, true, false},
	}
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	for _, tt := range steps {
		rows, events := w.rows(), w.events()
		_, err := w.proven(s, w.op, Proof{Confirm: tt.phrase}, tt.change)
		if tt.refused {
			refusal(t, err, KindConfirm, ReasonPhrase)
			if w.rows() != rows || w.events() != events {
				t.Errorf("%s: a refused change wrote", tt.name)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		var details string
		if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'server_setting_changed' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil {
			t.Fatal(err)
		}
		want := `"widened":false`
		if tt.widened {
			want = `"widened":true`
		}
		if !strings.Contains(details, want) {
			t.Errorf("%s: audit details %s, want %s", tt.name, details, want)
		}
	}
}

func TestIntegrationEgressClearsToPublicSoClearingNarrows(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	if _, err := w.proven(s, w.op, Proof{Confirm: EgressPhrase}, Set("integration_egress", "10.0.0.0/8")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.proven(s, w.op, Proof{}, Clear("integration_egress")); err != nil {
		t.Fatalf("clearing goes back to public: %v", err)
	}
	if _, err := w.proven(s, w.op, Proof{}, Set("integration_egress", "any")); err == nil {
		t.Fatal("any is wider than public")
	}
}

func TestAHostPinnedEgressIsNeverChangedWhateverTheConfirmation(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, []string{"-provider-egress-workspace", "public"}, nil))
	_, err := w.proven(s, w.op, Proof{Confirm: EgressPhrase}, Set("provider_egress_workspace", "any"))
	refusal(t, err, KindPinned, "")
	if got := find(t, s, "provider_egress_workspace"); got.Value != "public" || got.Source != SourceHost || got.Editable {
		t.Fatalf("%+v", got)
	}
	if w.rows() != 0 {
		t.Fatal("wrote a row")
	}
}

func TestAProvenWriteStillChecksTheOperatorInItsTransaction(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	for _, actor := range []int64{w.admin, w.member} {
		_, err := w.proven(s, actor, Proof{}, Set("provider_egress_workspace", "public"))
		if !errors.Is(err, ErrNotOperator) {
			t.Fatalf("actor %d: %v", actor, err)
		}
	}
	w.exec(`UPDATE users SET disabled_at = '2026-12-05T00:00:00Z' WHERE id = ?`, w.op)
	if _, err := w.proven(s, w.op, Proof{}, Set("provider_egress_workspace", "public")); !errors.Is(err, ErrNotOperator) {
		t.Fatalf("a disabled operator: %v", err)
	}
	if w.rows() != 0 || w.events() != 0 {
		t.Fatal("wrote")
	}
}

func TestAMixedBatchWithARefusedGuardedChangeWritesNothing(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "push_contact")
	if _, err := w.proven(s, w.op, Proof{}, Set("provider_egress_personal", "public")); err != nil {
		t.Fatal(err)
	}
	rows, events := w.rows(), w.events()
	_, err := w.proven(s, w.op, Proof{}, Set("push_contact", "mailto:ops@example.org"), Set("provider_egress_personal", "10.0.0.0/8"))
	refusal(t, err, KindConfirm, ReasonPhrase)
	if w.rows() != rows || w.events() != events {
		t.Fatal("a refused batch wrote")
	}
	if _, err := w.proven(s, w.op, Proof{Confirm: EgressPhrase}, Set("push_contact", "mailto:ops@example.org"), Set("provider_egress_personal", "10.0.0.0/8")); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	if w.rows() != rows+1 || w.events() != events+2 {
		t.Fatalf("%d rows, %d events", w.rows(), w.events())
	}
}

func TestTrustedProxiesNeedTheAddressTheServerWouldRead(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	set := Set("trusted_proxies", "192.0.2.0/24")

	_, err := w.proven(s, w.op, Proof{Request: viaProxy("198.51.100.7"), ConfirmAddress: "", Confirm: ProxiesPhrase}, set)
	refusal(t, err, KindConfirm, ReasonAddress)
	_, err = w.proven(s, w.op, Proof{Request: viaProxy("198.51.100.7"), ConfirmAddress: "192.0.2.10", Confirm: ProxiesPhrase}, set)
	refusal(t, err, KindConfirm, ReasonAddress)
	_, err = w.proven(s, w.op, Proof{Request: nil, ConfirmAddress: "198.51.100.7", Confirm: ProxiesPhrase}, set)
	refusal(t, err, KindConfirm, ReasonAddress)
	_, err = w.proven(s, w.op, Proof{Request: viaProxy("198.51.100.7"), ConfirmAddress: "198.51.100.7"}, set)
	refusal(t, err, KindConfirm, ReasonPhrase)
	if w.rows() != 0 || w.events() != 0 {
		t.Fatal("a refused change wrote")
	}
	if _, err := w.proven(s, w.op, Proof{Request: viaProxy("198.51.100.7"), ConfirmAddress: "198.51.100.7", Confirm: ProxiesPhrase}, set); err != nil {
		t.Fatal(err)
	}
	if w.events() != 1 {
		t.Fatalf("%d events", w.events())
	}
}

func TestATrustedPeerWithNoUsableChainIsRefused(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	set := Set("trusted_proxies", "192.0.2.0/24")
	for name, r := range map[string]*http.Request{
		"no header":        viaProxy(),
		"not an address":   viaProxy("garbage"),
		"only trusted hop": viaProxy("192.0.2.77"),
	} {
		_, err := w.proven(s, w.op, Proof{Request: r, ConfirmAddress: "192.0.2.10", Confirm: ProxiesPhrase}, set)
		if err == nil {
			t.Errorf("%s: saved", name)
			continue
		}
		refusal(t, err, KindConfirm, ReasonChain)
	}
	if w.rows() != 0 {
		t.Fatal("wrote a row")
	}
}

func TestARequestFromAnUntrustedPeerReadsThePeerAndNeedsNoChain(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	r := viaProxy("198.51.100.7")
	if _, err := w.proven(s, w.op, Proof{Request: r, ConfirmAddress: "192.0.2.10", Confirm: ProxiesPhrase}, Set("trusted_proxies", "203.0.113.0/24")); err != nil {
		t.Fatal(err)
	}
}

func TestNarrowingOrClearingTheProxiesNeedsNoPhrase(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	r := viaProxy("198.51.100.7")
	if _, err := w.proven(s, w.op, Proof{Request: r, ConfirmAddress: "198.51.100.7", Confirm: ProxiesPhrase}, Set("trusted_proxies", "192.0.2.0/24")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.proven(s, w.op, Proof{Request: r, ConfirmAddress: "198.51.100.7"}, Set("trusted_proxies", "192.0.2.10")); err != nil {
		t.Fatalf("a narrower list: %v", err)
	}
	_, err := w.proven(s, w.op, Proof{Request: r, ConfirmAddress: "198.51.100.7"}, Set("trusted_proxies", "192.0.2.10,192.0.2.0/25"))
	refusal(t, err, KindConfirm, ReasonPhrase)
	if _, err := w.proven(s, w.op, Proof{Request: r, ConfirmAddress: "192.0.2.10"}, Clear("trusted_proxies")); err != nil {
		t.Fatalf("clearing: %v", err)
	}
}

func TestClearingTheProxiesNeedsTheAddressTheServerWouldReadWithNone(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	r := viaProxy("198.51.100.7")
	if _, err := w.proven(s, w.op, Proof{Request: r, ConfirmAddress: "198.51.100.7", Confirm: ProxiesPhrase}, Set("trusted_proxies", "192.0.2.0/24")); err != nil {
		t.Fatal(err)
	}
	rows, events := w.rows(), w.events()
	for name, proof := range map[string]Proof{
		"the forwarded address of before": {Request: r, ConfirmAddress: "198.51.100.7"},
		"no address":                      {Request: r},
		"no request":                      {ConfirmAddress: "192.0.2.10"},
	} {
		_, err := w.proven(s, w.op, proof, Clear("trusted_proxies"))
		if err == nil {
			t.Errorf("%s: cleared", name)
			continue
		}
		refusal(t, err, KindConfirm, ReasonAddress)
	}
	if w.rows() != rows || w.events() != events {
		t.Fatal("a refused clear wrote")
	}
	if _, err := w.proven(s, w.op, Proof{Request: r, ConfirmAddress: "192.0.2.10"}, Clear("trusted_proxies")); err != nil {
		t.Fatal(err)
	}
}

func TestAnEquivalentUnionOfTrustedRangesDoesNotWiden(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	r := viaProxy("198.51.100.7")
	proof := Proof{Request: r, ConfirmAddress: "198.51.100.7"}
	if _, err := w.proven(s, w.op, Proof{Request: r, ConfirmAddress: "198.51.100.7", Confirm: ProxiesPhrase}, Set("trusted_proxies", "192.0.2.0/25,192.0.2.128/25")); err != nil {
		t.Fatal(err)
	}
	p, err := s.PreviewProxies(r, "192.0.2.0/24", s.build(mustRows(t, w, s)).cfg)
	if err != nil || p.Widens {
		t.Fatalf("preview: %+v %v", p, err)
	}
	if _, err := w.proven(s, w.op, proof, Set("trusted_proxies", "192.0.2.0/24")); err != nil {
		t.Fatalf("the same addresses as one range: %v", err)
	}
	_, err = w.proven(s, w.op, proof, Set("trusted_proxies", "192.0.2.0/23"))
	refusal(t, err, KindConfirm, ReasonPhrase)
	_, err = w.proven(s, w.op, proof, Set("trusted_proxies", "192.0.2.0/24,192.0.2.0/25,192.0.3.0/24"))
	refusal(t, err, KindConfirm, ReasonPhrase)
}

func TestEgressThatFillsTheGapBetweenTwoSavedRangesNeedsThePhrase(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	if _, err := w.proven(s, w.op, Proof{Confirm: EgressPhrase}, Set("provider_egress_workspace", "10.0.0.0/10,10.192.0.0/10")); err != nil {
		t.Fatal(err)
	}
	rows, events := w.rows(), w.events()
	_, err := w.proven(s, w.op, Proof{}, Set("provider_egress_workspace", "10.0.0.0/8"))
	refusal(t, err, KindConfirm, ReasonPhrase)
	if w.rows() != rows || w.events() != events {
		t.Fatal("a refused widening wrote")
	}
	if _, err := w.proven(s, w.op, Proof{Confirm: EgressPhrase}, Set("provider_egress_workspace", "10.0.0.0/8")); err != nil {
		t.Fatal(err)
	}
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'server_setting_changed' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details, `"widened":true`) {
		t.Fatalf("audit details %s", details)
	}
}

func mustRows(t *testing.T, w *world, s *Service) map[string]row {
	t.Helper()
	rows, err := readRows(context.Background(), w.db)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestThePreviewReadsTheAddressTheLimitsWouldKey(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.RemoteAddr = "[2001:db8:1:2::9]:5555"
	r.Header.Set("X-Forwarded-For", "2001:db8:aa:bb:1:2:3:4")
	p, err := s.PreviewProxies(r, "2001:db8:1:2::/64", s.host)
	if err != nil {
		t.Fatal(err)
	}
	if p.Address != "2001:db8:aa:bb:1:2:3:4" || p.LimitKey != "2001:db8:aa:bb::/64" || p.Forwarded != ForwardedRead || p.Peer != "2001:db8:1:2::9" || !p.Widens {
		t.Fatalf("%+v", p)
	}
	if p.Current != "2001:db8:1:2::9" {
		t.Fatalf("the address read now: %+v", p)
	}
	other, err := s.PreviewProxies(r, "", s.host)
	if err != nil || other.Forwarded != ForwardedIgnored || other.Address != "2001:db8:1:2::9" || other.Widens {
		t.Fatalf("%+v %v", other, err)
	}
	if _, err := s.PreviewProxies(r, "not a list", s.host); err == nil {
		t.Fatal("a bad list was previewed")
	}
}

func TestAnUnrelatedBadCombinationKeepsTheSavedNetworkRestrictions(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('provider_egress_workspace', 'public', '2026-12-05T00:00:00Z')`)
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('smtp_host', 'mail.example.org', '2026-12-05T00:00:00Z')`)
	s := w.service(host(t, nil, nil), "smtp_host")
	cfg, err := s.Overlay(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProviderEgressWorkspace != "public" || cfg.SMTPHost != "" {
		t.Fatalf("egress %q, smtp host %q", cfg.ProviderEgressWorkspace, cfg.SMTPHost)
	}
	if got := find(t, s, "provider_egress_workspace"); got.Source != SourceScreen || got.SavedIgnored {
		t.Fatalf("%+v", got)
	}
	if got := find(t, s, "smtp_host"); !got.SavedIgnored {
		t.Fatalf("%+v", got)
	}
}

func TestASavedNetworkSettingReachesTheConfigAtTheNextStartUnlessTheHostPinsItBetweenBoots(t *testing.T) {
	w := newWorld(t)
	first := w.service(host(t, nil, nil))
	if _, err := w.proven(first, w.op, Proof{Confirm: EgressPhrase},
		Set("provider_egress_workspace", "public"), Set("provider_egress_personal", "public,10.0.0.0/8"),
		Set("integration_egress", "public,hooks.example.org")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.proven(first, w.op, Proof{Confirm: ProxiesPhrase, Request: viaProxy("198.51.100.7"), ConfirmAddress: "198.51.100.7"}, Set("trusted_proxies", "192.0.2.0/24")); err != nil {
		t.Fatal(err)
	}
	if got := find(t, first, "provider_egress_workspace"); !got.PendingRestart {
		t.Fatalf("a saved value waits for the restart: %+v", got)
	}

	second := w.service(host(t, nil, nil))
	cfg, err := second.Overlay(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	workspace, personal := cfg.Egress()
	if workspace.String() != "public" || personal.String() != "public,10.0.0.0/8" || cfg.IntegrationEgressPolicy().String() != "public,hooks.example.org" || len(cfg.TrustedProxyPrefixes()) != 1 {
		t.Fatalf("%q %q %q %v", workspace, personal, cfg.IntegrationEgressPolicy(), cfg.TrustedProxyPrefixes())
	}
	if got := find(t, second, "provider_egress_workspace"); got.PendingRestart || got.Source != SourceScreen {
		t.Fatalf("after the restart: %+v", got)
	}

	pinned := w.service(host(t, []string{"-provider-egress-workspace", "any", "-trusted-proxies", "203.0.113.5"}, nil))
	cfg, err = pinned.Overlay(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	workspace, personal = cfg.Egress()
	if !workspace.IsAny() || personal.String() != "public,10.0.0.0/8" || cfg.TrustedProxies != "203.0.113.5" {
		t.Fatalf("the host's pins win, the rest stays: %q %q %q", workspace, personal, cfg.TrustedProxies)
	}
	if got := find(t, pinned, "provider_egress_workspace"); got.Source != SourceHost || got.Editable {
		t.Fatalf("%+v", got)
	}
}

func TestThePreviewRefusesTheValuesTheSaveRefuses(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	r := viaProxy("198.51.100.7")
	for name, value := range map[string]string{
		"a line break after the comma": "192.0.2.0/24,\n198.51.100.0/24",
		"a tab":                        "192.0.2.0/24,\t198.51.100.0/24",
		"a NUL":                        "192.0.2.0/24\x00",
		"more than the save takes":     strings.Repeat("192.0.2.0/24,", 400) + "192.0.2.0/24",
	} {
		_, previewErr := s.PreviewProxies(r, value, s.host)
		_, saveErr := w.proven(s, w.op, Proof{Request: r, ConfirmAddress: "192.0.2.10", Confirm: ProxiesPhrase}, Set("trusted_proxies", value))
		if previewErr == nil || saveErr == nil {
			t.Errorf("%s: preview %v, save %v", name, previewErr, saveErr)
			continue
		}
		var a, b *Error
		if !errors.As(previewErr, &a) || !errors.As(saveErr, &b) || a.Kind != b.Kind || a.Reason != b.Reason {
			t.Errorf("%s: preview %v, save %v", name, previewErr, saveErr)
		}
	}
}

func TestAProviderEgressListTheAgentRuntimeCannotReadIsRefused(t *testing.T) {
	list := func(n int) string {
		entries := make([]string, n)
		for i := range entries {
			entries[i] = fmt.Sprintf("h%d.io", i)
		}
		return strings.Join(entries, ",")
	}
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	for _, name := range []string{"provider_egress_workspace", "provider_egress_personal"} {
		_, err := w.proven(s, w.op, Proof{Confirm: EgressPhrase}, Set(name, list(257)))
		refusal(t, err, KindInvalid, ReasonRejected)
		if _, err := w.proven(s, w.op, Proof{Confirm: EgressPhrase}, Set(name, list(256))); err != nil {
			t.Fatalf("%s: 256 entries: %v", name, err)
		}
	}
	if _, err := w.proven(s, w.op, Proof{Confirm: EgressPhrase}, Set("integration_egress", list(257))); err != nil {
		t.Fatalf("the integrations' list has no such limit: %v", err)
	}
}

func TestThePreviewSaysWhenATrustedPeerSentNoUsableChain(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	for name, r := range map[string]*http.Request{
		"no header":        viaProxy(),
		"not an address":   viaProxy("garbage"),
		"only trusted hop": viaProxy("192.0.2.77"),
	} {
		p, err := s.PreviewProxies(r, "192.0.2.0/24", s.host)
		if err != nil || p.Forwarded != ForwardedUnusable || p.Peer != "192.0.2.10" {
			t.Errorf("%s: %+v %v", name, p, err)
		}
	}
	p, err := s.PreviewProxies(viaProxy("198.51.100.7"), "192.0.2.0/24", s.host)
	if err != nil || p.Forwarded != ForwardedRead {
		t.Errorf("a usable chain: %+v %v", p, err)
	}
	p, err = s.PreviewProxies(viaProxy(), "203.0.113.0/24", s.host)
	if err != nil || p.Forwarded != ForwardedIgnored {
		t.Errorf("an untrusted peer: %+v %v", p, err)
	}
}

func TestAReservedWordSpelledAsAHostNameIsRefusedAndTheSavedPolicyHolds(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	for _, name := range []string{"provider_egress_workspace", "provider_egress_personal"} {
		if _, err := w.proven(s, w.op, Proof{}, Set(name, "public")); err != nil {
			t.Fatal(err)
		}
	}
	rows, events := w.rows(), w.events()
	for _, name := range []string{"provider_egress_workspace", "provider_egress_personal"} {
		list := make([]string, 256)
		for i := range list {
			list[i] = fmt.Sprintf("h%d.io", i)
		}
		_, err := w.proven(s, w.op, Proof{Confirm: EgressPhrase}, Set(name, strings.Join(list, ",")+",any."))
		refusal(t, err, KindInvalid, ReasonRejected)
	}
	if w.rows() != rows || w.events() != events {
		t.Fatal("a refused change wrote")
	}
	cfg, err := w.service(host(t, nil, nil)).Overlay(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	workspace, personal := cfg.Egress()
	if workspace.IsAny() || personal.IsAny() || workspace.String() != "public" || personal.String() != "public" {
		t.Fatalf("after the restart: %q %q", workspace, personal)
	}
}

func TestAProvenGuardedSaveInstallsAndPublishesOnlyAfterItsCommit(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	var events []string
	s.OnApply(func(Resolved) (func(), error) {
		events = append(events, "prepare")
		return func() { events = append(events, "install") }, nil
	})
	s.Subscribe(func(config.Config) { events = append(events, "publish") })

	ctx := context.Background()
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	_, finish, err := s.ApplyProven(ctx, tx, w.op, []Change{Set("provider_egress_workspace", "public")}, Proof{Request: viaProxy()})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(events, ","); got != "prepare" {
		t.Fatalf("before the commit: %s", got)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	finish()
	if got := strings.Join(events, ","); got != "prepare,install,publish" {
		t.Fatalf("after the commit: %s", got)
	}
}

func TestTheListSaysWhichSettingsAreGuarded(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil))
	list, err := s.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	guarded := append(slices.Clone(editableNow), "disable_password_login", "paired_computers", "computer_terminals", "browser",
		"agent", "cli_workers", "terminals", "audit_log_stdout", "managed_oauth_url", "sign_in_hosts", "sign_in_host_check")
	for _, item := range list.Settings {
		if item.Guarded != slices.Contains(guarded, item.Name) {
			t.Errorf("%s: guarded %v", item.Name, item.Guarded)
		}
	}
}
