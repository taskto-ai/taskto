package winsupervisor

import (
	"context"
	"os"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winpipe"
)

func Pair(person, gate *windows.SID, attach func(request, reply *os.File) func()) func(context.Context, Session) {
	return func(ctx context.Context, session Session) { _ = runBoth(ctx, session, person, gate, attach) }
}

func gateArguments(person *windows.SID) func(gateHandles) []string {
	return func(h gateHandles) []string {
		return append([]string{"node", "gate", "--person", person.String()}, h.args()...)
	}
}

func runBoth(ctx context.Context, session Session, person, gate *windows.SID, attach func(request, reply *os.File) func()) error {
	program, file, err := trustedProgram()
	if err != nil {
		emit(EventGateRefused)
		return err
	}
	defer file.Close()
	token, err := gateToken(gate)
	if err != nil {
		emit(EventGateRefused)
		return err
	}
	defer token.Close()
	name := winpipe.NewName()
	g, err := startGate(token, person, gate, program, name, gateArguments(person))
	if err != nil {
		emit(EventGateRefused)
		return err
	}
	defer g.Stop()
	if err := g.AwaitReady(ctx); err != nil {
		if ctx.Err() == nil {
			emit(EventGateRefused)
		}
		return err
	}
	if local, err := session.Token.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil {
		health.localData.Store(&local)
	}
	health.gate.Store(true)
	emit(EventGateStarted)
	defer func() {
		health.gate.Store(false)
		health.localData.Store(nil)
		emit(EventGateEnded)
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-g.Exited():
			cancel()
		case <-ctx.Done():
		}
	}()
	if attach != nil {
		defer attach(g.Request, g.Reply)()
	}
	err = RunNode(ctx, session, person, g.ID, name, g.Publish)
	if err != nil && ctx.Err() == nil {
		emit(EventNodeRefused)
	}
	return err
}
