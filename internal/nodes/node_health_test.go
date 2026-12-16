package nodes

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

func healthBody(t *testing.T, info nodeInfo) []byte {
	t.Helper()
	rec := httptest.NewRecorder()
	nodeWorkerAPI(info).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	return rec.Body.Bytes()
}

func TestTheNodesHealthWithNoWorkerIsOneTheServerAccepts(t *testing.T) {
	body := healthBody(t, nil)
	if !parseHealth(body) {
		t.Fatalf("the server refused the node's own reply: %s", body)
	}
}

func TestTheNodesHealthWithAWorkerCarriesItsFactsAndOnlyItsFacts(t *testing.T) {
	info := func(context.Context) cliworker.NodeHealth {
		return cliworker.NodeHealth{
			Version: "forged", Protocol: 99, OS: "forged", Arch: "forged", Boot: "boot-1", AllowUnprompted: true,
			CLIs: map[cliworker.CLI]cliworker.NodeCLI{cliworker.Claude: {Found: true, Version: "2.1.0"}, cliworker.Codex: {}},
		}
	}
	body := healthBody(t, info)
	if !parseHealth(body) {
		t.Fatalf("the server refused the node's reply: %s", body)
	}
	var h cliworker.NodeHealth
	if err := cliworker.DecodeStrict(bytesReader(body), cliworker.NodeMaxHealthReply, &h); err != nil {
		t.Fatal(err)
	}
	if h.Version != NodeVersion || h.Protocol != pairProtocol || h.OS == "forged" || h.Boot != "boot-1" || !h.AllowUnprompted || h.CLIs[cliworker.Claude].Version != "2.1.0" || h.CLIs[cliworker.Codex].Found {
		t.Fatalf("health = %+v", h)
	}
	if err := h.Check(); err != nil {
		t.Fatalf("a reply the node client refuses: %v", err)
	}
}

func TestTheNodesBootIsOneValuePerProcess(t *testing.T) {
	var a, b cliworker.NodeHealth
	for _, into := range []*cliworker.NodeHealth{&a, &b} {
		if err := cliworker.DecodeStrict(bytesReader(healthBody(t, nil)), cliworker.NodeMaxHealthReply, into); err != nil {
			t.Fatal(err)
		}
	}
	if a.Boot == "" || a.Boot != b.Boot || a.Boot != processBoot {
		t.Fatalf("boots %q %q", a.Boot, b.Boot)
	}
}

func bytesReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }

func TestWindowsHealthPreviousIsOptionalAndCannotReplaceAnotherField(t *testing.T) {
	const common = `"version":"v1","protocol":1,"arch":"amd64","boot":"boot1","clis":{}`
	for _, tc := range []struct {
		fields string
		want   bool
	}{
		{`"os":"windows","allow_unprompted":false`, true},
		{`"os":"windows","allow_unprompted":false,"previous":"unknown"`, true},
		{`"os":"windows","allow_unprompted":false,"previous":"gone"`, true},
		{`"os":"windows","previous":"gone"`, false},
		{`"os":"windows","allow_unprompted":false,"previous":""`, false},
		{`"os":"windows","allow_unprompted":false,"previous":true`, false},
		{`"os":"windows","allow_unprompted":false,"previous":"other"`, false},
		{`"os":"windows","allow_unprompted":false,"previous":"unknown","previous":"gone"`, false},
		{`"os":"linux","allow_unprompted":false,"previous":"gone"`, false},
	} {
		data := []byte("{" + common + "," + tc.fields + "}")
		if parseHealth(data) != tc.want {
			t.Fatal(tc.fields)
		}
	}
}
