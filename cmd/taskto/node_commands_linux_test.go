package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestTheNodeEntriesTakeOnlyTheArgumentsTheyName(t *testing.T) {
	for _, args := range [][]string{
		{"supervise", "extra"},
		{"uninstall", "extra"},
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

func TestDoctorTakesOnlyAServerFlagAndPrintsThroughTheWriterItIsGiven(t *testing.T) {
	var servers []string
	doctor := func(server string, out io.Writer) error {
		servers = append(servers, server)
		_, _ = io.WriteString(out, "line\n")
		return nil
	}
	var out bytes.Buffer
	if err := runNodeDoctor(nil, &out, doctor); err != nil || out.String() != "line\n" {
		t.Fatalf("%v %q", err, out.String())
	}
	if err := runNodeDoctor([]string{"--server", "https://taskto.example"}, &out, doctor); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"https://taskto.example"}, {"--unknown"}, {"--server"}, {"--server", "a", "b"}, {"--user", "x"}} {
		if err := runNodeDoctor(bad, &out, doctor); err == nil || err.Error() != "usage: taskto node doctor [--server <url>]" {
			t.Errorf("%v accepted: %v", bad, err)
		}
	}
	if len(servers) != 2 || servers[0] != "" || servers[1] != "https://taskto.example" {
		t.Fatalf("calls %q", servers)
	}
}

func TestDoctorsFailureReachesTheExitStatus(t *testing.T) {
	want := errors.New("some checks failed")
	if err := runNodeDoctor(nil, io.Discard, func(string, io.Writer) error { return want }); !errors.Is(err, want) {
		t.Fatalf("%v", err)
	}
}

func TestAFailedNodeCommandExitsWithAnErrorStatus(t *testing.T) {
	if status := subcommand("node", []string{"doctor", "extra"}); status != 1 {
		t.Fatalf("status %d", status)
	}
}

func TestTheNodeCommandRoutesDoctorToItsEntry(t *testing.T) {
	if err := runNodeGate([]string{"doctor", "extra"}); err == nil || err.Error() != "usage: taskto node doctor [--server <url>]" {
		t.Fatalf("%v", err)
	}
}
