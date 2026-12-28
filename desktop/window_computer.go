package main

import (
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"sync/atomic"
	"time"
)

const (
	windowComputer  = "computer "
	computerUnknown = ""
	computerNone    = "none"

	computerAttribute = "data-taskto-computer"
)

var computerShape = regexp.MustCompile(`^(none|[1-9][0-9]{0,18})?$`)

func (p *Panel) computerOn(server string) string {
	if !paired(p.stateDir) {
		return computerNone
	}
	status := readTunnel(p.stateDir, time.Now())
	switch {
	case status.Server == "":
		return computerUnknown
	case status.Server != server:
		return computerNone
	case status.Node > 0:
		return strconv.FormatInt(status.Node, 10)
	}
	return computerUnknown
}

func (w *tasktoWindow) sayComputer() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tellComputer()
}

func (w *tasktoWindow) tellComputer() {
	if w.here == nil || w.child == nil || w.child.ended() {
		return
	}
	now := w.here(w.server)
	if now == w.told {
		return
	}
	if _, err := io.WriteString(w.child.stdin, windowComputer+now+"\n"); err == nil {
		w.told = now
	}
}

func (p windowPolicy) computerScript(value string) string {
	server, err := json.Marshal(p.server)
	if err != nil || !computerShape.MatchString(value) {
		return ""
	}
	change := `removeAttribute("` + computerAttribute + `")`
	if value != computerUnknown {
		change = `setAttribute("` + computerAttribute + `", "` + value + `")`
	}
	return withoutGesture("if (location.origin === " + string(server) + ") document.documentElement." + change)
}

func withoutGesture(script string) string {
	return "(() => { const { port1, port2 } = new MessageChannel(); port1.onmessage = () => { port1.close(); " + script + " }; port2.postMessage(0) })()"
}

type pageComputer struct {
	policy windowPolicy
	run    func(script string)
	script atomic.Pointer[string]
}

func (c *pageComputer) set(value string) {
	if script := c.policy.computerScript(value); script != "" {
		c.script.Store(&script)
		c.run(script)
	}
}

func (c *pageComputer) show() {
	if script := c.script.Load(); script != nil {
		c.run(*script)
	}
}
