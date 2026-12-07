package nodes

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
)

const otherNodeTestIdentity = "fedcba9876543210fedcba9876543210"

func homeStateDir(t *testing.T, file string) *os.Root {
	t.Helper()
	dir := t.TempDir()
	if file != "" {
		if err := os.WriteFile(filepath.Join(dir, homeConnectionFile), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return stateRoot(t, dir)
}

func mountedOptions(state *os.Root) NodeOptions {
	return NodeOptions{Account: cliowner.Account{User: 7, Identity: nodeTestIdentity}, HomeState: state}
}

func (l nodeLink) connect(t *testing.T, target string, headers map[string]string) (int, http.Header) {
	t.Helper()
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	req, err := http.NewRequestWithContext(t.Context(), http.MethodConnect, "http://"+target, pr)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := l.client.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, resp.Header
}

func healthHeader(t *testing.T, l nodeLink, headers map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://node/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := l.client.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header.Get(HomeConnectionHeader)
}

var pairedIdentity = map[string]string{IdentityHeader: nodeTestIdentity}

func TestAMountedHomeConnectionAnswersConnectForThePairedIdentityOnly(t *testing.T) {
	link, _ := serveOptions(t, mountedOptions(homeStateDir(t, "")))
	if status, _ := link.connect(t, "a..b:443", pairedIdentity); status != http.StatusBadRequest {
		t.Fatalf("a bad target with the identity: %d, want the handler's 400", status)
	}
	for name, headers := range map[string]map[string]string{
		"no identity":         nil,
		"another identity":    {IdentityHeader: otherNodeTestIdentity},
		"an empty identity":   {IdentityHeader: ""},
		"a lower case header": {"x-taskto-identity": otherNodeTestIdentity},
	} {
		if status, _ := link.connect(t, "a..b:443", headers); status != http.StatusNotFound {
			t.Errorf("%s: %d", name, status)
		}
	}
}

func TestAMountedHomeConnectionKeepsTheWorkerAPIClosed(t *testing.T) {
	link, _ := serveOptions(t, mountedOptions(homeStateDir(t, "")))
	for _, tc := range []struct {
		method, path string
		want         []int
	}{
		{http.MethodGet, "/", []int{http.StatusNotFound}},
		{http.MethodGet, "/home-connection", []int{http.StatusNotFound}},
		{http.MethodPost, "/health", []int{http.StatusMethodNotAllowed}},
		{http.MethodPut, "/health", []int{http.StatusMethodNotAllowed}},
		{http.MethodDelete, "/browser/x", []int{http.StatusNotFound}},
		{http.MethodPost, "/turns", []int{http.StatusNotFound}},
	} {
		status, _ := link.doWith(t, tc.method, tc.path, "body", pairedIdentity)
		ok := false
		for _, w := range tc.want {
			ok = ok || status == w
		}
		if !ok {
			t.Errorf("%s %s: %d", tc.method, tc.path, status)
		}
	}
}

func TestOnlyAMountedHomeConnectionAnnouncesItselfInTheHealthReply(t *testing.T) {
	mounted, _ := serveOptions(t, mountedOptions(homeStateDir(t, "")))
	if status, header := healthHeader(t, mounted, pairedIdentity); status != http.StatusOK || header != "1" {
		t.Errorf("mounted: %d %q", status, header)
	}
	if status, header := healthHeader(t, mounted, nil); status != http.StatusNotFound || header != "" {
		t.Errorf("mounted, no identity: %d %q", status, header)
	}
	plain, _ := serveOptions(t, mountedOptions(nil))
	if status, header := healthHeader(t, plain, pairedIdentity); status != http.StatusOK || header != "" {
		t.Errorf("no state directory: %d %q", status, header)
	}
	if status, _ := plain.connect(t, "a..b:443", pairedIdentity); status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
		t.Errorf("CONNECT with no state directory: %d", status)
	}
	unpaired, _ := serveOptions(t, NodeOptions{HomeState: homeStateDir(t, "")})
	if status, header := healthHeader(t, unpaired, pairedIdentity); status != http.StatusNotFound || header != "" {
		t.Errorf("no paired account: %d %q", status, header)
	}
}

func TestTheHealthBodyOfAMountedNodeIsOneAnOlderServerAccepts(t *testing.T) {
	link, _ := serveOptions(t, mountedOptions(homeStateDir(t, "")))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://node/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(IdentityHeader, nodeTestIdentity)
	resp, err := link.client.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !parseHealth(body) || strings.Contains(string(body), "home") {
		t.Fatalf("the body: %s", body)
	}
}

func TestADamagedHomeConnectionFileMakesTheNodeRefuseToServe(t *testing.T) {
	for name, content := range map[string]string{
		"an unknown field": `{"allow_lan":false,"extra":1}`,
		"a wrong type":     `{"allow_lan":1}`,
		"null":             `null`,
		"trailing data":    `{} {}`,
		"a bad port":       `{"allow_ports":[0]}`,
	} {
		t.Run(name, func(t *testing.T) {
			gate, node := tcpPair(t)
			err := mountedOptions(homeStateDir(t, content)).serve(context.Background(), node)
			if err == nil {
				t.Fatal("served")
			}
			_ = gate.Close()
		})
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, homeConnectionFile), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	gate, node := tcpPair(t)
	if err := mountedOptions(stateRoot(t, dir)).serve(context.Background(), node); err == nil {
		t.Error("a file others can read was accepted")
	}
	_ = gate.Close()
}

func TestTheHomeConnectionUsesTheIdentityTheNodeWasPairedWith(t *testing.T) {
	h, err := mountedOptions(homeStateDir(t, "")).homeConnection()
	if err != nil || h == nil || h.identity != nodeTestIdentity {
		t.Fatalf("%v %v", h, err)
	}
	if h, err := mountedOptions(nil).homeConnection(); h != nil || err != nil {
		t.Errorf("no state directory: %v %v", h, err)
	}
}

func TestAMountedHomeConnectionIsMountedBesideTheBrowserWhenTheNodeServesOne(t *testing.T) {
	probe := &factoryProbe{}
	opts := mountedOptions(homeStateDir(t, ""))
	opts.Browsers = probe.factory(&countedBrowsers{personal: true, testing: true})
	opts.Display = func() ([]string, error) { return nil, nil }
	link, _ := serveOptions(t, opts)
	if status, header := healthHeader(t, link, pairedIdentity); status != http.StatusOK || header != "1" {
		t.Errorf("health: %d %q", status, header)
	}
	if probe.built.Load() != 1 {
		t.Fatal("the node's browser was not built, so this is not the branch that serves one")
	}
	if status, _ := link.connect(t, "a..b:443", pairedIdentity); status != http.StatusBadRequest {
		t.Errorf("a bad target with the identity: %d, want the handler's 400", status)
	}
	if status, _ := link.connect(t, "a..b:443", map[string]string{IdentityHeader: otherNodeTestIdentity}); status != http.StatusNotFound {
		t.Errorf("another identity: %d", status)
	}
	if status, body := link.doWith(t, http.MethodGet, "/browser/users/7", "", pairedIdentity); status != http.StatusOK || !strings.Contains(body, `"personal"`) {
		t.Errorf("the browser's own route: %d %s", status, body)
	}
}
