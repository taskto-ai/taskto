package winproc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
)

type Exchange func(context.Context, io.Writer, io.Reader) error

var ErrCleanup = errors.New("the Windows CLI job did not finish cleanup")

func (c Command) Exchange(ctx context.Context, talk Exchange) error {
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
		return fmt.Errorf("%w: precondition %v %v", ErrLaunch, p.CheckDir(c.Config), p.CheckDir(c.Dir))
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
	c.Stdio = [3]*os.File{childIn, childOut, discard}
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
	if waitErr != nil || exit != 0 {
		return fmt.Errorf("%w: exit %d %v", ErrLaunch, exit, waitErr)
	}
	return nil
}
