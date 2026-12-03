package nodes

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func requestBytes(t *testing.T, r pairRequest) []byte {
	t.Helper()
	body, err := encodePairRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(body)&0xffff)), body...)
}

func TestGateServesRequestsOneAtATimeUntilTheSupervisorCloses(t *testing.T) {
	var input bytes.Buffer
	input.Write(requestBytes(t, testPairRequest()))
	input.Write(binary.BigEndian.AppendUint32(nil, 3))
	input.WriteString("bad")
	input.Write(requestBytes(t, testPairRequest()))
	var output bytes.Buffer
	var seen []pairRequest
	err := servePairRequests(t.Context(), &input, &output, func(_ context.Context, r pairRequest) (pairStatus, string) {
		seen = append(seen, r)
		return pairPaired, "amber moon river"
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("handled %d requests, want 2: the malformed one is answered as a failure and never handled", len(seen))
	}
	want := []pairStatus{pairPaired, pairFailed, pairPaired}
	for i, status := range want {
		got, _, err := readGateReply(&output, uint64(i+1))
		if err != nil || got != status {
			t.Fatalf("reply %d: %v %v, want %v", i, got, err, status)
		}
	}
	if output.Len() != 0 {
		t.Fatal("extra output")
	}
}

func TestGateStopsOnAFrameItCannotResynchronise(t *testing.T) {
	for name, raw := range map[string][]byte{
		"oversized":   binary.BigEndian.AppendUint32(nil, pairRequestLimit+1),
		"zero":        {0, 0, 0, 0},
		"truncated":   append(binary.BigEndian.AppendUint32(nil, 9), 'x'),
		"header only": binary.BigEndian.AppendUint32(nil, 9),
	} {
		var output bytes.Buffer
		called := false
		err := servePairRequests(t.Context(), bytes.NewReader(raw), &output, func(context.Context, pairRequest) (pairStatus, string) { called = true; return pairPaired, "a b c" })
		if err == nil || called || output.Len() != 0 {
			t.Errorf("%s: %v %v %d", name, err, called, output.Len())
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestGateStopsWhenItsReplyPipeIsGone(t *testing.T) {
	input := bytes.NewReader(requestBytes(t, testPairRequest()))
	if err := servePairRequests(t.Context(), input, failingWriter{}, func(context.Context, pairRequest) (pairStatus, string) { return pairRefused, "" }); err == nil {
		t.Fatal("kept serving")
	}
}

func TestGateReplyNeverCarriesWhatTheHandlerWasGiven(t *testing.T) {
	secret := strings.Repeat("k", 43)
	var output bytes.Buffer
	_ = servePairRequests(t.Context(), bytes.NewReader(requestBytes(t, testPairRequest())), &output, func(context.Context, pairRequest) (pairStatus, string) {
		return pairPaired, secret
	})
	reply := output.String()
	if strings.Contains(reply, secret) || strings.Contains(reply, testPairCode()) || len(reply) > 30 {
		t.Fatalf("reply %q", reply)
	}
	got, _, err := readGateReply(&output, 1)
	if err != nil || got != pairFailed {
		t.Fatalf("an invalid phrase must become a failure: %v %v", got, err)
	}
}

func TestGateClaimsExactlyItsTwoPipesAndRefusesAnythingElse(t *testing.T) {
	if mode := os.Getenv("TASKTO_GATE_PAIR_PIPES_CHILD"); mode != "" {
		if mode == "valid" {
			if err := checkGatePairPipes(); err != nil {
				t.Fatal(err)
			}
			request, reply, err := claimGatePairPipes()
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range []*os.File{request, reply} {
				flags, err := unix.FcntlInt(f.Fd(), unix.F_GETFD, 0)
				if err != nil || flags&unix.FD_CLOEXEC == 0 {
					t.Fatal("claimed descriptor can be inherited")
				}
			}
			return
		}
		if checkGatePairPipes() == nil {
			t.Fatal("accepted")
		}
		if _, _, err := claimGatePairPipes(); err == nil {
			t.Fatal("claimed")
		}
		return
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pipes, err := newPairPipes()
	if err != nil {
		t.Fatal(err)
	}
	defer pipes.closeAll()
	null, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = null.Close() }()
	openFifo := func(name string, flag int) *os.File {
		path := filepath.Join(t.TempDir(), name)
		if err := unix.Mkfifo(path, 0600); err != nil {
			t.Fatal(err)
		}
		reader, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reader.Close() })
		if flag == os.O_RDONLY {
			return reader
		}
		writer, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = writer.Close() })
		return writer
	}
	fifoReader, fifoWriter := openFifo("request", os.O_RDONLY), openFifo("reply", os.O_WRONLY)
	for _, tc := range []struct {
		name           string
		request, reply *os.File
	}{
		{"valid", pipes.gateRequest, pipes.gateReply},
		{"swapped", pipes.gateReply, pipes.gateRequest},
		{"writer in the request slot", pipes.supervisorRequest, pipes.gateReply},
		{"reader in the reply slot", pipes.gateRequest, pipes.supervisorReply},
		{"not a pipe", null, null},
		{"a named fifo", fifoReader, fifoWriter},
		{"one pipe for both", pipes.gateRequest, pipes.supervisorRequest},
		{"path-only request", pathOnly(t, pipes.gateRequest), pipes.gateReply},
		{"missing", nil, nil},
	} {
		cmd := exec.Command(binary, "-test.run=^TestGateClaimsExactlyItsTwoPipesAndRefusesAnythingElse$")
		cmd.Env = append(os.Environ(), "TASKTO_GATE_PAIR_PIPES_CHILD="+strings.SplitN(tc.name, " ", 2)[0])
		cmd.ExtraFiles = []*os.File{nil, nil, tc.request, tc.reply}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v: %s", tc.name, err, out)
		}
	}
}

func pathOnly(t *testing.T, f *os.File) *os.File {
	t.Helper()
	fd, err := unix.Open(fmt.Sprintf("/proc/self/fd/%d", f.Fd()), unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	g := os.NewFile(uintptr(fd), "path-only")
	t.Cleanup(func() { _ = g.Close() })
	return g
}
