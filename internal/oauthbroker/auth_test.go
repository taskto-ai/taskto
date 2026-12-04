package oauthbroker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/brokercred"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/oauthhandoff"
)

type protectedRoute struct {
	name, method, path, body, contentType string
}

var protectedRoutes = []protectedRoute{
	{"start", "POST", "/start", "", ""},
	{"result", "POST", "/result", `{"poll":"x"}`, "application/json"},
	{"refresh", "POST", "/refresh", `{"refresh_token":"x"}`, "application/json"},
}

func twoInstances(t *testing.T) (*Instances, string, string) {
	t.Helper()
	secretA, secretB := strings.Repeat("a", 36), strings.Repeat("b", 36)
	i, err := ParseInstances([]byte("# issued by hand\nalpha " + brokercred.DigestHex(secretA) + "\n\nbeta " + brokercred.DigestHex(secretB) + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return i, "alpha." + secretA, "beta." + secretB
}

func credentialHandler(t *testing.T, i *Instances) (*Handler, *refreshingProvider, *oauthhandoff.Store) {
	t.Helper()
	store, err := oauthhandoff.New(5000, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	p := &refreshingProvider{refresh: func(context.Context, string) ([]byte, error) { return []byte(`{"access_token":"x"}`), nil }}
	return NewWithOptions(store, p, Options{Instances: i}), p, store
}

func call(h http.Handler, rt protectedRoute, remote string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(rt.method, rt.path, strings.NewReader(rt.body))
	r.RemoteAddr = remote
	if rt.contentType != "" {
		r.Header.Set("Content-Type", rt.contentType)
	}
	for _, v := range headers {
		r.Header.Add("Authorization", v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAProtectedRouteAnswersEveryRefusedCredentialTheSameWay(t *testing.T) {
	instances, alpha, beta := twoInstances(t)
	h, _, _ := credentialHandler(t, instances)
	_, alphaSecret, _ := strings.Cut(alpha, ".")
	_, betaSecret, _ := strings.Cut(beta, ".")
	digestAsSecret := brokercred.DigestHex(alphaSecret)
	refused := map[string][]string{
		"none":               nil,
		"another scheme":     {"Basic " + alpha},
		"wrong secret":       {"Bearer alpha." + betaSecret},
		"another's id":       {"Bearer beta." + alphaSecret},
		"unknown id":         {"Bearer gamma." + alphaSecret},
		"unknown id, dummy":  {"Bearer gamma." + unknownInstanceSecret},
		"two headers":        {"Bearer " + alpha, "Bearer " + alpha},
		"no id":              {"Bearer " + alphaSecret},
		"the stored digest":  {"Bearer alpha." + digestAsSecret},
		"too short a secret": {"Bearer alpha.short"},
		"padded":             {"Bearer " + alpha + " "},
		"empty":              {""},
	}
	for _, rt := range protectedRoutes {
		var first *httptest.ResponseRecorder
		for name, headers := range refused {
			w := call(h, rt, "192.0.2.1:1", headers...)
			if w.Code != 401 || w.Body.String() != "unauthorized\n" || w.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Fatalf("%s, %s: status %d body %q", rt.name, name, w.Code, w.Body.String())
			}
			if first == nil {
				first = w
			} else if fmt.Sprint(first.Header()) != fmt.Sprint(w.Header()) {
				t.Fatalf("%s, %s: headers differ from another refusal", rt.name, name)
			}
		}
		for _, ok := range []string{"Bearer " + alpha, "bearer " + beta} {
			if w := call(h, rt, "192.0.2.1:1", ok); w.Code == 401 {
				t.Fatalf("%s: a listed instance was refused", rt.name)
			}
		}
	}
}

func TestWithoutAnAllowlistEveryProtectedRouteRefuses(t *testing.T) {
	_, alpha, _ := twoInstances(t)
	for name, i := range map[string]*Instances{"nil": nil, "empty": {}} {
		h, _, _ := credentialHandler(t, i)
		for _, rt := range protectedRoutes {
			if w := call(h, rt, "192.0.2.1:1", "Bearer "+alpha); w.Code != 401 {
				t.Fatalf("%s, %s: status %d", name, rt.name, w.Code)
			}
		}
	}
	h := New(mustStore(t), &refreshingProvider{refresh: func(context.Context, string) ([]byte, error) { return nil, nil }})
	for _, rt := range protectedRoutes {
		if w := call(h, rt, "192.0.2.1:1", "Bearer "+alpha); w.Code != 401 {
			t.Fatalf("New, %s: status %d", rt.name, w.Code)
		}
	}
}

func mustStore(t *testing.T) *oauthhandoff.Store {
	t.Helper()
	s, err := oauthhandoff.New(10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTheCallbackAndUnknownRoutesNeedNoCredential(t *testing.T) {
	instances, _, _ := twoInstances(t)
	h, _, _ := credentialHandler(t, instances)
	for _, tc := range []struct {
		method, path string
		want         int
	}{{"GET", "/callback?state=nothing", 400}, {"GET", "/start", 404}, {"GET", "/refresh", 404}, {"POST", "/elsewhere", 404}} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%s %s: status %d, want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
}

func TestRefusedCredentialsUseNoAllowanceAndTouchNothing(t *testing.T) {
	instances, alpha, _ := twoInstances(t)
	totals := map[string]int{"start": StartTotalLimit, "result": resultTotalLimit, "refresh": refreshTotalLimit}
	addresses := map[string]int{"start": startAddressLimit, "result": resultAddressLimit, "refresh": refreshAddressLimit}
	for _, rt := range protectedRoutes {
		h, provider, store := credentialHandler(t, instances)
		for n := 0; n < totals[rt.name]+50; n++ {
			remote := fmt.Sprintf("198.51.%d.%d:1", n/250, n%250+1)
			if w := call(h, rt, remote, "Bearer gamma."+strings.Repeat("c", 36)); w.Code != 401 {
				t.Fatalf("%s: status %d", rt.name, w.Code)
			}
		}
		for n := 0; n < addresses[rt.name]+50; n++ {
			if w := call(h, rt, "192.0.2.9:1"); w.Code != 401 {
				t.Fatalf("%s: status %d", rt.name, w.Code)
			}
		}
		if store.Len() != 0 || provider.state != "" || provider.calls != 0 {
			t.Fatalf("%s: a refused request reached the store or the provider", rt.name)
		}
		if w := call(h, rt, "192.0.2.9:1", "Bearer "+alpha); w.Code == 401 || w.Code == 429 {
			t.Fatalf("%s: refused requests used the allowance: status %d", rt.name, w.Code)
		}
	}
}

func TestInstancesFileLinesAreCheckedAllOrNothing(t *testing.T) {
	good := "alpha " + brokercred.DigestHex(strings.Repeat("a", 36))
	other := "beta " + brokercred.DigestHex(strings.Repeat("b", 36))
	sentinel := "SENTINEL-VALUE-THAT-MUST-NOT-BE-ECHOED"
	var long strings.Builder
	for n := 0; n < 100; n++ {
		fmt.Fprintf(&long, "# %s\ninst-%d %s\n", strings.Repeat("c", 60), n, brokercred.DigestHex(fmt.Sprint("secret-", n)))
	}
	if long.Len() <= 4<<10 {
		t.Fatal("the long file must be over 4 KiB")
	}
	if i, err := ParseInstances([]byte(long.String())); err != nil || i.Len() != 100 {
		t.Fatalf("a valid long file: %v", err)
	}
	bad := map[string]string{
		"empty":                "",
		"only comments":        "# nothing\n\n",
		"bad id":               "Alpha " + brokercred.DigestHex("x") + "\n",
		"id with a dot":        "al.pha " + brokercred.DigestHex("x") + "\n",
		"id too long":          strings.Repeat("a", 41) + " " + brokercred.DigestHex("x") + "\n",
		"uppercase digest":     "alpha " + strings.ToUpper(brokercred.DigestHex("x")) + "\n",
		"short digest":         "alpha abcdef\n",
		"no digest":            "alpha\n",
		"extra field":          good + " extra\n",
		"tab":                  "alpha\t" + brokercred.DigestHex("x") + "\n",
		"carriage return":      good + "\r\n",
		"duplicate id":         good + "\n" + "alpha " + brokercred.DigestHex("y") + "\n",
		"duplicate digest":     good + "\n" + "beta " + brokercred.DigestHex(strings.Repeat("a", 36)) + "\n",
		"bad tail after valid": good + "\n" + other + "\n" + sentinel + "\n",
		"overlong tail":        good + "\n" + "gamma " + strings.Repeat("f", 5000) + "\n",
	}
	for name, content := range bad {
		i, err := ParseInstances([]byte(content))
		if err == nil || i != nil {
			t.Fatalf("%s: accepted", name)
		}
		if strings.Contains(err.Error(), sentinel) || strings.Contains(err.Error(), brokercred.DigestHex("x")) {
			t.Fatalf("%s: the error repeats the file's content: %v", name, err)
		}
	}
	var many strings.Builder
	for n := 0; n <= MaxInstances; n++ {
		fmt.Fprintf(&many, "i%d %s\n", n, brokercred.DigestHex(fmt.Sprint("s", n)))
	}
	if _, err := ParseInstances([]byte(many.String())); err == nil {
		t.Fatal("accepted more than the maximum")
	}
}

func TestTheInstancesCredentialIsNeverSentToGoogle(t *testing.T) {
	instances, alpha, _ := twoInstances(t)
	g, err := NewGoogle("https://broker.example", "client-id", "client-secret", egress.Any)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	g.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "" {
			t.Error("an Authorization header reached Google")
		}
		seen = append(seen, r.URL.String()+" "+fmt.Sprint(r.Header)+" "+string(body))
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(
			`{"access_token":"a","refresh_token":"r","token_type":"Bearer","expires_in":3600,"scope":"https://www.googleapis.com/auth/drive.readonly"}`))}, nil
	})
	h := NewWithOptions(mustStore(t), g, Options{Instances: instances})
	started := call(h, protectedRoutes[0], "192.0.2.1:1", "Bearer "+alpha)
	var out struct {
		AuthorizationURL string `json:"authorization_url"`
	}
	if started.Code != 200 || json.Unmarshal(started.Body.Bytes(), &out) != nil {
		t.Fatalf("start: %d", started.Code)
	}
	u, _ := url.Parse(out.AuthorizationURL)
	cb := newRequest("GET", "/callback?code=code&state="+u.Query().Get("state"), nil)
	cb.Header.Set("Authorization", "Bearer "+alpha)
	h.ServeHTTP(httptest.NewRecorder(), cb)
	if w := call(h, protectedRoutes[2], "192.0.2.1:1", "Bearer "+alpha); w.Code != 200 {
		t.Fatalf("refresh: %d", w.Code)
	}
	_, secret, _ := strings.Cut(alpha, ".")
	if len(seen) != 2 {
		t.Fatalf("%d requests reached Google", len(seen))
	}
	for _, s := range seen {
		if strings.Contains(s, secret) || strings.Contains(out.AuthorizationURL, secret) {
			t.Fatalf("the credential or an Authorization header reached Google: %s", s)
		}
	}
}

func TestARefusedCredentialIsCountedOnceUnderItsRouteAndNothingElseIs(t *testing.T) {
	instances, alpha, _ := twoInstances(t)
	for _, rt := range protectedRoutes {
		h, _, _ := credentialHandler(t, instances)
		for n := 0; n < 3; n++ {
			if w := call(h, rt, "192.0.2.1:1", "Bearer gamma."+strings.Repeat("c", 36)); w.Code != 401 {
				t.Fatal(w.Code)
			}
		}
		if w := call(h, rt, "192.0.2.1:1", "Bearer "+alpha); w.Code == 401 {
			t.Fatal("a listed instance was refused")
		}
		var named route
		for r := route(0); r < routeCount; r++ {
			if routeNames[r] == rt.name {
				named = r
			}
		}
		onlyCounted(t, h, named, unauthorized, 3)
	}
}
