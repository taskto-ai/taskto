package integrations

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMercadoPagoNotice(t *testing.T) {
	now := time.Unix(1700000000, 0)
	sign := func(stamp, requestID, secret string) string {
		manifest := "id:123;"
		if requestID != "" {
			manifest += "request-id:" + requestID + ";"
		}
		manifest += "ts:" + stamp + ";"
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(manifest))
		return "ts=" + stamp + ",v1=" + hex.EncodeToString(mac.Sum(nil))
	}
	for _, tc := range []struct {
		name, stamp, requestID, key string
		secrets                     WebhookSecrets
		want                        error
	}{
		{"seconds", "1700000000", "request", "secret", WebhookSecrets{Current: "secret"}, nil},
		{"milliseconds", "1700000000000", "", "secret", WebhookSecrets{Current: "secret"}, nil},
		{"previous", "1700000000", "request", "old", WebhookSecrets{Current: "new", Previous: "old"}, nil},
		{"wrong key", "1700000000", "request", "other", WebhookSecrets{Current: "secret"}, errBadSignature},
		{"missing secret", "1700000000", "request", "secret", WebhookSecrets{}, errNoSecret},
		{"old", "1699999699", "request", "secret", WebhookSecrets{Current: "secret"}, errStaleTimestamp},
		{"future", "1700000301", "request", "secret", WebhookSecrets{Current: "secret"}, errStaleTimestamp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/?data.id=123", strings.NewReader(`{"status":"approved"}`))
			r.Header.Set("X-Signature", sign(tc.stamp, tc.requestID, tc.key))
			if tc.requestID != "" {
				r.Header.Set("X-Request-Id", tc.requestID)
			}
			calls := 0
			macHook = func() { calls++ }
			defer func() { macHook = nil }()
			id, err := verifyMercadoPagoNotice(r, tc.secrets, now)
			if !errors.Is(err, tc.want) || (err == nil && id != "123") || calls != 2 {
				t.Fatalf("id=%q err=%v MACs=%d", id, err, calls)
			}
		})
	}
	t.Run("ambiguous input", func(t *testing.T) {
		for _, query := range []string{"?data.id=123&data.id=456", "?data.id=123&data.id=%ZZ", "?data.id=abc", ""} {
			r := httptest.NewRequest("POST", "/"+query, nil)
			r.Header.Set("X-Signature", sign(fmt.Sprint(now.Unix()), "", "secret"))
			if _, err := verifyMercadoPagoNotice(r, WebhookSecrets{Current: "secret"}, now); !errors.Is(err, errMalformedHeader) {
				t.Fatalf("%s: %v", query, err)
			}
		}
	})
	t.Run("empty duplicate signature fields", func(t *testing.T) {
		for _, prefix := range []string{"ts=,", "v1=,"} {
			r := httptest.NewRequest("POST", "/?data.id=123", nil)
			r.Header.Set("X-Signature", prefix+sign(fmt.Sprint(now.Unix()), "", "secret"))
			if _, err := verifyMercadoPagoNotice(r, WebhookSecrets{Current: "secret"}, now); !errors.Is(err, errMalformedHeader) {
				t.Fatalf("%s: %v", prefix, err)
			}
		}
	})
}
