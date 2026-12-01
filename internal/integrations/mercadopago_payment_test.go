package integrations

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMercadoPagoPaymentRead(t *testing.T) {
	response := `{"id":123,"collector_id":456,"live_mode":false,"status":"approved","external_reference":"0123456789abcdef0123456789abcdef","transaction_amount":1234567890123.45,"transaction_amount_refunded":0,"currency_id":"BRL","date_approved":"2026-12-01T12:00:00Z","date_last_updated":"2026-12-02T12:00:00Z"}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/payments/123" || r.Header.Get("Authorization") != "Bearer fake-token" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = fmt.Fprint(w, response)
	}))
	defer s.Close()
	c := &Client{http: s.Client(), testHost: strings.TrimPrefix(s.URL, "http://")}
	creds := Credentials{APIKey: Secret("fake-token"), Mode: ModeTest}
	cases := []struct {
		name, body, account string
		want                int
		failure             bool
	}{
		{"approved", response, "456", 1, false},
		{"wrong id", strings.Replace(response, `"id":123`, `"id":124`, 1), "456", 0, true},
		{"wrong account", response, "457", 0, true},
		{"wrong mode", strings.Replace(response, `"live_mode":false`, `"live_mode":true`, 1), "456", 0, true},
		{"missing mode", strings.Replace(response, `"live_mode":false,`, ``, 1), "456", 0, true},
		{"rejected", strings.Replace(response, `"approved"`, `"rejected"`, 1), "456", 0, false},
		{"fractional minor", strings.Replace(response, `1234567890123.45`, `1.001`, 1), "456", 0, false},
		{"full refund", strings.Replace(strings.Replace(response, `"approved"`, `"refunded"`, 1), `"transaction_amount_refunded":0`, `"transaction_amount_refunded":1234567890123.45`, 1), "456", 1, false},
		{"partial refund", strings.Replace(strings.Replace(response, `"approved"`, `"refunded"`, 1), `"transaction_amount_refunded":0`, `"transaction_amount_refunded":1`, 1), "456", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response = tc.body
			events, err := readMercadoPagoNotice(context.Background(), creds, c, "123", tc.account)
			if (err != nil) != tc.failure || len(events) != tc.want {
				t.Fatalf("events=%+v err=%v", events, err)
			}
			if len(events) > 0 && (events[0].AmountMinor != 123456789012345 || events[0].PaymentID != "123" || events[0].RefToken != "0123456789abcdef0123456789abcdef") {
				t.Fatalf("event=%+v", events[0])
			}
		})
	}
}

func TestMercadoPagoPaymentReadBoundaries(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(strings.Repeat("x", maxAnswer+1)))
	}))
	defer s.Close()
	c := &Client{http: s.Client(), testHost: strings.TrimPrefix(s.URL, "http://")}
	creds := Credentials{Mode: ModeTest}
	for _, id := range []string{"../123", strings.Repeat("1", 16)} {
		if _, err := readMercadoPagoNotice(context.Background(), creds, c, id, "456"); err == nil || calls != 0 {
			t.Fatalf("invalid id: err=%v calls=%d", err, calls)
		}
	}
	if _, err := readMercadoPagoNotice(context.Background(), creds, c, "123", "456"); err == nil || calls != 1 {
		t.Fatalf("oversized response: err=%v calls=%d", err, calls)
	}
	c = &Client{http: s.Client()}
	if _, err := readMercadoPagoNotice(context.Background(), creds, c, "123", "456"); err == nil || calls != 1 {
		t.Fatalf("unowned host: err=%v calls=%d", err, calls)
	}
}
