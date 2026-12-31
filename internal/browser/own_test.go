package browser

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
)

func TestOwnCoversEveryWayToWriteTheServersAddress(t *testing.T) {
	own := append(PublicAddress("https://Tasks.Example.com"), LocalAddresses("8080")...)
	for _, raw := range []string{
		"https://tasks.example.com/", "https://TASKS.example.com./x", "https://tasks.example.com:443", "http://tasks.example.com/",
		"http://localhost:8080", "http://localhost.:8080", "http://app.localhost:8080", "http://127.0.0.1:8080/a?b", "http://127.9.8.7:8080",
		"http://[::1]:8080", "http://[0:0:0:0:0:0:0:1]:8080", "http://0.0.0.0:8080",
		"http://[::ffff:7f00:1]:8080", "http://[::ffff:127.0.0.2]:8080", "http://[::ffff:7fff:fffe]:8080", "http://[::ffff:0:0]:8080",
	} {
		if !own.CoversURL(raw) {
			t.Errorf("%s isn't covered", raw)
		}
	}
	for _, raw := range []string{
		"https://example.com", "https://other.example.com", "https://tasks.example.com:8443", "https://tasks.example.com.evil.test",
		"http://localhost:3000", "http://127.0.0.1:80", "http://notlocalhost:8080",
		"http://[::ffff:127.0.0.2]:3000", "http://[::ffff:128.0.0.1]:8080", "about:blank", "",
	} {
		if own.CoversURL(raw) {
			t.Errorf("%s is covered", raw)
		}
	}
	if wide := PublicAddress("https://münchen.example"); !wide.CoversURL("https://xn--mnchen-3ya.example/") || !wide.CoversURL("https://MÜNCHEN.example/") {
		t.Errorf("an international name: %v", wide)
	}
	for raw, want := range map[string]string{"https://tasks.example.com:0443": "443", "https://tasks.example.com:08443": "8443"} {
		padded := PublicAddress(raw)
		if _, err := ParseOwn(padded); err != nil || !padded.CoversURL("https://tasks.example.com:"+want) || !padded.CoversURL(raw) || !padded.Covers("tasks.example.com", "0"+want) || !padded.Covers("tasks.example.com", "+"+want) {
			t.Errorf("%s: %v %v", raw, padded, err)
		}
	}
	if none := PublicAddress(""); len(none) != 0 || none.CoversURL("https://example.com") || none.flags() != nil {
		t.Errorf("no public address: %v %v", none, none.flags())
	}
}

func TestAnIPv4AddressIsOwnInItsMappedFormToo(t *testing.T) {
	for _, public := range []string{"http://192.0.2.10:8080", "http://[::ffff:192.0.2.10]:8080", "http://[::FFFF:C000:20A]:8080"} {
		own := PublicAddress(public)
		if _, err := ParseOwn(own); err != nil || !own.CoversURL("http://192.0.2.10:8080") || !own.CoversURL("http://[::ffff:c000:20a]:8080") || own.CoversURL("http://[::ffff:c000:20b]:8080") {
			t.Errorf("%s: %v %v", public, own, err)
		}
		if got := strings.Join(own.flags(), ""); !strings.Contains(got, "MAP 192.0.2.10:8080 ~NOTFOUND") || !strings.Contains(got, "MAP [::ffff:c000:20a]:8080 ~NOTFOUND") {
			t.Errorf("%s: %s", public, got)
		}
	}
	if got := strings.Join(LocalAddresses("8080").flags(), ""); !strings.Contains(got, "MAP [::ffff:7f*]:8080 ~NOTFOUND") {
		t.Errorf("the loopback addresses: %s", got)
	}
}

func TestAnOwnAddressCannotCarryAnotherRule(t *testing.T) {
	for _, bad := range []string{"a.example:443 , MAP * 10.0.0.1", "a.example", "a.example:0", "*:443", "*", "a.example:99999999", "a,b:1", "a.example:443\n", "--flag:1"} {
		if own, err := ParseOwn([]string{bad}); err == nil {
			t.Errorf("%q became %v", bad, own)
		}
		if err := (ProcSpec{Program: Chromium, Kind: Testing, Own: Own{bad}}).check(); err == nil {
			t.Errorf("a browser starts with %q", bad)
		}
	}
	if _, err := ParseOwn(slices.Repeat([]string{"a.example:443"}, maxOwn+1)); err == nil {
		t.Error("the list has no limit")
	}
	if own, err := ParseOwn([]string{""}); err != nil || len(own) != 0 {
		t.Errorf("an empty list: %v %v", own, err)
	}
	if own := append(PublicAddress("https://[2001:DB8::1]:9"), LocalAddresses("8080")...); len(own) < 8 {
		t.Errorf("too few addresses: %v", own)
	} else if _, err := ParseOwn(own); err != nil {
		t.Errorf("the server's own list is refused: %v", err)
	}
}

func TestChromiumStartsWithTheServersAddressBlocked(t *testing.T) {
	line := func(spec ProcSpec) string {
		t.Helper()
		spec.Program = Chromium
		argv, _, err := Command(Paths{Root: "/homes/u1/browser"}, spec, "/usr/bin/chromium", "/usr/bin")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(argv, "\n")
	}
	own := Own{"tasks.example.com:443"}
	for _, kind := range []Kind{Personal, Testing} {
		if got := line(ProcSpec{Kind: kind, Own: own}); !strings.Contains(got, "--host-resolver-rules=MAP tasks.example.com:443 ~NOTFOUND , MAP tasks.example.com.:443 ~NOTFOUND") {
			t.Errorf("%s: %s", kind, got)
		}
		if got := line(ProcSpec{Kind: kind}); strings.Contains(got, "host-resolver-rules") {
			t.Errorf("%s with no address: %s", kind, got)
		}
	}
}

func TestTheFilterRefusesTheServersOwnAddressOnly(t *testing.T) {
	own, other := newHTTPTarget(t, nil), newHTTPTarget(t, nil)
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{own.port(), other.port()},
		own: func() Own { return Own{own.hostport(), "*.localhost:" + strconv.Itoa(own.port())} }})
	name := "x.localhost:" + strconv.Itoa(own.port())
	for _, request := range []string{
		connectRequest(own.hostport(), f.credentials()), getRequest("http://"+own.hostport()+"/", f.credentials()),
		connectRequest(name, f.credentials()), getRequest("http://"+name+"/", f.credentials()),
	} {
		if got := sendToFilter(t, f, request); got.status != http.StatusForbidden {
			t.Errorf("%q: %d", strings.SplitN(request, "\r\n", 2)[0], got.status)
		}
	}
	if own.accepted.Load() != 0 {
		t.Fatalf("the server got %d connections", own.accepted.Load())
	}
	if got := sendToFilter(t, f, getRequest("http://"+other.hostport()+"/", f.credentials())); got.status != http.StatusOK {
		t.Fatalf("another site: %d", got.status)
	}
}

type ownKeeper struct {
	nodeFake
	own    Own
	doErr  error
	logins []string
}

func (k *ownKeeper) SetOwn(own Own) { k.own = own }

func (k *ownKeeper) Do(context.Context, cliowner.Account, Action, ...StartOption) (Result, error) {
	return Result{Logins: k.logins}, k.doErr
}

func TestTheComputerLearnsTheServersAddressWithEachRequest(t *testing.T) {
	k := &ownKeeper{logins: []string{strings.Repeat("ab", 32)}}
	h, err := NewNodeHandler(k, cliowner.Account{User: 7, Identity: nodePinIdentity}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	remote := NewRemoteWith(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.Header.Set(identityHeader, nodePinIdentity)
		return toServer{srv.Listener.Addr().String()}.RoundTrip(r)
	})})
	a := cliowner.Account{User: 7, Identity: nodePinIdentity}
	look := Action{Op: OpLogins, Browser: Personal}

	res, err := remote.WithOwn(PublicAddress("https://tasks.example.com")).Do(t.Context(), a, look)
	if err != nil || !slices.Equal(res.Logins, k.logins) || !k.own.Covers("tasks.example.com", "443") {
		t.Fatalf("%+v %v, own %v", res, err, k.own)
	}
	k.doErr = ErrOwnServer
	if _, err := remote.WithOwn(nil).Do(t.Context(), a, look); !errors.Is(err, ErrOwnServer) || len(k.own) != 0 {
		t.Fatalf("%v, own %v", err, k.own)
	}
	if _, err := remote.WithOwn(Own{"a.example:443 , MAP * 10.0.0.1"}).Do(t.Context(), a, look); err == nil || errors.Is(err, ErrOwnServer) || len(k.own) != 0 {
		t.Fatalf("a bad address: %v, own %v", err, k.own)
	}
}

func TestAComputersLoginsAreHashesAndComeOnlyWhenAsked(t *testing.T) {
	login := strings.Repeat("ab", 32)
	for name, c := range map[string]struct {
		act  Action
		body string
		ok   bool
	}{
		"hashes":         {Action{Op: OpLogins, Browser: Personal}, `{"logins":["` + login + `"]}`, true},
		"none":           {Action{Op: OpLogins, Browser: Personal}, `{}`, true},
		"not a hash":     {Action{Op: OpLogins, Browser: Personal}, `{"logins":["a cookie"]}`, false},
		"not asked for":  {Action{Op: OpTabs, Browser: Personal}, `{"tabs":[],"logins":["` + login + `"]}`, false},
		"another answer": {Action{Op: OpLogins, Browser: Personal}, `{"tabs":[]}`, false},
	} {
		remote, _ := scripted(t, answer(http.StatusOK, c.body))
		if _, err := remote.Do(t.Context(), nodeAcct, c.act); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
