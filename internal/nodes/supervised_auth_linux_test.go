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
		if err == nil || err.Error() != "node runtime is not yet available" {
			t.Fatalf("node: %v", err)
		}
		return
	case "gate-setup":
		var pid int32
		if _, err := fmt.Sscan(os.Getenv("TASKTO_AUTH_PID"), &pid); err != nil {
			t.Fatal(err)
		}
		m := supervisorMetadata{GateUID: 12345, GateGID: 12346, NodeUID: 12347, NodeGID: 12348, NodeHome: "/home/person"}
		if os.Getenv("TASKTO_AUTH_MISMATCH") == "1" {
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
		if err := unix.Exec(binary, []string{binary, "-test.run=^TestSupervisedAuthentication$"}, []string{"TASKTO_AUTH_FIXTURE=gate", "TASKTO_AUTH_MISMATCH=" + os.Getenv("TASKTO_AUTH_MISMATCH")}); err != nil {
			t.Fatal(err)
		}
	case "gate":
		err := GateEntry()
		want := "gate runtime is not yet available"
		if os.Getenv("TASKTO_AUTH_MISMATCH") == "1" {
			want = "node identity mismatch"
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
	for _, mismatch := range []string{"0", "1"} {
		t.Run(mismatch, func(t *testing.T) {
			ipc, err := newSupervisorIPC()
			if err != nil {
				t.Fatal(err)
			}
			defer ipc.close()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			node := exec.CommandContext(ctx, binary, "-test.run=^TestSupervisedAuthentication$")
			node.Env = []string{"TASKTO_AUTH_FIXTURE=node"}
			actual := os.Getenv("TASKTO_SUPERVISED_ACTUAL_TEST")
			if actual == "1" {
				node = exec.CommandContext(ctx, supervisedFixtureBinary, "node", "run")
				node.Env = []string{"PATH=/usr/bin:/bin"}
			}
			node.ExtraFiles = []*os.File{ipc.nodeSocket, ipc.readinessWriter}
			node.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 12347, Gid: 12348, Groups: []uint32{}}}
			var nodeOutput bytes.Buffer
			node.Stdout, node.Stderr = &nodeOutput, &nodeOutput
			if err := node.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if node.ProcessState == nil {
					_ = node.Process.Kill()
					_ = node.Wait()
				}
			}()
			_ = ipc.nodeSocket.Close()
			_ = ipc.readinessWriter.Close()
			if err := awaitNodeReady(ipc.readinessReader, time.Now().Add(5*time.Second)); err != nil {
				t.Fatal(err)
			}
			gate := exec.CommandContext(ctx, binary, "-test.run=^TestSupervisedAuthentication$")
			gate.Env = []string{"TASKTO_AUTH_FIXTURE=gate-setup", fmt.Sprintf("TASKTO_AUTH_PID=%d", node.Process.Pid), "TASKTO_AUTH_MISMATCH=" + mismatch, "TASKTO_SUPERVISED_ACTUAL_TEST=" + actual}
			gate.ExtraFiles = []*os.File{ipc.supervisorSocket, ipc.supervisorSocket}
			out, err := gate.CombinedOutput()
			if actual == "1" {
				want := "gate runtime is not yet available"
				if mismatch == "1" {
					want = "node identity mismatch"
				}
				if err == nil || !strings.Contains(string(out), want) {
					t.Fatalf("actual gate: %s %v, want %s", out, err, want)
				}
			} else if err != nil || !strings.Contains(string(out), "PASS") {
				t.Fatalf("gate: %s %v", out, err)
			}
			if err := ipc.supervisorSocket.Close(); err != nil {
				t.Fatal(err)
			}
			err = node.Wait()
			if actual == "1" {
				if err == nil || !strings.Contains(nodeOutput.String(), "node runtime is not yet available") {
					t.Fatalf("actual node: %s %v", nodeOutput.String(), err)
				}
			} else if err != nil {
				t.Fatalf("node: %s %v", nodeOutput.String(), err)
			}
		})
	}
}
