package cliworker

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestARegistrationThatWouldForgetABarIsRefusedWithItsOwnCodeAndComesBackAsItsSentinel(t *testing.T) {
	rec := httptest.NewRecorder()
	refuse(rec, fmt.Errorf("registering the census: %w", ErrTooManyBarredBoots))
	var body struct{ Code string }
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusConflict || body.Code != "too_many_barred_boots" {
		t.Fatalf("the refusal answered %d with code %q, want 409 and too_many_barred_boots", rec.Code, body.Code)
	}
	if sentinel, ok := remoteErrors[body.Code]; !ok || !errors.Is(sentinel, ErrTooManyBarredBoots) {
		t.Fatalf("the server's client reads code %q as %v, want ErrTooManyBarredBoots", body.Code, sentinel)
	}
}
