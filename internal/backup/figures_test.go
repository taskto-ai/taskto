package backup

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fakeRestic(t *testing.T, output string) Restic {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake restic is a shell script")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	if err := os.WriteFile(out, []byte(output), 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "restic")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat "+out+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return Restic{Path: script, Taskto: "taskto", DataDir: dir, Env: []string{"PATH=/usr/bin:/bin"}}
}

func TestResticBackupReadsTheFiguresOfItsSummary(t *testing.T) {
	r := fakeRestic(t, `{"message_type":"status","percent_done":0.5}
{"message_type":"summary","snapshot_id":"0123abcd","total_duration":12.5,"total_bytes_processed":104857600,"data_added":2048}
`)
	res, err := r.Backup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.SnapshotID != "0123abcd" || res.DurationSeconds == nil || *res.DurationSeconds != 12.5 ||
		res.Bytes == nil || *res.Bytes != 104857600 || res.AddedBytes == nil || *res.AddedBytes != 2048 {
		t.Fatalf("result = %+v", res)
	}
}

func TestAFigureThatIsMissingOrNotExactIsUnknownNeverZero(t *testing.T) {
	cases := map[string]string{
		"missing":            `{"message_type":"summary","snapshot_id":"0123abcd"}`,
		"null":               `{"message_type":"summary","snapshot_id":"0123abcd","total_duration":null,"total_bytes_processed":null,"data_added":null}`,
		"text":               `{"message_type":"summary","snapshot_id":"0123abcd","total_duration":"fast","total_bytes_processed":"1","data_added":"2"}`,
		"negative":           `{"message_type":"summary","snapshot_id":"0123abcd","total_duration":-1,"total_bytes_processed":-1,"data_added":-2}`,
		"fractional bytes":   `{"message_type":"summary","snapshot_id":"0123abcd","total_duration":1,"total_bytes_processed":1.5,"data_added":2e3}`,
		"beyond exact":       `{"message_type":"summary","snapshot_id":"0123abcd","total_duration":1,"total_bytes_processed":9007199254740992,"data_added":99999999999999999999}`,
		"overflowing number": `{"message_type":"summary","snapshot_id":"0123abcd","total_duration":1e999}`,
		"beyond a year":      `{"message_type":"summary","snapshot_id":"0123abcd","total_duration":1e300}`,
	}
	for name, line := range cases {
		res, err := fakeRestic(t, line+"\n").Backup(context.Background())
		if err != nil || res.SnapshotID != "0123abcd" {
			t.Fatalf("%s: %+v, %v", name, res, err)
		}
		if name == "fractional bytes" || name == "beyond exact" {
			if res.Bytes != nil || res.AddedBytes != nil {
				t.Errorf("%s: bytes = %v, %v, want unknown", name, res.Bytes, res.AddedBytes)
			}
			continue
		}
		if res.DurationSeconds != nil || res.Bytes != nil || res.AddedBytes != nil {
			t.Errorf("%s: figures = %v, %v, %v, want unknown", name, res.DurationSeconds, res.Bytes, res.AddedBytes)
		}
	}
}

func TestLinesThatAreNotJSONNeverStopTheSummaryBeingRead(t *testing.T) {
	r := fakeRestic(t, `using parent snapshot 0011aabb
{"message_type":"status","percent_do
{"message_type":"summary","snapshot_id":"0123abcd","total_duration":3,"total_bytes_processed":10,"data_added":1}
`)
	res, err := r.Backup(context.Background())
	if err != nil || res.SnapshotID != "0123abcd" || res.DurationSeconds == nil || *res.DurationSeconds != 3 {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

func TestASummaryWithoutASnapshotIsStillAFailure(t *testing.T) {
	_, err := fakeRestic(t, `{"message_type":"summary","total_duration":1,"total_bytes_processed":1,"data_added":1}`+"\n").Backup(context.Background())
	if err == nil {
		t.Fatal("a backup with no snapshot succeeded")
	}
}

func TestTheFiguresAreKeptWithTheLastSuccessOnly(t *testing.T) {
	s, clock, runner := newTestScheduler(t, at("2026-03-10T03:15:00Z"))
	seconds, bytes, added := 312.4, int64(5<<30), int64(1<<20)
	runner.result = Saved{DurationSeconds: &seconds, Bytes: &bytes, AddedBytes: &added}
	st, err := s.Attempt(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.LastDurationSeconds == nil || *st.LastDurationSeconds != seconds || *st.LastBytes != bytes || *st.LastAddedBytes != added {
		t.Fatalf("after a success: %+v", st)
	}

	runner.failing = 1
	clock.t = clock.t.Add(time.Hour)
	failed, err := s.Attempt(context.Background())
	if err == nil {
		t.Fatal("the attempt succeeded")
	}
	if failed.LastDurationSeconds == nil || *failed.LastDurationSeconds != seconds || *failed.LastBytes != bytes || *failed.LastAddedBytes != added {
		t.Fatalf("a failed attempt dropped the last success's figures: %+v", failed)
	}
	if got := readStatus(t, s.DataDir); got.LastDurationSeconds == nil || *got.LastBytes != bytes {
		t.Fatalf("written status: %+v", got)
	}

	runner.result = Saved{}
	clock.t = clock.t.Add(time.Hour)
	again, err := s.Attempt(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if again.LastDurationSeconds != nil || again.LastBytes != nil || again.LastAddedBytes != nil {
		t.Fatalf("a success without figures kept an older success's: %+v", again)
	}
}

func TestAnOldStatusFileWithoutTheFiguresReadsFine(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, StatusDir), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"at":"03:15","retries":6,"retry_every_seconds":3600,"last_success":"2026-03-09T03:16:40Z","last_snapshot":"0123abcd"}`
	if err := os.WriteFile(StatusPath(dir), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	st := readStatus(t, dir)
	if st.LastSuccess.IsZero() || st.LastDurationSeconds != nil || st.LastBytes != nil || st.LastAddedBytes != nil {
		t.Fatalf("old status = %+v", st)
	}
	if err := writeStatus(dir, st); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(StatusPath(dir))
	if err != nil || strings.Contains(string(b), "last_bytes") || strings.Contains(string(b), "last_duration") {
		t.Fatalf("rewritten status shows a figure that was unknown: %s %v", b, err)
	}
}
