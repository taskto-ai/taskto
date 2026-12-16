package agentrt

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type busyResponse string

func (b busyResponse) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
}

func TestBusyRequiresExplicitIdleState(t *testing.T) {
	for _, body := range []busyResponse{`{}`, `{"busy":null}`, `{"busy":"false"}`, `{"busy":true}`, `{"busy":false}`} {
		c := Client{http: &http.Client{Transport: body}}
		busy, err := c.Busy(t.Context(), 42)
		if (err == nil && !busy) != (body == `{"busy":false}`) {
			t.Errorf("%s: busy %v, error %v", body, busy, err)
		}
	}
}
