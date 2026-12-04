package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTheNodeEntriesTakeOnlyTheArgumentsTheyName(t *testing.T) {
	for _, args := range [][]string{
		{"supervise", "extra"},
		{"uninstall", "extra"},
		{"doctor"},
		{"supervise", "--user", "x"},
		{"bogus"},
	} {
		if err := runNodeGate(args); err == nil || err.Error() != "node gate takes no arguments" {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestInstallTakesOnlyAUserFlag(t *testing.T) {
	var got []string
	install := func(login string) error { got = append(got, login); return nil }
	if err := runNodeInstall(nil, install); err != nil {
		t.Fatal(err)
	}
	if err := runNodeInstall([]string{"--user", "person"}, install); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"person"}, {"--unknown"}, {"--user"}, {"--user", "a", "b"}} {
		if err := runNodeInstall(bad, install); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if len(got) != 2 || got[0] != "" || got[1] != "person" {
		t.Fatalf("calls %q", got)
	}
}

func TestTheSupervisorStopsOnSIGTERMAndSIGINTAndReturnsWhatItsEntryReturns(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		started := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- runNodeSupervise(func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			})
		}()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("the entry did not start")
		}
		time.Sleep(50 * time.Millisecond)
		if err := syscall.Kill(os.Getpid(), sig); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%v: %v", sig, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%v did not stop the supervisor", sig)
		}
	}
	if err := runNodeSupervise(func(context.Context) error { return context.Canceled }); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancel nobody asked for was hidden: %v", err)
	}
	want := errors.New("entry failed")
	if err := runNodeSupervise(func(context.Context) error { return want }); !errors.Is(err, want) {
		t.Fatalf("error %v", err)
	}
}

func TestNodeRunTakesOnlyTheBrowserFlags(t *testing.T) {
	got, err := parseNodeRun(nil)
	if err != nil || got.Chrome != "" || got.AllowLAN {
		t.Fatalf("%+v, %v", got, err)
	}
	got, err = parseNodeRun([]string{"--chrome", "/opt/chrome/chrome", "--allow-lan"})
	if err != nil || got.Chrome != "/opt/chrome/chrome" || !got.AllowLAN {
		t.Fatalf("%+v, %v", got, err)
	}
	for _, bad := range [][]string{
		{"extra"},
		{"--chrome"},
		{"--chrome="},
		{"--chrome", ""},
		{"--chrome=", "--allow-lan"},
		{"--chrome=", "--chrome", "/opt/chrome/chrome"},
		{"--chrome", "/opt/chrome/chrome", "--chrome="},
		{"--chrome", "/opt/a", "--chrome", "/opt/b"},
		{"--chrome", "chrome"},
		{"--chrome", "/opt/../chrome"},
		{"--chrome", "/opt/chrome/"},
		{"--chrome", "/opt/chrome\x00x"},
		{"--unknown"},
		{"--user", "x"},
		{"--allow-lan=maybe"},
		{"--allow-lan", "extra"},
	} {
		if _, err := parseNodeRun(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := runNodeGate([]string{"run", "--chrome", "relative"}); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("run with a relative path: %v", err)
	}
}
