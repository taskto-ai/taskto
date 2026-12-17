//go:build linux || darwin

package nodes

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func jobRequest(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-Taskto-Identity", testAccount.Identity)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func jobFactory(t *testing.T, state string, awake *Awake) NodeCLIWorker {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	built, err := NewNodeCLIFactory(NodeCLIConfig{State: state, Dirs: []string{t.TempDir()}, JobsExe: exe, Awake: awake})(testAccount)
	if err != nil {
		t.Fatal(err)
	}
	return built
}

func TestAJobStartedOnTheNodeKeepsRunningAfterTheNodeIsClosedAndHoldsTheComputerAwake(t *testing.T) {
	state := t.TempDir()
	var holds, releases atomic.Int32
	awake := newAwakeWith(true, func(func(time.Duration)) (func(), error) {
		holds.Add(1)
		return func() { releases.Add(1) }, nil
	}, nil)
	first := jobFactory(t, state, awake)
	id := "j" + strings.Repeat("ab", 16)
	deadline := time.Now().Add(time.Hour).UnixMilli()
	body := `{"user":7,"job":"` + id + `","conversation":3,"command":"sleep 60","deadline":` + strconv.FormatInt(deadline, 10) + `}`
	rec := jobRequest(t, first.Handler, "POST", "/jobs", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if holds.Load() != 1 {
		t.Fatalf("the computer was held %d times while a job runs", holds.Load())
	}
	first.Close()
	if _, err := os.Stat(filepath.Join(state, "jobs", id)); err != nil {
		t.Fatalf("the job's folder is not under the node's state: %v", err)
	}
	second := jobFactory(t, state, awake)
	defer second.Close()
	rec = jobRequest(t, second.Handler, "GET", "/jobs/"+id+"?user=7", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"running"`) {
		t.Fatalf("after a restart: %d %s", rec.Code, rec.Body)
	}
	rec = jobRequest(t, second.Handler, "POST", "/jobs/"+id+"/stop?user=7", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"stopped"`) {
		t.Fatalf("stop: %d %s", rec.Code, rec.Body)
	}
	eventually(t, "the hold to be released", func() bool { return releases.Load() >= 1 })
}

func TestTheNodesJobEngineHasTheEnvironmentOfAJobAndNoSecrets(t *testing.T) {
	t.Setenv("TASKTO_SECRET_FOR_TEST", "hunter2")
	env := jobEnvironment([]string{"/extra/bin"})
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "hunter2") || strings.Contains(joined, "TASKTO_SECRET") {
		t.Fatalf("a secret reached a job's environment: %q", joined)
	}
	if !strings.Contains(joined, "/extra/bin") {
		t.Fatalf("the node's tool folders are not on the job's PATH: %q", joined)
	}
}
