//go:build linux || darwin

package nodeterminals

import (
	"net/http"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/nodeactivity"
)

func TestAPausedComputerOpensNoTerminalAndKeepsTheOneThatIsOpen(t *testing.T) {
	t.Parallel()
	for _, hold := range []nodeactivity.Hold{nodeactivity.Paused, nodeactivity.UnsafeAccount} {
		t.Run(string(hold), func(t *testing.T) { opensNoTerminal(t, hold) })
	}
}

func opensNoTerminal(t *testing.T, hold nodeactivity.Hold) {
	var paused atomic.Bool
	r := newRig(t, func(c *Config) { c.Hold = hold.While(paused.Load) })
	id := r.open()
	paused.Store(true)
	r.wants("a terminal", r.do("POST", "/terminals", openHome), http.StatusConflict, string(hold))
	r.typed(id, 1, "echo still-$((40+2))\n")
	r.until(id, "still-42")
	open := r.terminals.Activity()
	if len(open) != 1 || open[0].Kind != nodeactivity.Terminal || open[0].Name != "shell" || open[0].Since == 0 {
		t.Fatalf("%+v", open)
	}
	paused.Store(false)
	r.open()
}
