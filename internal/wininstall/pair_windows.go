package wininstall

import (
	"errors"
	"io"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winpipe"
	"taskto.ai/taskto/internal/winsupervisor"
)

const pairReplyLimit = 4096

var ErrPairNeedsAdmin = errors.New("pairing needs an elevated console: run it as an administrator")

func Pair(server, code, name string, paired func(phrase string)) error {
	if !privcheck.Administrator(windows.GetCurrentProcessToken()) {
		return ErrPairNeedsAdmin
	}
	return nodes.PairThrough(sendToSupervisor, server, code, name, paired)
}

func sendToSupervisor(request []byte) ([]byte, error) { return supervisorExchange(request) }

func supervisorExchange(request []byte) ([]byte, error) {
	r, err := installedRegistration()
	if err != nil {
		return nil, nodes.ErrPairUnreachable
	}
	h, err := openService(0)
	if err != nil || h == nil {
		return nil, nodes.ErrPairUnreachable
	}
	status, err := h.Query()
	_ = h.Close()
	if err != nil || status.ProcessId == 0 {
		return nil, nodes.ErrPairUnreachable
	}
	id, err := supervisorIdentity(r.program, status.ProcessId)
	if err != nil {
		return nil, nodes.ErrPairUnreachable
	}
	return exchange(controlPipe, id, request)
}

func exchange(name string, id winpipe.Identity, request []byte) ([]byte, error) {
	conn, err := winpipe.Dial(name, id)
	if err != nil {
		return nil, nodes.ErrPairUnreachable
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(45 * time.Second)); err != nil {
		return nil, err
	}
	if _, err := conn.Write(request); err != nil {
		return nil, err
	}
	reply := make([]byte, pairReplyLimit)
	n, err := conn.Read(reply)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if n == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	return reply[:n], nil
}

func probeRunning(gate bool) error {
	reply, err := supervisorExchange([]byte{winsupervisor.StatusRequest})
	if err != nil {
		return ErrDoctor
	}
	gateUp, nodeUp, ok := winsupervisor.DecodeStatus(reply)
	if !ok || (gate && !gateUp) || (!gate && !nodeUp) {
		return ErrDoctor
	}
	return nil
}

func personLocalData() (string, error) {
	reply, err := supervisorExchange([]byte{winsupervisor.LocalRequest})
	if err != nil {
		return "", ErrDoctor
	}
	path, ok := winsupervisor.DecodeLocal(reply)
	if !ok {
		return "", ErrDoctor
	}
	return path, nil
}
