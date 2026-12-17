package winproc

import (
	"context"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
)

type Exchange func(context.Context, io.Writer, io.Reader) error

var ErrCleanup = errors.New("the Windows CLI job did not finish cleanup")

type ExitError struct{ Code uint32 }

func (e *ExitError) Error() string { return "the Windows CLI job exited with a failure status" }

func (e *ExitError) Is(target error) bool { return target == ErrLaunch }

func (e *ExitError) ExitCode() int { return int(e.Code) }

func (c Command) Exchange(ctx context.Context, talk Exchange) error {
	return c.exchange(ctx, talk, false)
}

func (c Command) ExchangeCombined(ctx context.Context, talk Exchange) error {
	return c.exchange(ctx, talk, true)
}

func (c Command) exchange(ctx context.Context, talk Exchange, combined bool) error {
	token := windows.GetCurrentProcessToken()
	if err := privcheck.Ordinary(token); err != nil {
		return err
	}
	owner, err := winsec.UserSID(token)
	if err != nil {
		return err
	}
	p := winsec.Private{Owner: owner}
	if talk == nil || c.ConfigKey == "" || c.ChromePipes != [2]*os.File{} ||
		p.CheckDir(c.Config) != nil || p.CheckDir(c.Dir) != nil {
		return ErrLaunch
	}
	childIn, send, err := p.Pipe()
	if err != nil {
		return err
	}
	defer send.Close()
	defer childIn.Close()
	receive, childOut, err := p.Pipe()
	if err != nil {
		return err
	}
	defer receive.Close()
	defer childOut.Close()
	discard, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer discard.Close()
	failures := discard
	if combined {
		failures = childOut
	}
	c.Stdio = [3]*os.File{childIn, childOut, failures}
	if err := ctx.Err(); err != nil {
		return err
	}
	tree, err := c.Start()
	if err != nil {
		return err
	}
	_ = childIn.Close()
	_ = childOut.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	live, ended := context.WithCancel(ctx)
	defer ended()
	stopped := make(chan error, 1)
	go func() {
		select {
		case <-tree.done:
		case <-ctx.Done():
		}
		ended()
		stopped <- tree.Stop(0)
	}()
	err = talk(live, send, receive)
	_ = send.Close()
	if err != nil {
		cancel()
	}
	if stopErr := <-stopped; stopErr != nil {
		return ErrCleanup
	}
	exit, waitErr := tree.Wait()
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if waitErr != nil {
		return ErrLaunch
	}
	if exit != 0 {
		return &ExitError{Code: exit}
	}
	return nil
}
