package nodes

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/auth"
)

func TestHTTPPairingAndIsolation(t *testing.T) {
	s, d := setup(t)
	for i := 1; i <= 2; i++ {
		token := fmt.Sprintf("session%d", i)
		sum := sha256.Sum256([]byte(token))
		_, err := d.Exec(`INSERT INTO sessions(token_hash,user_id,expires_at,public_id) VALUES(?,?,?,?)`, hex.EncodeToString(sum[:]), i, "2099-01-01T00:00:00Z", fmt.Sprintf("id%d", i))
		if err != nil {
			t.Fatal(err)
		}
	}
	accounts := auth.New(d, authOptions(s))
	mux := http.NewServeMux()
	s.Routes(mux, accounts)
	h := accounts.ClientAddr(mux)
	sessionCookie := func(user int) *http.Cookie {
		return &http.Cookie{
			Name: "__Host-taskto_session", Value: fmt.Sprintf("session%d", user), Path: "/",
			Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		}
	}
	request := func(method, path, body string, user int, ip string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "https://taskto.example"+path, strings.NewReader(body))
		r.RemoteAddr = ip + ":1234"
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if user != 0 {
			r.AddCookie(sessionCookie(user))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := request("POST", "/api/me/nodes/pairing", pairBody, 0, "192.0.2.1"); w.Code != 401 {
		t.Fatalf("session: %d", w.Code)
	}
	w := request("POST", "/api/me/nodes/pairing", pairBody, 1, "192.0.2.1")
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var p struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	w = request("POST", "/node/pair", fmt.Sprintf(`{"code":%q,"name":"laptop","os":"linux","version":"1"}`, p.Code), 0, "192.0.2.2")
	if w.Code != 201 {
		t.Fatalf("redeem: %d %s", w.Code, w.Body)
	}
	var n struct {
		ID         int64  `json:"node_id"`
		Credential string `json:"credential"`
		Phrase     string `json:"phrase"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &n); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/me/nodes/%d", n.ID)
	if w = request("GET", "/api/me/nodes", "", 2, "192.0.2.1"); w.Code != 200 || strings.Contains(w.Body.String(), "laptop") {
		t.Fatalf("foreign list: %d %s", w.Code, w.Body)
	}
	if w = request("POST", path+"/confirm", `{"password":"`+testPassword+`","workspaces":[]}`, 2, "192.0.2.1"); w.Code != 404 {
		t.Fatalf("foreign confirm: %d", w.Code)
	}
	if w = request("DELETE", path, "", 2, "192.0.2.1"); w.Code != 404 {
		t.Fatalf("foreign delete: %d", w.Code)
	}
	if w = request("GET", "/api/me/nodes", "", 1, "192.0.2.1"); w.Code != 200 || strings.Contains(w.Body.String(), n.Credential) || !strings.Contains(w.Body.String(), n.Phrase) {
		t.Fatalf("owner list: %d %s", w.Code, w.Body)
	}
	if w = request("POST", path+"/confirm", `{"password":"`+testPassword+`","workspaces":[2]}`, 1, "192.0.2.1"); w.Code != 404 {
		t.Fatalf("foreign workspace: %d", w.Code)
	}
	if w = request("POST", path+"/confirm", `{"password":"`+testPassword+`","workspaces":[1]}`, 1, "192.0.2.1"); w.Code != 204 {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	if node, owner, err := s.Authenticate(t.Context(), n.Credential); err != nil || node != n.ID || owner != 1 {
		t.Fatalf("confirmed credential: node %d, owner %d, error %v", node, owner, err)
	}
	if w = request("DELETE", path, "", 1, "192.0.2.1"); w.Code != 204 {
		t.Fatalf("delete: %d", w.Code)
	}
	if _, _, err := s.Authenticate(t.Context(), n.Credential); !errors.Is(err, ErrRefused) {
		t.Fatalf("want refusal for removed credential, got %v", err)
	}
	r := httptest.NewRequest("POST", "https://taskto.example/api/me/nodes/pairing", nil)
	r.AddCookie(sessionCookie(1))
	r.Header.Set("Origin", "https://other.example")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("csrf: %d", w.Code)
	}
	bad := `{"code":"invalid","name":"x"}`
	for i := 0; i < 10; i++ {
		w = request("POST", "/node/pair", bad, 0, "192.0.2.3")
		if w.Code != 404 {
			t.Fatalf("refusal %d: %d", i, w.Code)
		}
	}
	if w = request("POST", "/node/pair", bad, 0, "192.0.2.3"); w.Code != 429 {
		t.Fatalf("limit: %d", w.Code)
	}
	if w = request("POST", "/node/pair", bad, 0, "192.0.2.4"); w.Code != 404 {
		t.Fatalf("other client: %d", w.Code)
	}
	if w = request("POST", "/node/pair", `{"name":"`+strings.Repeat("x", 5000)+`"}`, 0, "192.0.2.5"); w.Code != 400 {
		t.Fatalf("body limit: %d", w.Code)
	}
	if w = request("POST", "/node/pair", `{"code":"invalid","name":"x"}`, 0, "192.0.2.6"); !bytes.Contains(w.Body.Bytes(), []byte("not_found")) {
		t.Fatalf("refusal: %s", w.Body)
	}
}
