package opencodeacp

import (
	"encoding/json"
	"errors"
	"fmt"
)

const (
	maxCalls  = 4096
	maxCallID = 256
	maxOpen   = 16
	maxRPCID  = 64
)

var ErrApprovalBypass = errors.New("OpenCode used a tool without the owner's recorded approval")

func unmatched(reason string) error { return fmt.Errorf("%w: %s", ErrApprovalBypass, reason) }

func kindOf(name string) string {
	switch name {
	case "":
		return ""
	case "execute", "edit", "delete", "move", "fetch":
		return name
	}
	return "other"
}

func watchedKind(kind string) bool { return kind != "" && kind != "other" }

type call struct {
	kind    string
	epoch   int
	open    int
	allowed int
	denied  bool
	fence   int64
}

func (c *call) end() {
	c.epoch++
	c.open, c.allowed, c.denied, c.fence = 0, 0, false, 0
}

type question struct {
	call  string
	epoch int
	rpc   string
}

type watch struct {
	on    bool
	calls map[string]*call
	asked map[int]question
	next  int
}

func newWatch(on bool) *watch {
	return &watch{on: on, calls: map[string]*call{}, asked: map[int]question{}}
}

func (w *watch) call(id, kind string) (*call, error) {
	c := w.calls[id]
	if c == nil {
		if id == "" || len(id) > maxCallID || len(w.calls) >= maxCalls {
			return nil, unmatched("too many tools to track")
		}
		c = &call{}
		w.calls[id] = c
	}
	if k := kindOf(kind); k != "" {
		if c.kind == "" {
			c.kind = k
		} else if c.kind != k {
			return nil, unmatched("a tool changed its kind")
		}
	}
	return c, nil
}

func (w *watch) update(tool ToolCall, line int64) error {
	if !w.on {
		return nil
	}
	if tool.ID == "" {
		if tool.Status == "completed" && watchedKind(kindOf(tool.ToolKind)) {
			return unmatched("a tool completed with no ID")
		}
		return nil
	}
	c, err := w.call(tool.ID, tool.ToolKind)
	if err != nil {
		return err
	}
	switch tool.Status {
	case "completed":
		if watchedKind(c.kind) && (c.open > 0 || c.denied || c.allowed == 0 || line <= c.fence) {
			return unmatched("a tool completed without the owner's approval")
		}
		c.end()
	case "failed":
		c.end()
	}
	return nil
}

func (w *watch) holds(rpc string) bool {
	if !w.on {
		return false
	}
	for _, q := range w.asked {
		if q.rpc == rpc {
			return true
		}
	}
	return false
}

func (w *watch) deny(tool ToolCall) error {
	if !w.on {
		return nil
	}
	c, err := w.call(tool.ID, tool.ToolKind)
	if err != nil {
		return err
	}
	c.denied = true
	return nil
}

func (w *watch) ask(tool ToolCall, rpc string) (seq int, asked bool, err error) {
	w.next++
	if !w.on {
		return w.next, true, nil
	}
	c, err := w.call(tool.ID, tool.ToolKind)
	if err != nil {
		return 0, false, err
	}
	if c.kind == "" {
		c.denied = true
		return 0, false, nil
	}
	if len(w.asked) >= maxOpen {
		return 0, false, unmatched("too many open questions")
	}
	w.asked[w.next] = question{call: tool.ID, epoch: c.epoch, rpc: rpc}
	c.open++
	return w.next, true, nil
}

func (w *watch) current(seq int) bool {
	if !w.on {
		return true
	}
	q, ok := w.asked[seq]
	return ok && w.calls[q.call].epoch == q.epoch
}

func (w *watch) answered(seq int, allowed bool, scanned int64) {
	q, ok := w.asked[seq]
	if !ok {
		return
	}
	delete(w.asked, seq)
	c := w.calls[q.call]
	if c.epoch != q.epoch {
		return
	}
	c.open--
	if !allowed {
		c.denied = true
		return
	}
	c.allowed++
	c.fence = max(c.fence, scanned)
}

func idKey(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || len(raw) > maxRPCID {
		return "", false
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", false
		}
		return "s" + s, true
	}
	if raw[0] == '0' && len(raw) > 1 {
		return "", false
	}
	for _, b := range raw {
		if b < '0' || b > '9' {
			return "", false
		}
	}
	return "n" + string(raw), true
}
