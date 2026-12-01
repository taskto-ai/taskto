package integrations

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func verifyMercadoPagoNotice(r *http.Request, secrets WebhookSecrets, now time.Time) (string, error) {
	values := r.Header.Values("X-Signature")
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return "", errMalformedHeader
	}
	ids := query["data.id"]
	requests := r.Header.Values("X-Request-Id")
	if len(values) != 1 || len(values[0]) > maxSignatureHeader || len(ids) != 1 || !digitsRe.MatchString(ids[0]) || len(ids[0]) > 64 || len(requests) > 1 {
		return "", errMalformedHeader
	}
	requestID := ""
	if len(requests) == 1 {
		requestID = strings.TrimSpace(requests[0])
	}
	if len(requestID) > 256 || strings.ContainsAny(requestID, ";\r\n") {
		return "", errMalformedHeader
	}
	var stamp, signature string
	var stampSeen, signatureSeen bool
	parts := strings.Split(values[0], ",")
	if len(parts) > maxSignatureEntries {
		return "", errMalformedHeader
	}
	for _, part := range parts {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "ts":
			if stampSeen {
				return "", errMalformedHeader
			}
			stampSeen = true
			stamp = strings.TrimSpace(v)
		case "v1":
			if signatureSeen {
				return "", errMalformedHeader
			}
			signatureSeen = true
			signature = strings.TrimSpace(v)
		}
	}
	if !digitsRe.MatchString(stamp) || len(stamp) > 13 {
		return "", errMalformedHeader
	}
	n, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return "", errMalformedHeader
	}
	got, err := hex.DecodeString(signature)
	if err != nil || len(got) != sha256.Size {
		return "", errMalformedHeader
	}
	manifest := "id:" + ids[0] + ";"
	if requestID != "" {
		manifest += "request-id:" + requestID + ";"
	}
	manifest += "ts:" + stamp + ";"
	keys := [verifyKeys][]byte{verifyPad, verifyPad}
	real := 0
	for _, secret := range []Secret{secrets.Current, secrets.Previous} {
		if secret != "" {
			keys[real] = []byte(secret.Reveal())
			real++
		}
	}
	match := false
	for i, key := range keys {
		if macHook != nil {
			macHook()
		}
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(manifest))
		if hmac.Equal(mac.Sum(nil), got) && i < real {
			match = true
		}
	}
	if real == 0 {
		return "", errNoSecret
	}
	if !match {
		return "", errBadSignature
	}
	at := time.Unix(n, 0)
	if len(stamp) > 10 {
		at = time.UnixMilli(n)
	}
	if age := now.Sub(at); age > StripeTolerance || age < -StripeTolerance {
		return "", errStaleTimestamp
	}
	return ids[0], nil
}
