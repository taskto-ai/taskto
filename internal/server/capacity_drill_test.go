//go:build unix

package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/hostreport"
	"taskto.ai/taskto/internal/quota"
)

const drillBody = `{"version":1,"collected":"2026-12-10T03:00:00Z","result":"passed","snapshot_age_seconds":3600,"fetch_ms":1200,"restore_ms":30000,"verify_ms":4000,"healthy_ms":9000,"bytes":5000}` + "\n"

func drillStack(t *testing.T, dir string, now time.Time) *stack {
	t.Helper()
	return newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		o.Quota = quota.New(sqlDB, quota.Limits{}, o.Search.Knowledge())
		o.HostMetrics = hostmetrics.New(hostmetrics.Options{Dir: "data", Disk: disk(1000, 600, 400, 300)})
		o.CapacityClock = func() time.Time { return now }
		o.RestoreDrillDir = dir
		o.CapacityOwner = ownerOf(t, dir)
		o.Auth.WorkspaceCreation = "anyone"
	})
}

func drillDir(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if body != "" {
		if err := os.WriteFile(filepath.Join(dir, hostreport.DrillFileName), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func drillOf(t *testing.T, s *stack) map[string]any {
	t.Helper()
	return hostOf(t, s)["restore_drill"].(map[string]any)
}

var drillNow = time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)

func TestCapacityShowsTheLastRestoreDrillFromItsOwnFile(t *testing.T) {
	s := drillStack(t, drillDir(t, drillBody), drillNow)
	d := drillOf(t, s)
	want := map[string]any{
		"state": "current", "collected_at": "2026-12-10T03:00:00Z", "result": "passed",
		"duration_ms": float64(44200), "snapshot_age_seconds": float64(3600), "bytes": float64(5000),
	}
	if len(d) != len(want) {
		t.Fatalf("%v", d)
	}
	for k, v := range want {
		if d[k] != v {
			t.Errorf("%s is %v, want %v", k, d[k], v)
		}
	}
	if host := hostOf(t, s); host["report"].(map[string]any)["state"] != "missing" {
		t.Errorf("the drill directory was read as the capacity report: %v", host["report"])
	}
}

func TestCapacityTellsEveryStateOfTheDrillApartAndLeaksNoPath(t *testing.T) {
	linked := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "drill.json")
	if err := os.WriteFile(elsewhere, []byte(drillBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(linked, hostreport.DrillFileName)); err != nil {
		t.Fatal(err)
	}
	pipe := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(pipe, hostreport.DrillFileName), 0o644); err != nil {
		t.Fatal(err)
	}
	notDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		dir   string
		now   time.Time
		state string
	}{
		"current":                  {drillDir(t, drillBody), drillNow, "current"},
		"no drill":                 {drillDir(t, ""), drillNow, "missing"},
		"no setting":               {"", drillNow, "missing"},
		"an old drill":             {drillDir(t, drillBody), drillNow.Add(60 * 24 * time.Hour), "stale"},
		"a drill from the future":  {drillDir(t, drillBody), drillNow.Add(-48 * time.Hour), "invalid"},
		"malformed":                {drillDir(t, `{"version":1,`), drillNow, "invalid"},
		"an unknown result":        {drillDir(t, strings.Replace(drillBody, `"passed"`, `"fine"`, 1)), drillNow, "invalid"},
		"a link":                   {linked, drillNow, "invalid"},
		"a pipe":                   {pipe, drillNow, "invalid"},
		"an oversize file":         {drillDir(t, strings.Repeat(" ", hostreport.MaxBytes+1)), drillNow, "invalid"},
		"a directory that is file": {notDir, drillNow, "unavailable"},
	}
	for name, c := range cases {
		d := drillOf(t, drillStack(t, c.dir, c.now))
		if d["state"] != c.state {
			t.Errorf("%s: state %v, want %s", name, d["state"], c.state)
		}
		if c.state != "current" && c.state != "stale" && (d["result"] != nil || d["collected_at"] != nil || d["duration_ms"] != nil) {
			t.Errorf("%s: a figure from a drill that is not usable: %v", name, d)
		}
		raw := fmt.Sprint(d)
		for _, leak := range []string{elsewhere, linked, pipe, "drill.json", "/"} {
			if strings.Contains(raw, leak) {
				t.Errorf("%s: %q reached the reply: %v", name, leak, d)
			}
		}
	}
}

func TestCapacityNeverUsesAnOldDrillAfterTheFileGoesBad(t *testing.T) {
	dir := drillDir(t, drillBody)
	s := drillStack(t, dir, drillNow)
	if drillOf(t, s)["state"] != "current" {
		t.Fatal("the drill was not read")
	}
	file := filepath.Join(dir, hostreport.DrillFileName)
	if err := os.WriteFile(file, []byte(strings.Replace(drillBody, `"version":1`, `"version":1,"host":"box"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if d := drillOf(t, s); d["state"] != "invalid" || d["result"] != nil {
		t.Fatalf("the earlier drill was used: %v", d)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if d := drillOf(t, s); d["state"] != "missing" || d["result"] != nil {
		t.Fatalf("the earlier drill was used: %v", d)
	}
}

func TestTheRestoreDrillStaysForTheOperatorsBrowserSessionOnly(t *testing.T) {
	s := drillStack(t, drillDir(t, drillBody), drillNow)
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	for name, c := range map[string]struct {
		code int
		call func() (int, map[string]any)
	}{
		"a member":             {http.StatusForbidden, func() (int, map[string]any) { return s.browser(s.bob.cookie, http.MethodGet, capacityPath(s.one), nil) }},
		"a later admin":        {http.StatusForbidden, func() (int, map[string]any) { return s.browser(s.bob.cookie, http.MethodGet, capacityPath(bobs), nil) }},
		"an outsider":          {http.StatusNotFound, func() (int, map[string]any) { return s.browser(s.bob.cookie, http.MethodGet, capacityPath(s.two), nil) }},
		"nobody":               {http.StatusUnauthorized, func() (int, map[string]any) { return s.browser("", http.MethodGet, capacityPath(s.one), nil) }},
		"the operator's token": {http.StatusForbidden, func() (int, map[string]any) { return s.api(token, http.MethodGet, capacityPath(s.one), nil) }},
	} {
		code, body := c.call()
		if code != c.code {
			t.Errorf("%s: %d %v", name, code, body)
		}
		if body["host"] != nil || strings.Contains(fmt.Sprint(body), "passed") {
			t.Errorf("%s: the drill reached a refused request: %v", name, body)
		}
	}
}
