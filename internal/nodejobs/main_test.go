package nodejobs

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == SuperviseArg {
		os.Exit(Supervise(os.Args[2]))
	}
	if len(os.Args) > 2 && os.Args[1] == "sleeper" {
		_ = os.WriteFile(os.Args[2], []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "j" + hex.EncodeToString(b[:])
}

func newEngine(t *testing.T, root string, hold func() func()) *Engine {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(Config{Root: root, Exe: exe, Env: DefaultEnv(), Hold: hold, Poll: 40 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e
}

func request(t *testing.T, command string, within time.Duration) Request {
	t.Helper()
	return Request{ID: newID(), User: 7, Conversation: 11, Command: command, Dir: t.TempDir(), Deadline: time.Now().Add(within).UnixMilli()}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func statusOf(t *testing.T, e *Engine, id string) Status {
	t.Helper()
	info, err := e.Get(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	return info.Status
}
