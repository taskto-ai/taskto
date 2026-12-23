package nodes

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/egress"
)

func testCredential() string {
	return base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
}

func pairReplyBody(t *testing.T, id int64, credential, phrase string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"node_id": id, "credential": credential, "phrase": phrase, "user_id": testAccount.User, "identity": testAccount.Identity})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestRedeemPostsTheCodeToTheServerAndReadsTheCredential(t *testing.T) {
	var got map[string]any
	var path, contentType string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, contentType = r.URL.Path, r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, pairReplyBody(t, 7, testCredential(), "amber moon river"))
	}))
	defer server.Close()
	req := testPairRequest()
	req.Server = server.URL + "/"
	node, err := redeemPairing(t.Context(), req)
	if err != nil || node.credential != testCredential() || node.phrase != "amber moon river" || node.account != testAccount {
		t.Fatalf("%+v %v", node, err)
	}
	if path != "/node/pair" || contentType != "application/json" || got["code"] != req.Code || got["name"] != req.Name || got["protocol"] != float64(pairProtocol) || got["os"] == "" || got["arch"] == "" || got["version"] == "" || len(got) != 6 {
		t.Fatalf("request: %s %s %v", path, contentType, got)
	}
}

func TestRedeemRefusesWhatTheServerDoesNotAnswerWithACredential(t *testing.T) {
	var secondServerHits atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { secondServerHits.Add(1) }))
	defer second.Close()
	good := pairReplyBody(t, 7, testCredential(), "amber moon river")
	for name, tc := range map[string]struct {
		status  int
		body    string
		refused bool
		header  string
	}{
		"not found is the server's one refusal": {http.StatusNotFound, `{"error":"x"}`, true, ""},
		"server error":                          {http.StatusInternalServerError, good, false, ""},
		"ok instead of created":                 {http.StatusOK, good, false, ""},
		"redirect":                              {http.StatusTemporaryRedirect, good, false, second.URL},
		"unknown field":                         {http.StatusCreated, strings.Replace(good, "{", `{"extra":1,`, 1), false, ""},
		"zero node":                             {http.StatusCreated, pairReplyBody(t, 0, testCredential(), "amber moon river"), false, ""},
		"short credential":                      {http.StatusCreated, pairReplyBody(t, 7, "abc", "amber moon river"), false, ""},
		"credential alphabet":                   {http.StatusCreated, pairReplyBody(t, 7, strings.Repeat("+", 43), "amber moon river"), false, ""},
		"no phrase":                             {http.StatusCreated, pairReplyBody(t, 7, testCredential(), ""), false, ""},
		"bad phrase":                            {http.StatusCreated, pairReplyBody(t, 7, testCredential(), "Amber moon river"), false, ""},
		"trailing data":                         {http.StatusCreated, good + "{}", false, ""},
		"not json":                              {http.StatusCreated, "nope", false, ""},
		"oversize":                              {http.StatusCreated, good + strings.Repeat(" ", pairReplyLimit), false, ""},
		"truncated json":                        {http.StatusCreated, good[:len(good)/2], false, ""},
		"not an object":                         {http.StatusCreated, "[]", false, ""},
		"credential ends in a line feed":        {http.StatusCreated, pairReplyBody(t, 7, strings.Repeat("A", 42)+"\n", "amber moon river"), false, ""},
		"credential with stray padding bits":    {http.StatusCreated, pairReplyBody(t, 7, strings.Repeat("A", 42)+"B", "amber moon river"), false, ""},
		"credential key twice":                  {http.StatusCreated, strings.Replace(good, `"credential"`, `"credential":"`+testCredential()+`","credential"`, 1), false, ""},
		"credential key in another case":        {http.StatusCreated, strings.Replace(good, `"credential"`, `"Credential"`, 1), false, ""},
		"a field named like the code":           {http.StatusCreated, strings.Replace(good, "{", `{"`+testPairRequest().Code+`":1,`, 1), false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.header != "" {
					w.Header().Set("Location", tc.header)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			req := testPairRequest()
			req.Server = server.URL
			node, err := redeemPairing(t.Context(), req)
			if err == nil || node != (pairedNode{}) {
				t.Fatalf("accepted: %+v", node)
			}
			if errors.Is(err, errPairServerRefused) != tc.refused || (!tc.refused && !errors.Is(err, errPairReply)) {
				t.Fatalf("not the fixed error: %v", err)
			}
			if strings.Contains(err.Error(), testCredential()) || strings.Contains(err.Error(), req.Code) {
				t.Fatalf("error leaks a secret: %v", err)
			}
		})
	}
	if secondServerHits.Load() != 0 {
		t.Fatal("a redirect was followed")
	}
}

type endlessReader struct {
	read  int
	limit int
}

func (e *endlessReader) Read(p []byte) (int, error) {
	if e.read >= e.limit {
		return 0, io.ErrUnexpectedEOF
	}
	n := min(len(p), e.limit-e.read)
	for i := range n {
		p[i] = ' '
	}
	e.read += n
	return n, nil
}

func TestAReplyIsNeverReadBeyondItsBound(t *testing.T) {
	source := &endlessReader{limit: 1 << 20}
	if _, err := decodePairReply(source); err == nil {
		t.Fatal("accepted")
	}
	if source.read > pairReplyLimit+1 {
		t.Fatalf("read %d bytes of a reply that may have %d", source.read, pairReplyLimit)
	}
}

func TestTheClientsOfTheGateRefuseAnAddressTheirSchemeMayNotReach(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer server.Close()
	port := server.URL[strings.LastIndex(server.URL, ":")+1:]
	for _, tc := range []struct {
		name    string
		client  *http.Client
		address string
		reaches bool
	}{
		{"https client, a private address", pairHTTPSClient, "10.0.0.5:9", false},
		{"https client, a link-local address", pairHTTPSClient, "169.254.169.254:9", false},
		{"https client, loopback", pairHTTPSClient, "127.0.0.1:" + port, true},
		{"plain http client, a public address", pairLoopbackClient, "8.8.8.8:9", false},
		{"plain http client, a private address", pairLoopbackClient, "10.0.0.5:9", false},
		{"plain http client, loopback", pairLoopbackClient, "127.0.0.1:" + port, true},
	} {
		before := hits.Load()
		resp, err := tc.client.Get("http://" + tc.address + "/")
		if resp != nil {
			_ = resp.Body.Close()
		}
		if tc.reaches && (err != nil || hits.Load() != before+1) {
			t.Errorf("%s: %v", tc.name, err)
		}
		if !tc.reaches && !errors.Is(err, egress.ErrRefused) {
			t.Errorf("%s: not refused by the egress policy: %v", tc.name, err)
		}
	}
}

func TestTheHTTPSClientMayDialAPublicAddress(t *testing.T) {
	for _, address := range []string{"8.8.8.8:9", "[2001:4860:4860::8888]:9"} {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := pairHTTPSClient.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		cancel()
		if errors.Is(err, egress.ErrRefused) {
			t.Errorf("%s: the https client refused a public address", address)
		}
	}
}

func TestRedeemNeverReachesAPrivateOrUnsafeAddress(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer server.Close()
	for _, target := range []string{"https://10.0.0.5", "https://192.168.1.10", "https://169.254.169.254", "https://[fd00::1]", "http://taskto.example", server.URL[:len("http://")] + "10.0.0.5:9"} {
		req := testPairRequest()
		req.Server = target
		if node, err := redeemPairing(t.Context(), req); err == nil || node != (pairedNode{}) {
			t.Errorf("%s: reached", target)
		}
	}
	if hits.Load() != 0 {
		t.Fatal("the fake server was reached")
	}
}

type fakeCredentials struct {
	has       bool
	lockErr   error
	existsErr error
	writeErr  error
	written   string
	writes    int
}

func (f *fakeCredentials) lock() (func(), error) { return func() {}, f.lockErr }
func (f *fakeCredentials) exists() (bool, error) { return f.has, f.existsErr }
func (f *fakeCredentials) write(credential string) error {
	f.writes++
	if f.writeErr != nil {
		return f.writeErr
	}
	f.written = credential
	return nil
}

func TestRedeemAndKeepOrdersTheCheckTheCodeAndTheWrite(t *testing.T) {
	withoutPairLockWait(t)
	paired := func(context.Context, pairRequest) (pairedNode, error) {
		return pairedNode{credential: testCredential(), phrase: "amber moon river", account: testAccount}, nil
	}
	for name, tc := range map[string]struct {
		store      fakeCredentials
		redeem     func(context.Context, pairRequest) (pairedNode, error)
		status     pairStatus
		wantRedeem bool
		wantWrite  string
	}{
		"success":              {redeem: paired, status: pairPaired, wantRedeem: true, wantWrite: gateRecord{credential: testCredential(), server: testPairRequest().Server, account: testAccount}.encode()},
		"credential exists":    {store: fakeCredentials{has: true}, redeem: paired, status: pairAlreadyPaired},
		"another pairing runs": {store: fakeCredentials{lockErr: errGatePairBusy}, redeem: paired, status: pairBusy},
		"lock unavailable":     {store: fakeCredentials{lockErr: errors.New("x")}, redeem: paired, status: pairFailed},
		"entry is not a file":  {store: fakeCredentials{has: true, existsErr: errGateCredentialUnusable}, redeem: paired, status: pairFailed},
		"state unreadable":     {store: fakeCredentials{existsErr: errors.New("x")}, redeem: paired, status: pairFailed},
		"server refuses":       {redeem: func(context.Context, pairRequest) (pairedNode, error) { return pairedNode{}, errPairServerRefused }, status: pairRefused, wantRedeem: true},
		"server unreachable":   {redeem: func(context.Context, pairRequest) (pairedNode, error) { return pairedNode{}, errors.New("x") }, status: pairFailed, wantRedeem: true},
		"credential appeared":  {store: fakeCredentials{writeErr: errGateCredentialExists}, redeem: paired, status: pairAlreadyPaired, wantRedeem: true},
		"write fails":          {store: fakeCredentials{writeErr: errors.New("disk")}, redeem: paired, status: pairFailed, wantRedeem: true},
		"redeem sees the deadline": {redeem: func(ctx context.Context, _ pairRequest) (pairedNode, error) {
			_, ok := ctx.Deadline()
			return pairedNode{}, fmt.Errorf("deadline %v", ok)
		}, status: pairFailed, wantRedeem: true},
	} {
		t.Run(name, func(t *testing.T) {
			store := tc.store
			called := false
			status, phrase := redeemAndKeep(t.Context(), &store, testPairRequest(), func(ctx context.Context, r pairRequest) (pairedNode, error) {
				called = true
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("redeem without a deadline")
				}
				return tc.redeem(ctx, r)
			})
			if status != tc.status || called != tc.wantRedeem || store.written != tc.wantWrite || (status == pairPaired) != (phrase != "") {
				t.Fatalf("status %d phrase %q redeemed %v written %q", status, phrase, called, store.written)
			}
			if tc.status == pairAlreadyPaired && !tc.wantRedeem && store.writes != 0 {
				t.Fatal("wrote over an existing credential")
			}
		})
	}
}

type countingTransport struct{ calls atomic.Int32 }

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return nil, errors.New("stop")
}

func TestPlainHTTPUsesTheLoopbackOnlyClientAndHTTPSTheOther(t *testing.T) {
	secure, loopback := &countingTransport{}, &countingTransport{}
	for _, tc := range []struct {
		server        string
		secure, plain int32
	}{{"https://taskto.example", 1, 0}, {"http://127.0.0.1:9", 0, 1}, {"http://localhost:9", 0, 1}} {
		secure.calls.Store(0)
		loopback.calls.Store(0)
		req := testPairRequest()
		req.Server = tc.server
		_, _ = redeemPairingWith(t.Context(), req, &http.Client{Transport: secure}, &http.Client{Transport: loopback})
		if secure.calls.Load() != tc.secure || loopback.calls.Load() != tc.plain {
			t.Errorf("%s: secure %d loopback %d", tc.server, secure.calls.Load(), loopback.calls.Load())
		}
	}
}

func TestPairingPoliciesAllowOnlyTheAddressesTheirSchemeMay(t *testing.T) {
	for _, tc := range []struct {
		addr          string
		secure, plain bool
	}{
		{"8.8.8.8", true, false},
		{"2001:4860:4860::8888", true, false},
		{"127.0.0.1", true, true},
		{"::1", true, true},
		{"10.0.0.5", false, false},
		{"192.168.1.10", false, false},
		{"169.254.169.254", false, false},
		{"fd00::1", false, false},
	} {
		addr := netip.MustParseAddr(tc.addr)
		if got := pairHTTPSPolicy.CheckAddr("h", addr) == nil; got != tc.secure {
			t.Errorf("https %s: allowed %v", tc.addr, got)
		}
		if got := pairLoopbackPolicy.CheckAddr("h", addr) == nil; got != tc.plain {
			t.Errorf("http %s: allowed %v", tc.addr, got)
		}
	}
}

func TestRedeemSendsNothingForARequestThatIsNotValid(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, pairReplyBody(t, 7, testCredential(), "amber moon river"))
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	for name, mutate := range map[string]func(*pairRequest){
		"user info":  func(r *pairRequest) { r.Server = "http://user:secret@" + host },
		"a path":     func(r *pairRequest) { r.Server = server.URL + "/other" },
		"a query":    func(r *pairRequest) { r.Server = server.URL + "?x=1" },
		"a bad code": func(r *pairRequest) { r.Server = server.URL; r.Code = "nope" },
	} {
		req := testPairRequest()
		mutate(&req)
		if node, err := redeemPairing(t.Context(), req); err == nil || node != (pairedNode{}) {
			t.Errorf("%s: accepted", name)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("the server was asked %d times", hits.Load())
	}
}

var testAccount = cliowner.Account{User: 7, Identity: strings.Repeat("0a1b2c3d", 4)}

var testMark = pairingMarkOf("a pairing of the tests")

func TestRedeemRefusesAReplyWithoutThePairedAccount(t *testing.T) {
	full := func() map[string]any {
		return map[string]any{"node_id": 7, "credential": testCredential(), "phrase": "amber moon river", "user_id": testAccount.User, "identity": testAccount.Identity}
	}
	for name, mutate := range map[string]func(map[string]any){
		"no user":           func(m map[string]any) { delete(m, "user_id") },
		"zero user":         func(m map[string]any) { m["user_id"] = 0 },
		"negative user":     func(m map[string]any) { m["user_id"] = -3 },
		"fractional user":   func(m map[string]any) { m["user_id"] = 1.5 },
		"null user":         func(m map[string]any) { m["user_id"] = nil },
		"user as text":      func(m map[string]any) { m["user_id"] = "7" },
		"no identity":       func(m map[string]any) { delete(m, "identity") },
		"null identity":     func(m map[string]any) { m["identity"] = nil },
		"short identity":    func(m map[string]any) { m["identity"] = testAccount.Identity[1:] },
		"identity capitals": func(m map[string]any) { m["identity"] = strings.ToUpper(testAccount.Identity) },
		"identity not hex":  func(m map[string]any) { m["identity"] = strings.Repeat("g", 32) },
		"another field":     func(m map[string]any) { m["boot"] = "x" },
	} {
		t.Run(name, func(t *testing.T) {
			m := full()
			mutate(m)
			body, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write(body)
			}))
			defer server.Close()
			req := testPairRequest()
			req.Server = server.URL
			if node, err := redeemPairing(t.Context(), req); err == nil || node != (pairedNode{}) {
				t.Fatalf("%+v %v", node, err)
			}
		})
	}
}
