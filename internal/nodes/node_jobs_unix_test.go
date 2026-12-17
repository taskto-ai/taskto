//go:build linux || darwin

package nodes

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

func TestAJobStartedOnTheNodeKeepsRunningAfterTheNodeIsClosedAndItsSupervisorHoldsTheComputerAwake(t *testing.T) {
	state := t.TempDir()
	first := jobFactory(t, state, NewAwake(true, nil))
	id := "j" + strings.Repeat("ab", 16)
	deadline := time.Now().Add(time.Hour).UnixMilli()
	body := `{"user":7,"job":"` + id + `","conversation":3,"command":"sleep 60","deadline":` + strconv.FormatInt(deadline, 10) + `}`
	rec := jobRequest(t, first.Handler, "POST", "/jobs", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	folder := filepath.Join(state, "jobs", id)
	eventually(t, "the supervisor's hold", func() bool { _, err := os.Stat(filepath.Join(folder, "awake-held")); return err == nil })
	first.Close()
	if _, err := os.Stat(filepath.Join(folder, "awake-released")); err == nil {
		t.Fatal("closing the node released the hold of a running job")
	}
	second := jobFactory(t, state, NewAwake(true, nil))
	defer second.Close()
	rec = jobRequest(t, second.Handler, "GET", "/jobs/"+id+"?user=7", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"running"`) {
		t.Fatalf("after a restart: %d %s", rec.Code, rec.Body)
	}
	rec = jobRequest(t, second.Handler, "POST", "/jobs/"+id+"/stop?user=7", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"stopped"`) {
		t.Fatalf("stop: %d %s", rec.Code, rec.Body)
	}
	eventually(t, "the hold to be released", func() bool { _, err := os.Stat(filepath.Join(folder, "awake-released")); return err == nil })
}

func TestAJobOnAComputerThatKeepsNothingAwakeHoldsNothing(t *testing.T) {
	state := t.TempDir()
	built := jobFactory(t, state, NewAwake(false, nil))
	defer built.Close()
	id := "j" + strings.Repeat("cd", 16)
	deadline := time.Now().Add(time.Hour).UnixMilli()
	body := `{"user":7,"job":"` + id + `","conversation":3,"command":"true","deadline":` + strconv.FormatInt(deadline, 10) + `}`
	if rec := jobRequest(t, built.Handler, "POST", "/jobs", body); rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	eventually(t, "the job to end", func() bool {
		rec := jobRequest(t, built.Handler, "GET", "/jobs/"+id+"?user=7", "")
		return strings.Contains(rec.Body.String(), `"status":"exited"`)
	})
	if _, err := os.Stat(filepath.Join(state, "jobs", id, "awake-held")); err == nil {
		t.Fatal("a computer set to keep nothing awake was held")
	}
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
