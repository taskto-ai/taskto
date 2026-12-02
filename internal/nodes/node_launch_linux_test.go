package nodes

import (
	"context"
	"io"
	"os"
	"os/exec"
	"reflect"
	"testing"
)

func TestPrepareNodeChild(t *testing.T) {
	ipc, err := newSupervisorIPC()
	if err != nil {
		t.Fatal(err)
	}
	defer ipc.close()
	cmd, err := prepareNodeChild(context.Background(), 1234, 5678, ipc)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != nodeExecutable || !reflect.DeepEqual(cmd.Args, []string{nodeExecutable, "node", "run"}) {
		t.Fatalf("unexpected executable: %q %q", cmd.Path, cmd.Args)
	}
	if !reflect.DeepEqual(cmd.Env, []string{"PATH=/usr/bin:/bin", "LANG=C"}) {
		t.Fatalf("unexpected environment: %q", cmd.Env)
	}
	cred := cmd.SysProcAttr.Credential
	if cred == nil || cred.Uid != 1234 || cred.Gid != 5678 || cred.NoSetGroups || cred.Groups == nil || len(cred.Groups) != 0 {
		t.Fatalf("unexpected credentials: %+v", cred)
	}
	if nodeSocketFD != 3 || nodeReadinessFD != 4 || nodeIdentityFD != 5 || !reflect.DeepEqual(cmd.ExtraFiles, []*os.File{ipc.nodeSocket, ipc.readinessWriter, ipc.identityReader}) {
		t.Fatalf("unexpected descriptor mapping: %v", cmd.ExtraFiles)
	}
}

func TestPrepareNodeChildRejectsInvalidIdentityAndIPC(t *testing.T) {
	ipc, err := newSupervisorIPC()
	if err != nil {
		t.Fatal(err)
	}
	defer ipc.close()
	var noContext context.Context
	if cmd, err := prepareNodeChild(noContext, 1, 1, ipc); err == nil || cmd != nil {
		t.Fatal("accepted a missing context")
	}
	for _, tc := range []struct {
		uid, gid uint32
		ipc      *supervisorIPC
	}{
		{0, 1, ipc}, {1, 0, ipc}, {^uint32(0), 1, ipc}, {1, ^uint32(0), ipc}, {1, 1, nil}, {1, 1, &supervisorIPC{}}, {1, 1, &supervisorIPC{nodeSocket: ipc.nodeSocket}}, {1, 1, &supervisorIPC{readinessWriter: ipc.readinessWriter}}, {1, 1, &supervisorIPC{nodeSocket: ipc.nodeSocket, readinessWriter: ipc.readinessWriter}}, {1, 1, &supervisorIPC{nodeSocket: ipc.nodeSocket, readinessWriter: ipc.readinessWriter, identityWriter: ipc.identityWriter}},
	} {
		if cmd, err := prepareNodeChild(context.Background(), tc.uid, tc.gid, tc.ipc); err == nil || cmd != nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}

func TestNodeChildDescriptorMapping(t *testing.T) {
	ipc, err := newSupervisorIPC()
	if err != nil {
		t.Fatal(err)
	}
	defer ipc.close()
	cmd, err := prepareNodeChild(context.Background(), 1234, 5678, ipc)
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd.Path = fixture
	cmd.Args = []string{fixture, "-c", "printf socket >&3; printf ready >&4; read line <&5; printf \"$line\" >&3"}
	cmd.SysProcAttr = nil
	if _, err := ipc.identityWriter.WriteString("identity\n"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	for _, file := range []*os.File{ipc.nodeSocket, ipc.readinessWriter} {
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		file *os.File
		want string
	}{{ipc.supervisorSocket, "socketidentity"}, {ipc.readinessReader, "ready"}} {
		b := make([]byte, len(tc.want))
		if _, err := io.ReadFull(tc.file, b); err != nil || string(b) != tc.want {
			t.Fatalf("read %s: %q, %v", tc.file.Name(), b, err)
		}
	}
}
