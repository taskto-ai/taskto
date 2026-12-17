package winsupervisor

import (
	"context"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winpipe"
)

func Pair(person, gate *windows.SID) func(context.Context, Session) {
	return func(ctx context.Context, session Session) { _ = runBoth(ctx, session, person, gate) }
}

func gateArguments(name string, person *windows.SID) func(gateHandles) []string {
	return func(h gateHandles) []string {
		return append([]string{"node", "gate", "--pipe", name, "--person", person.String()}, h.args()...)
	}
}

func runBoth(ctx context.Context, session Session, person, gate *windows.SID) error {
	program, file, err := trustedProgram()
	if err != nil {
		return err
	}
	defer file.Close()
	token, err := gateToken(person, gate)
	if err != nil {
		return err
	}
	defer token.Close()
	name := winpipe.NewName()
	g, err := startGate(token, person, gate, program, gateArguments(name, person))
	if err != nil {
		return err
	}
	defer g.Stop()
	if err := g.AwaitReady(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-g.Exited():
			cancel()
		case <-ctx.Done():
		}
	}()
	return RunNode(ctx, session, person, g.ID, name, g.Publish)
}
