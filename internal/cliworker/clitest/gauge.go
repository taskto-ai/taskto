//go:build unix

package clitest

import (
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	GaugeRunPrefix  = "run-"
	GaugePeakPrefix = "peak-"
)

func (f *fake) gauge(dir string) (func(), error) {
	account := fnv.New64a()
	_, _ = account.Write([]byte(f.config))
	pid := os.Getpid()
	mine := filepath.Join(dir, fmt.Sprintf("%s%x-%d", GaugeRunPrefix, account.Sum64(), pid))
	if err := os.WriteFile(mine, nil, 0o600); err != nil {
		return func() {}, fmt.Errorf("the gauge could not record a running turn: %w", err)
	}
	release := func() { _ = os.Remove(mine) }
	entries, err := os.ReadDir(dir)
	if err != nil {
		return release, fmt.Errorf("the gauge could not list the running turns: %w", err)
	}
	var running, ofAccount int
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, GaugeRunPrefix) {
			continue
		}
		running++
		if strings.HasPrefix(name, fmt.Sprintf("%s%x-", GaugeRunPrefix, account.Sum64())) {
			ofAccount++
		}
	}
	peak := filepath.Join(dir, fmt.Sprintf("%s%d-%d", GaugePeakPrefix, pid, time.Now().UnixNano()))
	if err := os.WriteFile(peak, fmt.Appendf(nil, "%d %d", running, ofAccount), 0o600); err != nil {
		return release, errors.Join(errors.New("the gauge could not record its peak"), err)
	}
	return release, nil
}
