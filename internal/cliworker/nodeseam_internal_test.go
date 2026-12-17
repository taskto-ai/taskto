package cliworker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

type codedError struct{ code int }

func (e codedError) Error() string { return "coded" }

func (e codedError) ExitCode() int { return e.code }

func TestExitCodeOfReadsAnyErrorThatCarriesOne(t *testing.T) {
	if code, ok := exitCodeOf(fmt.Errorf("wrapped: %w", codedError{3})); !ok || code != 3 {
		t.Fatal("a wrapped exit code is not read", code, ok)
	}
	if _, ok := exitCodeOf(errors.New("plain")); ok {
		t.Fatal("an error without an exit code reads as an exit")
	}
	if _, ok := exitCodeOf(nil); ok {
		t.Fatal("no error reads as an exit")
	}
	if runtime.GOOS == "windows" {
		return
	}
	err := exec.Command("sh", "-c", "exit 4").Run()
	if code, ok := exitCodeOf(err); !ok || code != 4 {
		t.Fatal("a process's exit status is not read", code, ok)
	}
}

func TestNodeHelperSeamTakesTheHelperRequestsInsteadOfAProcess(t *testing.T) {
	w := &Worker{node: &nodeState{}}
	var seen helperRequest
	w.node.helper = func(_ context.Context, req helperRequest, streams helperStreams) error {
		seen = req
		_, err := io.WriteString(streams.stdout, `{"exists":true}`)
		return err
	}
	out, _, err := w.runHelper(context.Background(), account{}, helperRequest{Op: "slot", CLI: Claude, Slot: "2"})
	if err != nil || strings.TrimSpace(string(out)) != `{"exists":true}` {
		t.Fatal("the seam did not answer", string(out), err)
	}
	if seen.Op != "slot" || seen.CLI != Claude || seen.Slot != "2" {
		t.Fatal("the seam saw another request", seen)
	}
	w.node.helper = func(ctx context.Context, _ helperRequest, _ helperStreams) error {
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := w.runHelper(ctx, account{}, helperRequest{Op: "slot", CLI: Claude}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("the seam's wait was not bounded by the caller", err)
	}
}
