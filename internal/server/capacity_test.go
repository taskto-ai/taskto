package server

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/quota"
)

func capacityPath(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/capacity", ws) }

func capacityStack(t *testing.T, disk func(string) (hostmetrics.Disk, error)) *stack {
	t.Helper()
	at := time.Date(2026, 12, 10, 8, 30, 0, 0, time.UTC)
	return newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		o.Quota = quota.New(sqlDB, quota.Limits{}, o.Search.Knowledge())
		o.HostMetrics = hostmetrics.New(hostmetrics.Options{Dir: "data", Disk: disk})
		o.CapacityClock = func() time.Time { return at }
		o.Auth.WorkspaceCreation = "anyone"
	})
}

func figure(t *testing.T, group map[string]any, name string) map[string]any {
	t.Helper()
	f, ok := group[name].(map[string]any)
	if !ok {
		t.Fatalf("no figure %q in %v", name, group)
	}
	return f
}

func disk(total, used, free, avail uint64) func(string) (hostmetrics.Disk, error) {
	return func(string) (hostmetrics.Disk, error) {
		return hostmetrics.Disk{TotalBytes: total, UsedBytes: used, FreeBytes: free, AvailableBytes: avail, HasAvailable: true}, nil
	}
}

func TestCapacityIsForTheOperatorsBrowserSessionOnly(t *testing.T) {
	s := capacityStack(t, disk(1000, 600, 400, 300))
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	cases := map[string]struct {
		call func() (int, map[string]any)
		code int
		want string
	}{
		"the operator": {func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodGet, capacityPath(s.one), nil)
		}, http.StatusOK, ""},
		"the operator in another workspace": {func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodGet, capacityPath(s.two), nil)
		}, http.StatusOK, ""},
		"a member": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodGet, capacityPath(s.one), nil)
		}, http.StatusForbidden, "admin_only"},
		"an admin of a workspace they made": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodGet, capacityPath(bobs), nil)
		}, http.StatusForbidden, "operator_only"},
		"an outsider": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodGet, capacityPath(s.two), nil)
		}, http.StatusNotFound, ""},
		"nobody": {func() (int, map[string]any) {
			return s.browser("", http.MethodGet, capacityPath(s.one), nil)
		}, http.StatusUnauthorized, "not_logged_in"},
		"the operator's access token": {func() (int, map[string]any) {
			return s.api(token, http.MethodGet, capacityPath(s.one), nil)
		}, http.StatusForbidden, "token_refused"},
		"a write": {func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodPost, capacityPath(s.one), map[string]any{})
		}, http.StatusNotFound, ""},
	}
	for name, c := range cases {
		code, body := c.call()
		if code != c.code {
			t.Errorf("%s: %d %v, want %d", name, code, body, c.code)
			continue
		}
		if c.want != "" && body["code"] != c.want {
			t.Errorf("%s: code %v, want %s", name, body["code"], c.want)
		}
		if code != http.StatusOK && body["filesystem"] != nil {
			t.Errorf("%s: figures reached a refused request: %v", name, body)
		}
	}
}

func TestCapacityShowsTheFilesystemTheWorkspaceAndWhatIsNotMeasured(t *testing.T) {
	s := capacityStack(t, disk(1000, 600, 400, 300))
	code, body := s.browser(s.alice.cookie, http.MethodGet, capacityPath(s.one), nil)
	if code != http.StatusOK || body["warning_percent"] != float64(10) {
		t.Fatalf("%d %v", code, body)
	}
	fs := body["filesystem"].(map[string]any)
	for name, want := range map[string]float64{"total": 1000, "used": 600, "free": 400, "available": 300} {
		f := figure(t, fs, name)
		if f["state"] != "measured" || f["bytes"] != want || f["measured_at"] != "2026-12-10T08:30:00Z" {
			t.Errorf("%s: %v", name, f)
		}
	}
	if fs["low_space"] != false {
		t.Errorf("30%% available warned: %v", fs)
	}
	lib := body["library"].(map[string]any)
	if lib["scope"] != "workspace" {
		t.Errorf("scope %v", lib["scope"])
	}
	for _, name := range []string{"versioned", "unversioned", "photos", "total"} {
		if f := figure(t, lib, name); f["state"] != "measured" || f["bytes"] != float64(0) {
			t.Errorf("%s: %v", name, f)
		}
	}
	host := body["host"].(map[string]any)
	for _, name := range []string{"update_archives", "images", "backup_host"} {
		if f := figure(t, host, name); f["state"] != "not_measured" || f["bytes"] != nil || f["count"] != nil || f["measured_at"] != nil {
			t.Errorf("%s: %v", name, f)
		}
	}
}

func TestCapacityWarnsAtTenPercentAvailableAndNotBefore(t *testing.T) {
	for name, c := range map[string]struct {
		avail uint64
		low   bool
	}{
		"just above": {101, false},
		"exactly":    {100, true},
		"below":      {99, true},
		"none":       {0, true},
	} {
		s := capacityStack(t, disk(1000, 900, 150, c.avail))
		_, body := s.browser(s.alice.cookie, http.MethodGet, capacityPath(s.one), nil)
		fs := body["filesystem"].(map[string]any)
		if fs["low_space"] != c.low {
			t.Errorf("%s: low_space %v", name, fs["low_space"])
		}
	}
}

func TestCapacityTakesTheWarningFromAvailableSpaceNotFromFreeSpace(t *testing.T) {
	s := capacityStack(t, disk(1000, 500, 500, 50))
	_, body := s.browser(s.alice.cookie, http.MethodGet, capacityPath(s.one), nil)
	fs := body["filesystem"].(map[string]any)
	if fs["low_space"] != true || figure(t, fs, "free")["bytes"] != float64(500) {
		t.Fatalf("plenty free but little available: %v", fs)
	}
}

func TestAFilesystemThatCannotBeMeasuredIsUnavailableNeverZeroOrHealthy(t *testing.T) {
	broken := map[string]func(string) (hostmetrics.Disk, error){
		"an error": func(string) (hostmetrics.Disk, error) {
			return hostmetrics.Disk{}, errors.New("/srv/secret/volume is gone")
		},
		"an error beside valid figures": func(string) (hostmetrics.Disk, error) {
			return hostmetrics.Disk{TotalBytes: 1000, UsedBytes: 600, FreeBytes: 400, AvailableBytes: 300, HasAvailable: true}, errors.New("/srv/secret/volume is half read")
		},
		"unsupported":           func(string) (hostmetrics.Disk, error) { return hostmetrics.Disk{}, hostmetrics.ErrUnsupported },
		"a total of zero":       disk(0, 0, 0, 0),
		"used above the total":  disk(100, 101, 0, 0),
		"free above the total":  disk(100, 0, 101, 0),
		"available beyond free": disk(100, 90, 10, 11),
		"a total beyond int64":  disk(1<<63, 0, 0, 0),
		"no available space read": func(string) (hostmetrics.Disk, error) {
			return hostmetrics.Disk{TotalBytes: 100, UsedBytes: 50, FreeBytes: 50}, nil
		},
	}
	for name, d := range broken {
		s := capacityStack(t, d)
		code, body := s.browser(s.alice.cookie, http.MethodGet, capacityPath(s.one), nil)
		if code != http.StatusOK {
			t.Errorf("%s: %d", name, code)
			continue
		}
		fs := body["filesystem"].(map[string]any)
		if fs["low_space"] != false {
			t.Errorf("%s: warned on a figure it does not have", name)
		}
		available := figure(t, fs, "available")
		if available["state"] != "unavailable" || available["bytes"] != nil || available["measured_at"] != nil {
			t.Errorf("%s: available %v", name, available)
		}
		if name == "an error" || name == "an error beside valid figures" || name == "unsupported" {
			for _, f := range []string{"total", "used", "free"} {
				if got := figure(t, fs, f); got["state"] != "unavailable" || got["bytes"] != nil || got["measured_at"] != nil {
					t.Errorf("%s: %s %v", name, f, got)
				}
			}
		}
		if raw := fmt.Sprint(body); strings.Contains(raw, "secret") || strings.Contains(raw, "volume") {
			t.Errorf("%s: an error text reached the reply: %v", name, body)
		}
	}
}

func TestCapacityKeepsTheFiguresItCouldMeasureWhenAvailableIsMissing(t *testing.T) {
	s := capacityStack(t, func(string) (hostmetrics.Disk, error) {
		return hostmetrics.Disk{TotalBytes: 100, UsedBytes: 50, FreeBytes: 50}, nil
	})
	_, body := s.browser(s.alice.cookie, http.MethodGet, capacityPath(s.one), nil)
	fs := body["filesystem"].(map[string]any)
	if figure(t, fs, "total")["state"] != "measured" || figure(t, fs, "available")["state"] != "unavailable" {
		t.Fatalf("%v", fs)
	}
}

func TestCapacityWithoutASamplerOrAQuotaServiceIsUnavailable(t *testing.T) {
	s := newStackWith(t, func(o *Options) { o.HostMetrics, o.Quota = nil, nil })
	code, body := s.browser(s.alice.cookie, http.MethodGet, capacityPath(s.one), nil)
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	fs, lib := body["filesystem"].(map[string]any), body["library"].(map[string]any)
	if figure(t, fs, "total")["state"] != "unavailable" || figure(t, lib, "versioned")["state"] != "unavailable" || figure(t, lib, "total")["state"] != "unavailable" {
		t.Fatalf("%v", body)
	}
}

func TestCapacityCountsTheWorkspacesOwnFilesAndNoOtherWorkspaces(t *testing.T) {
	s := capacityStack(t, disk(1<<30, 1<<20, 1<<29, 1<<29))
	if code, body := s.putClip(s.carol.cookie, s.one, s.secret, "big.mp4", 60<<10); code != http.StatusCreated {
		t.Fatalf("clip %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPut, s.docs(s.one, s.bob.private)+"/note.md", map[string]any{"content": "# Note\n"}); code != http.StatusCreated {
		t.Fatalf("note %d %v", code, body)
	}
	read := func(ws int64) map[string]any {
		code, body := s.browser(s.alice.cookie, http.MethodGet, capacityPath(ws), nil)
		if code != http.StatusOK {
			t.Fatalf("%d %v", code, body)
		}
		return body["library"].(map[string]any)
	}
	one := read(s.one)
	versioned, unversioned := figure(t, one, "versioned")["bytes"].(float64), figure(t, one, "unversioned")["bytes"].(float64)
	if unversioned != 60<<10 || versioned <= 0 || figure(t, one, "total")["bytes"] != versioned+unversioned {
		t.Fatalf("the workspace's figures: %v", one)
	}
	two := read(s.two)
	if figure(t, two, "unversioned")["bytes"] != float64(0) || figure(t, two, "versioned")["bytes"].(float64) >= versioned {
		t.Fatalf("another workspace's files were counted: %v", two)
	}
	if raw := fmt.Sprint(one); strings.Contains(raw, "big.mp4") || strings.Contains(raw, "note.md") {
		t.Fatalf("a name reached the reply: %v", one)
	}
}
