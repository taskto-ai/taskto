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

const hostBody = `{"version":1,"collected":"2026-12-10T08:20:00Z","archives":{"count":3,"bytes":3000,"partial_count":1,"partial_bytes":70},"archive_filesystem":{"total_bytes":1000,"available_bytes":100},"docker_images_bytes":4186}` + "\n"

func hostStack(t *testing.T, dir string, now time.Time) *stack {
	t.Helper()
	return newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		o.Quota = quota.New(sqlDB, quota.Limits{}, o.Search.Knowledge())
		o.HostMetrics = hostmetrics.New(hostmetrics.Options{Dir: "data", Disk: disk(1000, 600, 400, 300)})
		o.CapacityClock = func() time.Time { return now }
		o.CapacityReportDir = dir
		o.CapacityOwner = ownerOf(t, dir)
		o.Auth.WorkspaceCreation = "anyone"
	})
}

func ownerOf(t *testing.T, path string) uint32 {
	t.Helper()
	if path == "" {
		return 0
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t).Uid
}

func reportDir(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if body != "" {
		if err := os.WriteFile(filepath.Join(dir, hostreport.FileName), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func hostOf(t *testing.T, s *stack) map[string]any {
	t.Helper()
	code, body := s.browser(s.alice.cookie, http.MethodGet, capacityPath(s.one), nil)
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	return body["host"].(map[string]any)
}

var hostNow = time.Date(2026, 12, 10, 8, 30, 0, 0, time.UTC)

func TestCapacityShowsTheHostReportsFiguresAsLogicalBytesAnAggregateAndItsOwnWarning(t *testing.T) {
	s := hostStack(t, reportDir(t, hostBody), hostNow)
	host := hostOf(t, s)
	report := host["report"].(map[string]any)
	if report["state"] != "current" || report["collected_at"] != "2026-12-10T08:20:00Z" {
		t.Fatalf("%v", report)
	}
	archives := figure(t, host, "update_archives")
	if archives["state"] != "measured" || archives["bytes"] != float64(3000) || archives["count"] != float64(3) || archives["measured_at"] != "2026-12-10T08:20:00Z" {
		t.Errorf("archives %v", archives)
	}
	unfinished := figure(t, host, "unfinished_archives")
	if unfinished["bytes"] != float64(70) || unfinished["count"] != float64(1) {
		t.Errorf("unfinished %v", unfinished)
	}
	if images := figure(t, host, "images"); images["state"] != "measured" || images["bytes"] != float64(4186) || images["count"] != nil {
		t.Errorf("images %v", images)
	}
	fs := host["archive_filesystem"].(map[string]any)
	if figure(t, fs, "total")["bytes"] != float64(1000) || figure(t, fs, "available")["bytes"] != float64(100) || fs["low_space"] != true {
		t.Errorf("archive filesystem %v", fs)
	}
	if figure(t, host, "backup_host")["state"] != "not_measured" {
		t.Errorf("backup host %v", host["backup_host"])
	}
	_, body := s.browser(s.alice.cookie, http.MethodGet, capacityPath(s.one), nil)
	if fsData := body["filesystem"].(map[string]any); fsData["low_space"] != false {
		t.Errorf("the archive filesystem's figures reached the data filesystem's warning: %v", fsData)
	}
}

func TestCapacityTellsMissingInvalidStaleAndUnavailableApart(t *testing.T) {
	linked := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(elsewhere, []byte(hostBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(linked, hostreport.FileName)); err != nil {
		t.Fatal(err)
	}
	pipe := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(pipe, hostreport.FileName), 0o644); err != nil {
		t.Fatal(err)
	}
	notDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		dir     string
		now     time.Time
		state   string
		figures string
	}{
		"current":                    {reportDir(t, hostBody), hostNow, "current", "measured"},
		"no report":                  {reportDir(t, ""), hostNow, "missing", "not_measured"},
		"no setting":                 {"", hostNow, "missing", "not_measured"},
		"a stale report":             {reportDir(t, hostBody), hostNow.Add(2 * time.Hour), "stale", "stale"},
		"a report from the future":   {reportDir(t, hostBody), hostNow.Add(-time.Hour), "invalid", "unavailable"},
		"malformed":                  {reportDir(t, `{"version":1,`), hostNow, "invalid", "unavailable"},
		"a link":                     {linked, hostNow, "invalid", "unavailable"},
		"a pipe":                     {pipe, hostNow, "invalid", "unavailable"},
		"an oversize file":           {reportDir(t, strings.Repeat(" ", hostreport.MaxBytes+1)), hostNow, "invalid", "unavailable"},
		"a directory that is a file": {notDir, hostNow, "unavailable", "unavailable"},
	}
	for name, c := range cases {
		s := hostStack(t, c.dir, c.now)
		host := hostOf(t, s)
		if got := host["report"].(map[string]any)["state"]; got != c.state {
			t.Errorf("%s: report %v, want %s", name, got, c.state)
		}
		for _, f := range []string{"update_archives", "unfinished_archives", "images"} {
			if got := figure(t, host, f); got["state"] != c.figures {
				t.Errorf("%s: %s is %v, want %s", name, f, got, c.figures)
			}
		}
		fs := host["archive_filesystem"].(map[string]any)
		if c.figures != "measured" && fs["low_space"] != false {
			t.Errorf("%s: a warning from a report that is not current: %v", name, fs)
		}
		raw := fmt.Sprint(host)
		for _, leak := range []string{elsewhere, linked, pipe, "report.json", "/"} {
			if strings.Contains(raw, leak) {
				t.Errorf("%s: %q reached the reply: %v", name, leak, host)
			}
		}
	}
}

func TestCapacityNeverUsesAnOldReportAfterTheFileGoesBad(t *testing.T) {
	dir := reportDir(t, hostBody)
	s := hostStack(t, dir, hostNow)
	if state := hostOf(t, s)["report"].(map[string]any)["state"]; state != "current" {
		t.Fatalf("%v", state)
	}
	file := filepath.Join(dir, hostreport.FileName)
	if err := os.WriteFile(file, []byte(strings.Replace(hostBody, `"version":1`, `"version":1,"host":"box"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	host := hostOf(t, s)
	if host["report"].(map[string]any)["state"] != "invalid" || figure(t, host, "update_archives")["bytes"] != nil {
		t.Fatalf("the earlier report was used: %v", host)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	host = hostOf(t, s)
	if host["report"].(map[string]any)["state"] != "missing" || figure(t, host, "update_archives")["bytes"] != nil {
		t.Fatalf("the earlier report was used: %v", host)
	}
}

func TestCapacityWithAHostReportStaysForTheOperatorsBrowserSessionOnly(t *testing.T) {
	s := hostStack(t, reportDir(t, hostBody), hostNow)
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
		if body["host"] != nil || strings.Contains(fmt.Sprint(body), "3000") {
			t.Errorf("%s: the host report reached a refused request: %v", name, body)
		}
	}
}
