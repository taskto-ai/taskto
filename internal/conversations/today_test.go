package conversations

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestSendCarriesTheSendersDay(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	msgs := path(ws, fmt.Sprintf("/%d/messages", c.ID))
	for _, zone := range []string{"", "Pacific/Kiritimati", "Pacific/Pago_Pago"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		owner.expect(http.StatusOK, http.MethodPatch, "/api/me", map[string]any{"time_zone": zone})
		before := time.Now().In(loc).Format(time.DateOnly)
		owner.expect(http.StatusAccepted, http.MethodPost, msgs, map[string]any{"content": "hi"})
		after := time.Now().In(loc).Format(time.DateOnly)
		e.rt.mu.Lock()
		inputs := e.rt.inputs[c.agentIDForTest(t, e)]
		got := inputs[len(inputs)-1].Today
		e.rt.mu.Unlock()
		if got != before && got != after {
			t.Errorf("in %s the message says today is %q, want %q", zone, got, before)
		}
	}
}
