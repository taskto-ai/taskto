//go:build unix

package clitest

import (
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

func (f *fake) gauge(dir string) func() {
	account := fnv.New64a()
	_, _ = account.Write([]byte(f.config))
	pid := os.Getpid()
	mine := filepath.Join(dir, fmt.Sprintf("%s%x-%d", GaugeRunPrefix, account.Sum64(), pid))
	_ = os.WriteFile(mine, nil, 0o600)
	entries, _ := os.ReadDir(dir)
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
	_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("%s%d-%d", GaugePeakPrefix, pid, time.Now().UnixNano())), []byte(fmt.Sprintf("%d %d", running, ofAccount)), 0o600)
	return func() { _ = os.Remove(mine) }
}
