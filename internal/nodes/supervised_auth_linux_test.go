package nodes

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const supervisedFixtureBinary = "/fixture/taskto"

func TestSupervisedAuthentication(t *testing.T) {
	switch os.Getenv("TASKTO_AUTH_FIXTURE") {
	case "node":
		err := NodeEntry()
		if want := os.Getenv("TASKTO_AUTH_NODE_WANT"); err == nil || err.Error() != want {
			t.Fatalf("node: %v, want %s", err, want)
		}
		return
	case "gate-setup":
		var pid int32
		if _, err := fmt.Sscan(os.Getenv("TASKTO_AUTH_PID"), &pid); err != nil {
			t.Fatal(err)
		}
		m := supervisorMetadata{GateUID: 12345, GateGID: 12346, NodeUID: 12347, NodeGID: 12348, NodeHome: "/home/person"}
		if os.Getenv("TASKTO_AUTH_MISMATCH") == "node" {
			m.NodeUID++
		}
		if err := installGateMetadata(gateMetadata{m, pid}); err != nil {
			t.Fatal(err)
		}
		if err := unix.Setgroups([]int{}); err != nil {
			t.Fatal(err)
		}
		if err := unix.Setresgid(12346, 12346, 12346); err != nil {
			t.Fatal(err)
		}
		if err := unix.Setresuid(12345, 12345, 12345); err != nil {
			t.Fatal(err)
		}
		if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("TASKTO_SUPERVISED_ACTUAL_TEST") == "1" {
			if err := unix.Exec(supervisedFixtureBinary, []string{supervisedFixtureBinary, "node", "gate"}, []string{"PATH=/usr/bin:/bin"}); err != nil {
				t.Fatal(err)
			}
		}
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		if err := unix.Exec(binary, []string{binary, "-test.run=^TestSupervisedAuthentication$"}, []string{"TASKTO_AUTH_FIXTURE=gate", "TASKTO_AUTH_MISMATCH=" + os.Getenv("TASKTO_AUTH_MISMATCH"), "TASKTO_AUTH_GATE_WANT=" + os.Getenv("TASKTO_AUTH_GATE_WANT")}); err != nil {
			t.Fatal(err)
		}
	case "gate":
		err := GateEntry()
		want := "gate runtime is not yet available"
		if os.Getenv("TASKTO_AUTH_MISMATCH") == "node" {
			want = "node identity mismatch"
		}
		if override := os.Getenv("TASKTO_AUTH_GATE_WANT"); override != "" {
			want = override
		}
		if err == nil || err.Error() != want {
			t.Fatalf("gate: %v, want %s", err, want)
		}
		if _, err := unix.FcntlInt(gateSocketFD, unix.F_GETFD, 0); err == nil {
			t.Fatal("gate socket left open")
		}
		return
	}
	if os.Getenv("TASKTO_BOOTSTRAP_TEST") != "1" {
		t.Skip("requires disposable privileged Linux container")
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const notYet = "node runtime is not yet available"
	const gateNotYet = "gate runtime is not yet available"
	const gateRefused = "node closed before completing its frame: unexpected EOF"
	for _, tc := range []struct {
		mismatch, nodeWant, gateWant string
		edit                         func(*gateIdentity)
		traceNode                    bool
		pair                         func(*testing.T, *pairPipes, *exec.Cmd, <-chan struct{})
	}{
		{mismatch: "none", nodeWant: notYet, gateWant: gateNotYet},
		{mismatch: "pairing", nodeWant: notYet, gateWant: gateNotYet, pair: pairThroughTheRunningGate},
		{mismatch: "node", nodeWant: "invalid gate authentication message", gateWant: "node identity mismatch", pair: noPairingBeforeTheExchange},
		{mismatch: "gate pid", nodeWant: "gate identity mismatch", gateWant: gateRefused, edit: func(id *gateIdentity) { id.PID++ }, pair: noPairingBeforeTheExchange},
		{mismatch: "gate uid", nodeWant: "gate identity mismatch", gateWant: gateRefused, edit: func(id *gateIdentity) { id.UID++ }, pair: noPairingBeforeTheExchange},
		{mismatch: "gate gid", nodeWant: "gate identity mismatch", gateWant: gateRefused, edit: func(id *gateIdentity) { id.GID++ }, pair: noPairingBeforeTheExchange},
		{mismatch: "traced node thread", gateWant: ErrNodeNotProtected.Error(), traceNode: true},
	} {
		t.Run(tc.mismatch, func(t *testing.T) {
			ipc, err := newSupervisorIPC()
			if err != nil {
				t.Fatal(err)
			}
			defer ipc.close()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			node := exec.CommandContext(ctx, binary, "-test.run=^TestSupervisedAuthentication$")
			node.Env = []string{"TASKTO_AUTH_FIXTURE=node", "TASKTO_AUTH_NODE_WANT=" + tc.nodeWant}
			actual := os.Getenv("TASKTO_SUPERVISED_ACTUAL_TEST")
			if actual == "1" {
				node = exec.CommandContext(ctx, supervisedFixtureBinary, "node", "run")
				node.Env = []string{"PATH=/usr/bin:/bin"}
			}
			node.ExtraFiles = []*os.File{ipc.nodeSocket, ipc.readinessWriter, ipc.identityReader}
			node.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 12347, Gid: 12348, Groups: []uint32{}}}
			var nodeOutput bytes.Buffer
			node.Stdout, node.Stderr = &nodeOutput, &nodeOutput
			if err := node.Start(); err != nil {
				t.Fatal(err)
			}
			nodeExit := make(chan error, 1)
			nodeDone := make(chan struct{})
			if tc.pair != nil {
				go func() {
					err := node.Wait()
					nodeExit <- err
					close(nodeDone)
				}()
			}
			t.Cleanup(func() {
				if tc.pair != nil {
					_ = node.Process.Kill()
					return
				}
				if node.ProcessState == nil {
					_ = node.Process.Kill()
					_ = node.Wait()
				}
			})
			_ = ipc.nodeSocket.Close()
			_ = ipc.readinessWriter.Close()
			_ = ipc.identityReader.Close()
			ipc.identityReader = nil
			if err := awaitNodeReady(ipc.readinessReader, time.Now().Add(5*time.Second)); err != nil {
				t.Fatal(err)
			}
			if tc.traceNode {
				traceThread(t, node.Process.Pid, workerThread(t, node.Process.Pid))
			}
			authMismatch := "none"
			if tc.mismatch == "node" {
				authMismatch = "node"
			}
			gate := exec.CommandContext(ctx, binary, "-test.run=^TestSupervisedAuthentication$")
			gate.Env = []string{"TASKTO_AUTH_FIXTURE=gate-setup", fmt.Sprintf("TASKTO_AUTH_PID=%d", node.Process.Pid), "TASKTO_AUTH_MISMATCH=" + authMismatch, "TASKTO_AUTH_GATE_WANT=" + tc.gateWant, "TASKTO_SUPERVISED_ACTUAL_TEST=" + actual}
			pipes := testPairPipes(t)
			gate.ExtraFiles = []*os.File{ipc.supervisorSocket, ipc.supervisorSocket, pipes.gateRequest, pipes.gateReply}
			var gateOutput bytes.Buffer
			gate.Stdout, gate.Stderr = &gateOutput, &gateOutput
			if err := gate.Start(); err != nil {
				t.Fatal(err)
			}
			identity := gateIdentity{PID: testPID(gate.Process.Pid), UID: 12345, GID: 12346}
			if tc.edit != nil {
				tc.edit(&identity)
			}
			if err := deliverGateIdentity(ipc.identityWriter, identity); err != nil {
				t.Fatal(err)
			}
			ipc.identityWriter = nil
			pipes.closeGateEnds()
			if tc.pair != nil {
				tc.pair(t, pipes, gate, nodeDone)
			}
			_ = pipes.supervisorRequest.Close()
			gateErr := gate.Wait()
			out := gateOutput.String()
			if actual == "1" {
				if gateErr == nil || !strings.Contains(out, tc.gateWant) {
					t.Fatalf("actual gate: %s %v, want %s", out, gateErr, tc.gateWant)
				}
			} else if gateErr != nil || !strings.Contains(out, "PASS") {
				t.Fatalf("gate: %s %v", out, gateErr)
			}
			if err := ipc.supervisorSocket.Close(); err != nil {
				t.Fatal(err)
			}
			if tc.traceNode {
				return
			}
			var nodeErr error
			if tc.pair != nil {
				nodeErr = <-nodeExit
			} else {
				nodeErr = node.Wait()
			}
			if actual == "1" {
				if nodeErr == nil || !strings.Contains(nodeOutput.String(), tc.nodeWant) {
					t.Fatalf("actual node: %s %v, want %s", nodeOutput.String(), nodeErr, tc.nodeWant)
				}
			} else if nodeErr != nil {
				t.Fatalf("node: %s %v", nodeOutput.String(), nodeErr)
			}
		})
	}
}

func pairThroughTheRunningGate(t *testing.T, pipes *pairPipes, gate *exec.Cmd, nodeDone <-chan struct{}) {
	t.Helper()
	select {
	case <-nodeDone:
	case <-time.After(10 * time.Second):
		t.Fatal("the node had not finished its exchange when the first request was sent: the gate must read no request before the compatibility exchange is complete")
	}
	relay := &pairRelay{timeout: 15 * time.Second}
	relay.attach(pipes)
	body, err := encodePairRequest(testPairRequest())
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if status, phrase := relay.submit(body); status != pairFailed || phrase != "" {
			t.Fatalf("request %d: %d %q: the running gate must read it from descriptor 5 and answer on descriptor 6", i, status, phrase)
		}
	}
	for _, name := range []string{"cmdline", "environ"} {
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/%s", gate.Process.Pid, name))
		if err != nil || bytes.Contains(raw, []byte(testPairCode())) {
			t.Fatalf("gate %s: %v", name, err)
		}
	}
}

func noPairingBeforeTheExchange(t *testing.T, pipes *pairPipes, _ *exec.Cmd, _ <-chan struct{}) {
	t.Helper()
	relay := &pairRelay{timeout: 15 * time.Second}
	relay.attach(pipes)
	body, err := encodePairRequest(testPairRequest())
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := relay.submit(body); status != pairFailed {
		t.Fatalf("status %d", status)
	}
	if status, _ := relay.submit(body); status != pairNotRunning {
		t.Fatalf("a gate whose exchange failed read a request: status %d", status)
	}
}
