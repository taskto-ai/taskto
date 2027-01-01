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
		os.Exit(Supervise(os.Args[2], testHold))
	}
	if len(os.Args) > 2 && os.Args[1] == "sleeper" {
		_ = os.WriteFile(os.Args[2], []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if len(os.Args) > 2 && os.Args[1] == "escapee" {
		os.Exit(runEscapee(os.Args[2]))
	}
	os.Exit(m.Run())
}

func testHold() func() {
	if path := os.Getenv("TASKTO_TEST_HOLD"); path != "" {
		_ = os.WriteFile(path+".held", []byte("held"), 0o600)
		if until := os.Getenv("TASKTO_TEST_HOLD_UNTIL"); until != "" {
			for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
				if _, err := os.Stat(until); err == nil {
					break
				}
			}
		}
		return func() { _ = os.WriteFile(path+".released", []byte("released"), 0o600) }
	}
	return func() {}
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "j" + hex.EncodeToString(b[:])
}

func newEngine(t *testing.T, root string) *Engine {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(Config{Root: root, Exe: exe, Env: DefaultEnv()})
	if err != nil {
		t.Fatal(err)
	}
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
