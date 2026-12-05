package nodes

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
)

type schemeTransport struct{ calls atomic.Int32 }

func (c *schemeTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return nil, errors.New("not sent")
}

func TestThePlainHTTPClientIsChosenFromTheParsedSchemeWhateverItsCase(t *testing.T) {
	for _, origin := range []string{"http://127.0.0.1:1", "HTTP://127.0.0.1:1", "Http://127.0.0.1:1"} {
		t.Run(origin, func(t *testing.T) {
			if validPairServer(origin) != nil {
				t.Fatal("the pairing refuses this address")
			}
			record := pairedAt(origin)
			secure, loopback := &schemeTransport{}, &schemeTransport{}
			relay := productionGateRelay(func() (gateRecord, recordState) { return record, recordPaired })
			relay.secure = &http.Client{Transport: secure}
			relay.loopback = &http.Client{Transport: loopback}
			pin := pinOf(record)
			if _, err := relay.operations(func() gatePin { return pin })[relayOpMCP](t.Context(), mustMCP(t, "", goodMessage)); err == nil {
				t.Fatal("the stub transport answered")
			}
			if loopback.calls.Load() != 1 || secure.calls.Load() != 0 {
				t.Fatalf("the loopback client made %d calls and the public client %d", loopback.calls.Load(), secure.calls.Load())
			}
		})
	}
	t.Run("an https origin uses the public client", func(t *testing.T) {
		record := pairedAt("HTTPS://taskto.example")
		secure, loopback := &schemeTransport{}, &schemeTransport{}
		relay := productionGateRelay(func() (gateRecord, recordState) { return record, recordPaired })
		relay.secure = &http.Client{Transport: secure}
		relay.loopback = &http.Client{Transport: loopback}
		pin := pinOf(record)
		_, _ = relay.operations(func() gatePin { return pin })[relayOpApproval](t.Context(), mustPoll(t))
		if secure.calls.Load() != 1 || loopback.calls.Load() != 0 {
			t.Fatalf("the public client made %d calls and the loopback client %d", secure.calls.Load(), loopback.calls.Load())
		}
	})
}
