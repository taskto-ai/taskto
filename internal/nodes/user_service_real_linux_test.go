package nodes

import (
	"bytes"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func realServicePID(t *testing.T, tool userTool) int {
	t.Helper()
	out, err := tool("systemctl", "--user", "show", "-p", "MainPID", "--value", systemdServiceName)
	pid, convErr := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || convErr != nil || pid <= 1 {
		return 0
	}
	return pid
}

func TestARealUserServicePairsConnectsAndComesBackAfterItIsKilled(t *testing.T) {
	account := os.Getenv("TASKTO_USER_SERVICE_IT")
	if account == "" {
		t.Skip("set TASKTO_USER_SERVICE_IT to the name of a disposable account, and TASKTO_NODE_BINARY, to install a real user service as it")
	}
	if current, err := user.Current(); err != nil || current.Username != account {
		t.Fatalf("this is not the disposable account %q", account)
	}
	binary := os.Getenv("TASKTO_NODE_BINARY")
	if binary == "" || !filepath.IsAbs(binary) {
		t.Fatal("TASKTO_NODE_BINARY is not an absolute path")
	}
	if os.Geteuid() == 0 {
		t.Fatal("this test must run as an ordinary account")
	}
	e := newTunnelEnv(t, envOptions{unpaired: true})
	var out bytes.Buffer
	host, err := productionUserServiceHost(&out)
	if err != nil {
		t.Fatal(err)
	}
	host.terminal = func() bool { return true }
	host.program = func() (*os.File, error) { return os.Open(binary) }
	tool := runUserTool(userToolEnv(os.Getuid(), os.Getenv))
	if entries, _ := os.ReadDir(nodeStatePath(host.home)); len(entries) != 0 || host.unitPresent() || pathExists(host.programPath()) || host.backend.inspect().loaded {
		t.Fatal("this account already has node files: the test would replace them")
	}
	t.Cleanup(func() {
		_ = uninstallUserOn(host, true)
		if pid := realServicePID(t, tool); pid != 0 {
			t.Errorf("the node still runs as %d after the uninstall", pid)
		}
	})
	if err := installUserOn(host, false); err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
	pair := exec.CommandContext(t.Context(), binary, "node", "pair", "--server", e.srv.URL, "--code", e.code(1), "--name", "laptop")
	if combined, err := pair.CombinedOutput(); err != nil {
		t.Fatalf("pair: %v\n%s", err, combined)
	}
	var id int64
	if err := e.s.db.QueryRow(`SELECT id FROM nodes ORDER BY id DESC LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if w := e.request("POST", "/api/me/nodes/"+strconv.FormatInt(id, 10)+"/confirm", `{"password":"`+testPassword+`","workspaces":[1,3]}`, 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	eventuallyWithin(t, 90*time.Second, "the service's node to connect", func() bool { return e.s.Online(id) })
	first := realServicePID(t, tool)
	if first == 0 {
		t.Fatal("the service manager reports no process")
	}
	if err := syscall.Kill(first, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventuallyWithin(t, 30*time.Second, "the killed node to leave", func() bool { return !e.s.Online(id) })
	eventuallyWithin(t, 120*time.Second, "the service manager's new node to connect", func() bool { return e.s.Online(id) })
	if second := realServicePID(t, tool); second == 0 || second == first {
		t.Fatalf("the process after the kill is %d, before it %d", second, first)
	}
	doctor, err := productionUserDoctorHost(&out)
	if err != nil {
		t.Fatal(err)
	}
	var report bytes.Buffer
	if err := userDoctorOn(doctor, "", false, &report); err != nil {
		t.Fatalf("doctor on the real install: %v\n%s", err, report.String())
	}
}
