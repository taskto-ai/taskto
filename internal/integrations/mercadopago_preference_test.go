package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMercadoPagoPreferenceCreation(t *testing.T) {
	settings := map[string]string{"country": "BR", "environment": "sandbox"}
	l := NewLink{Token: "reference", AmountMinor: 123456789012345, Currency: "BRL", Description: "Invoice", SuccessURL: "https://example.org/success", CancelURL: "https://example.org/cancel"}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/checkout/preferences" || r.Header.Get("Authorization") != "Bearer fake-token" || r.Header.Get("X-Idempotency-Key") != "" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var p mercadoPagoPreference
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
			return
		}
		if len(p.Items) != 1 || p.Items[0].UnitPrice != "1234567890123.45" || p.Items[0].Quantity != 1 || p.Items[0].Currency != "BRL" || p.ExternalReference != l.Token || p.Metadata["taskto_ref"] != l.Token || p.BackURLs.Success != l.SuccessURL || p.BackURLs.Failure != l.CancelURL || p.AutoReturn != "approved" || !p.BinaryMode || !p.Expires || p.ExpirationDateTo != "2026-12-02T12:00:00Z" || p.PaymentMethods.Installments != 1 {
			t.Errorf("unexpected preference: %+v", p)
		}
		p.ID = "123-abc"
		p.ExpirationDateTo = "2026-12-02T09:00:00.000-03:00"
		p.SandboxInitPoint = "https://sandbox.mercadopago.com.br/checkout?pref_id=123-abc"
		w.WriteHeader(http.StatusCreated)
		if err := json.NewEncoder(w).Encode(p); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	c := &Client{http: server.Client(), testHost: strings.TrimPrefix(server.URL, "http://")}
	link, err := createMercadoPagoPreference(context.Background(), Credentials{Settings: settings, APIKey: Secret("fake-token")}, c, l, now)
	if err != nil || link.ObjectID != "123-abc" {
		t.Fatalf("link = %+v, err = %v", link, err)
	}
}

func TestMercadoPagoPreferenceResponseValidation(t *testing.T) {
	l := NewLink{Token: "ref", AmountMinor: 100, Currency: "BRL"}
	settings := map[string]string{"country": "BR", "environment": "production"}
	good := mercadoPagoPreference{ID: "abc-123", ExternalReference: "ref", Metadata: map[string]string{"taskto_ref": "ref"}, Items: []mercadoPagoItem{{Quantity: 1, UnitPrice: "1.00", Currency: "BRL"}}, InitPoint: "https://www.mercadopago.com.br/checkout", BinaryMode: true, Expires: true}
	good.PaymentMethods.Installments = 1
	good.ExpirationDateTo = "2026-12-02T12:00:00Z"
	cases := []struct {
		name   string
		change func(*mercadoPagoPreference)
	}{
		{"valid", func(*mercadoPagoPreference) {}},
		{"wrong reference", func(p *mercadoPagoPreference) { p.ExternalReference = "other" }},
		{"wrong amount", func(p *mercadoPagoPreference) {
			p.Items = []mercadoPagoItem{{Quantity: 1, UnitPrice: "1.01", Currency: "BRL"}}
		}},
		{"wrong host", func(p *mercadoPagoPreference) { p.InitPoint = "https://www.mercadopago.com.br.evil.test/" }},
		{"wrong mode", func(p *mercadoPagoPreference) { p.InitPoint = "https://sandbox.mercadopago.com.br/" }},
		{"userinfo", func(p *mercadoPagoPreference) { p.InitPoint = "https://x@www.mercadopago.com.br/" }},
		{"port", func(p *mercadoPagoPreference) { p.InitPoint = "https://www.mercadopago.com.br:443/" }},
		{"bad id", func(p *mercadoPagoPreference) { p.ID = "../abc" }},
		{"wrong expiry", func(p *mercadoPagoPreference) { p.ExpirationDateTo = "2026-12-02T13:00:00Z" }},
		{"invalid expiry", func(p *mercadoPagoPreference) { p.ExpirationDateTo = "tomorrow" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := good
			tc.change(&p)
			_, ok := mercadoPagoPreferenceLink(settings, l, good, p)
			if ok != (tc.name == "valid") {
				t.Fatalf("valid = %v", ok)
			}
		})
	}
}

func TestMercadoPagoUncertainCreation(t *testing.T) {
	for _, status := range []int{400, 401, 429, 500, 201} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer s.Close()
			c := &Client{http: s.Client(), testHost: strings.TrimPrefix(s.URL, "http://")}
			_, err := createMercadoPagoPreference(context.Background(), Credentials{Settings: map[string]string{"country": "BR", "environment": "sandbox"}}, c, NewLink{Token: "ref", AmountMinor: 1, Currency: "BRL"}, time.Now())
			ce, ok := IsCall(err)
			if !ok || !ce.OutcomeUnknown || ce.NotExecuted || calls != 1 {
				t.Fatalf("error = %v, calls = %d", err, calls)
			}
		})
	}
}
