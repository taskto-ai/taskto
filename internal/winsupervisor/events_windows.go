package winsupervisor

import (
	"strconv"
	"sync/atomic"

	"golang.org/x/sys/windows/svc/eventlog"
)

const eventSource = "taskto-node"

type Event struct {
	ID      uint32
	Warning bool
	Text    string
}

var (
	EventGateStarted = Event{10, false, "gate_started"}
	EventGateRefused = Event{11, true, "gate_refused"}
	EventGateEnded   = Event{12, true, "gate_ended"}
	EventNodeStarted = Event{13, false, "node_started"}
	EventNodeRefused = Event{14, true, "node_refused"}
	EventNodeEnded   = Event{15, false, "node_ended"}
)

var Events = []Event{EventGateStarted, EventGateRefused, EventGateEnded, EventNodeStarted, EventNodeRefused, EventNodeEnded}

var emit = writeEvent

func writeEvent(e Event) {
	logger, err := eventlog.Open(eventSource)
	if err != nil {
		return
	}
	defer logger.Close()
	if e.Warning {
		_ = logger.Warning(e.ID, e.Text)
		return
	}
	_ = logger.Info(e.ID, e.Text)
}

type Health struct {
	gate, node atomic.Bool
	nodePID    atomic.Uint32
	localData  atomic.Pointer[string]
}

var health Health

const (
	StatusRequest  = 'S'
	LocalRequest   = 'L'
	NodeRequest    = 'N'
	localReplyMax  = 4096
	StatusGate     = 1
	StatusNode     = 2
	StatusReplyLen = 2
)

func StatusReply() []byte {
	var bits byte
	if health.gate.Load() {
		bits |= StatusGate
	}
	if health.node.Load() {
		bits |= StatusNode
	}
	return []byte{StatusRequest, '0' + bits}
}

func DecodeStatus(reply []byte) (gate, node, ok bool) {
	if len(reply) != StatusReplyLen || reply[0] != StatusRequest || reply[1] < '0' || reply[1] > '3' {
		return false, false, false
	}
	bits := reply[1] - '0'
	return bits&StatusGate != 0, bits&StatusNode != 0, true
}

func Answer(request []byte) ([]byte, bool) {
	if len(request) != 1 {
		return nil, false
	}
	switch request[0] {
	case StatusRequest:
		return StatusReply(), true
	case LocalRequest:
		return localReply(), true
	case NodeRequest:
		return nodeReply(), true
	}
	return nil, false
}

func nodeReply() []byte {
	if !health.node.Load() {
		return []byte{NodeRequest}
	}
	return strconv.AppendUint([]byte{NodeRequest}, uint64(health.nodePID.Load()), 10)
}

func DecodeNode(reply []byte) (pid uint32, ok bool) {
	if len(reply) < 1 || len(reply) > 11 || reply[0] != NodeRequest {
		return 0, false
	}
	if len(reply) == 1 {
		return 0, true
	}
	if reply[1] == '0' {
		return 0, false
	}
	n, err := strconv.ParseUint(string(reply[1:]), 10, 32)
	if err != nil || n == 0 {
		return 0, false
	}
	return uint32(n), true
}

func localReply() []byte {
	path := health.localData.Load()
	if path == nil || len(*path) == 0 || len(*path)+1 > localReplyMax {
		return []byte{LocalRequest}
	}
	return append([]byte{LocalRequest}, *path...)
}

func DecodeLocal(reply []byte) (string, bool) {
	if len(reply) < 2 || reply[0] != LocalRequest {
		return "", false
	}
	return string(reply[1:]), true
}
