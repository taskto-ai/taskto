package backup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Restic struct {
	Path    string
	Taskto  string
	DataDir string
	Env     []string
	Log     io.Writer

	RemovalsLogDir string
}

func BackupArgs(taskto, dataDir string) []string {
	return []string{"backup", "--json", "--host=taskto", "--tag=taskto", "--stdin-filename=taskto.tar",
		"--stdin-from-command", "--", taskto, "backup", "-uncompressed", "-data-dir", dataDir, "-"}
}

func (r Restic) Check(ctx context.Context) error {
	return r.run(ctx, nil, "cat", "config")
}

type Saved struct {
	SnapshotID      string
	DurationSeconds *float64
	Bytes           *int64
	AddedBytes      *int64
}

const maxExactNumber = 1<<53 - 1

const maxDurationSeconds = 366 * 24 * 60 * 60

func exactBytes(raw json.RawMessage) *int64 {
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || n < 0 || n > maxExactNumber {
		return nil
	}
	return &n
}

func seconds(raw json.RawMessage) *float64 {
	n, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > maxDurationSeconds {
		return nil
	}
	return &n
}

func parseSummary(line []byte) (Saved, bool) {
	var m struct {
		MessageType    string          `json:"message_type"`
		SnapshotID     string          `json:"snapshot_id"`
		TotalDuration  json.RawMessage `json:"total_duration"`
		BytesProcessed json.RawMessage `json:"total_bytes_processed"`
		DataAdded      json.RawMessage `json:"data_added"`
	}
	if json.Unmarshal(line, &m) != nil || m.MessageType != "summary" {
		return Saved{}, false
	}
	return Saved{
		SnapshotID:      m.SnapshotID,
		DurationSeconds: seconds(m.TotalDuration),
		Bytes:           exactBytes(m.BytesProcessed),
		AddedBytes:      exactBytes(m.DataAdded),
	}, true
}

func (r Restic) Backup(ctx context.Context) (Saved, error) {
	var res Saved
	err := r.run(ctx, func(line []byte) {
		if parsed, ok := parseSummary(line); ok {
			res = parsed
		}
	}, BackupArgs(r.Taskto, r.DataDir)...)
	if err == nil && res.SnapshotID == "" {
		err = errors.New("restic backup: no snapshot in its summary")
	}
	return res, err
}

const waitDelay = 30 * time.Second

func (r Restic) run(ctx context.Context, line func([]byte), args ...string) error {
	cmd := exec.CommandContext(ctx, r.Path, args...)
	cmd.Env = r.Env
	if r.RemovalsLogDir != "" {
		cmd.Env = append(cmd.Environ(), "TASKTO_REMOVALS_LOG_DIR="+r.RemovalsLogDir)
	}
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = waitDelay
	tail := &tailWriter{max: 4096}
	cmd.Stderr = tail
	if r.Log != nil {
		cmd.Stderr = io.MultiWriter(tail, r.Log)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("restic: %w", err)
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if line != nil {
			line(sc.Bytes())
		}
	}
	_, _ = io.Copy(io.Discard, stdout)
	if err := cmd.Wait(); err != nil {
		if msg := lastMessage(tail.String()); msg != "" {
			return fmt.Errorf("restic %s: %s (%w)", args[0], msg, err)
		}
		return fmt.Errorf("restic %s: %w", args[0], err)
	}
	return nil
}

func lastMessage(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l == "" {
			continue
		}
		var m struct {
			Message string `json:"message"`
			Error   struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(l), &m) == nil {
			if m.Message != "" {
				return m.Message
			}
			if m.Error.Message != "" {
				return m.Error.Message
			}
		}
		return l
	}
	return ""
}

type tailWriter struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if over := len(t.b) - t.max; over > 0 {
		t.b = bytes.Clone(t.b[over:])
	}
	return len(p), nil
}

func (t *tailWriter) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
