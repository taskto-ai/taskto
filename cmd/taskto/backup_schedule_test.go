//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/backup"
)

func scheduledOnce(t *testing.T, env map[string]string, args ...string) (backup.Status, error) {
	t.Helper()
	dir := t.TempDir()
	restic := filepath.Join(dir, "restic")
	if err := os.WriteFile(restic, []byte(fakeResticScript), 0o700); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	args = append([]string{"-now", "-data-dir", data, "-restic", restic}, args...)
	if err := runBackupSchedule(context.Background(), args, func(name string) string { return env[name] }, &log); err != nil {
		return backup.Status{}, err
	}
	st, ok, err := backup.ReadStatus(data)
	if err != nil || !ok {
		t.Fatalf("status = %v, %v\n%s", ok, err, log.String())
	}
	return st, nil
}

func composeBackupDefaults(t *testing.T) map[string]string {
	t.Helper()
	env := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^ {6}(TASKTO_BACKUP_[A-Z_]+): \$\{([A-Z_]+):-([^}]*)\}$`).FindAllStringSubmatch(readRepoFile(t, "compose.yaml"), -1) {
		if m[1] != m[2] {
			t.Errorf("compose.yaml sets %s from %s", m[1], m[2])
		}
		env[m[1]] = m[3]
	}
	for _, name := range []string{"TASKTO_BACKUP_AT", "TASKTO_BACKUP_EVERY", "TASKTO_BACKUP_RETRIES", "TASKTO_BACKUP_RETRY_EVERY", "TASKTO_BACKUP_TIMEOUT"} {
		if _, ok := env[name]; !ok {
			t.Errorf("compose.yaml doesn't pass %s to the backup schedule", name)
		}
	}
	return env
}

func TestBackupScheduleSettings(t *testing.T) {
	hourlyInstall := composeBackupDefaults(t)
	hourlyInstall["TASKTO_BACKUP_EVERY"] = "1h"
	for _, c := range []struct {
		name       string
		env        map[string]string
		args       []string
		every      int64
		retries    int
		retryEvery int64
		timeout    time.Duration
	}{
		{"nothing set is the nightly schedule", nil, nil, 0, 6, 3600, 4 * time.Hour},
		{"nothing set in the Compose install is the nightly schedule", composeBackupDefaults(t), nil, 0, 6, 3600, 4 * time.Hour},
		{"an interval in the Compose install", hourlyInstall, nil, 3600, 3, 300, 2 * time.Hour},
		{"an interval as a flag", nil, []string{"-every", "2h"}, 7200, 3, 600, 4 * time.Hour},
		{"a day is the nightly schedule", nil, []string{"-every", "24h"}, 0, 6, 3600, 4 * time.Hour},
		{"settings of its own beside an interval", map[string]string{"TASKTO_BACKUP_EVERY": "1h", "TASKTO_BACKUP_RETRIES": "1", "TASKTO_BACKUP_TIMEOUT": "30m"}, []string{"-retry-every", "20m"}, 3600, 1, 1200, 30 * time.Minute},
		{"settings of its own at night", map[string]string{"TASKTO_BACKUP_RETRIES": "2", "TASKTO_BACKUP_RETRY_EVERY": "30m", "TASKTO_BACKUP_TIMEOUT": "1h"}, nil, 0, 2, 1800, time.Hour},
	} {
		st, err := scheduledOnce(t, c.env, c.args...)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		timeout := st.AttemptDeadline.Sub(st.LastAttempt) - defaultBackupCheckTimeout
		if st.EverySeconds != c.every || st.Retries != c.retries || st.RetryEverySeconds != c.retryEvery || timeout != c.timeout || st.At != "03:15" {
			t.Errorf("%s: every %d, %d retries %d s apart, timeout %s, at %s", c.name, st.EverySeconds, st.Retries, st.RetryEverySeconds, timeout, st.At)
		}
	}
}

func TestBackupScheduleRefusesAnIntervalThatIsTooShort(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"TASKTO_BACKUP_EVERY": "10m"}, "the shortest interval is 1h0m0s"},
		{map[string]string{"TASKTO_BACKUP_EVERY": "hourly"}, "TASKTO_BACKUP_EVERY=\"hourly\" isn't a duration"},
		{map[string]string{"TASKTO_BACKUP_EVERY": "1h", "TASKTO_BACKUP_RETRIES": "6", "TASKTO_BACKUP_RETRY_EVERY": "1h"}, "6 retries 1h0m0s apart"},
	} {
		if _, err := scheduledOnce(t, c.env); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.env, err, c.want)
		}
	}
}

func TestTheRunbookAcceptsTheWholeHoursTheScheduleDoes(t *testing.T) {
	check := regexp.MustCompile(`printf '[^']+' "\$\{TASKTO_BACKUP_EVERY:-\}" \| grep -Eq '[^']+'`).FindString(readRepoFile(t, "deploy/INSTALL.md"))
	if check == "" {
		t.Fatal("deploy/INSTALL.md doesn't check TASKTO_BACKUP_EVERY")
	}
	accepts := func(value string) bool {
		cmd := exec.Command("sh", "-c", check)
		cmd.Env = append(os.Environ(), "TASKTO_BACKUP_EVERY="+value)
		err := cmd.Run()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		return err == nil
	}
	if !accepts("") {
		t.Error("the runbook refuses an empty interval, which is the nightly schedule")
	}
	for hours := 0; hours <= 48; hours++ {
		every := time.Duration(hours) * time.Hour
		schedule := backup.ScheduleEvery(every)
		schedule.CheckTimeout = time.Minute
		want := hours > 0 && schedule.Validate() == nil
		if got := accepts(strconv.Itoa(hours) + "h"); got != want {
			t.Errorf("%dh: the runbook accepts it: %v, the schedule: %v", hours, got, want)
		}
	}
}
