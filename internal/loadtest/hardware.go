package loadtest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Hardware struct {
	CPUModel        string   `json:"cpu_model"`
	CPUCount        int      `json:"cpu_count"`
	MemoryBytes     int64    `json:"memory_bytes"`
	DiskKind        string   `json:"disk_kind"`
	FsyncP50US      int64    `json:"fsync_p50_us"`
	FsyncP99US      int64    `json:"fsync_p99_us"`
	OS              string   `json:"os"`
	Kernel          string   `json:"kernel"`
	CgroupMemoryMax string   `json:"cgroup_memory_max"`
	CgroupCPUMax    string   `json:"cgroup_cpu_max"`
	GoVersion       string   `json:"go_version"`
	NodeVersion     string   `json:"node_version"`
	TasktoVersion   string   `json:"taskto_version"`
	Commit          string   `json:"commit"`
	Settings        []string `json:"settings_differing_from_default"`
	HardwareOf      string   `json:"hardware_of"`
}

const (
	hardwareOfServer    = "server_and_generator"
	hardwareOfGenerator = "load_generator"
)

func ReadHardware(probeDir, tasktoVersion, commit string, settings []string) Hardware {
	h := Hardware{
		CPUCount:      runtime.NumCPU(),
		OS:            runtime.GOOS + "/" + runtime.GOARCH,
		GoVersion:     runtime.Version(),
		TasktoVersion: CleanText(tasktoVersion),
		Commit:        closedCommit(commit),
		Settings:      []string{},
		DiskKind:      "unknown",
	}
	if h.Commit == "" {
		h.Commit = buildCommit()
	}
	for _, s := range settings {
		h.Settings = append(h.Settings, closedFlagName(s))
	}
	h.Kernel = CleanText(command("uname", "-r"))
	h.NodeVersion = CleanText(command("node", "--version"))
	switch runtime.GOOS {
	case "linux":
		h.CPUModel, h.MemoryBytes = linuxCPUAndMemory()
		h.DiskKind = linuxDiskKind()
		h.CgroupMemoryMax = CleanText(readTrim("/sys/fs/cgroup/memory.max"))
		h.CgroupCPUMax = CleanText(readTrim("/sys/fs/cgroup/cpu.max"))
	case "darwin":
		h.CPUModel = CleanText(command("sysctl", "-n", "machdep.cpu.brand_string"))
		h.MemoryBytes, _ = strconv.ParseInt(command("sysctl", "-n", "hw.memsize"), 10, 64)
	}
	h.FsyncP50US, h.FsyncP99US = fsyncProbe(probeDir)
	return h
}

func closedCommit(commit string) string {
	if commitPattern.MatchString(commit) {
		return commit
	}
	return ""
}

func closedFlagName(name string) string {
	if flagNamePattern.MatchString(name) {
		return name
	}
	return "other"
}

func buildCommit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			return closedCommit(s.Value[:min(12, len(s.Value))])
		}
	}
	return ""
}

func command(name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func readTrim(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func linuxCPUAndMemory() (string, int64) {
	var model string
	for _, line := range strings.Split(readTrim("/proc/cpuinfo"), "\n") {
		if key, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(key) == "model name" {
			model = CleanText(strings.TrimSpace(value))
			break
		}
	}
	var memory int64
	for _, line := range strings.Split(readTrim("/proc/meminfo"), "\n") {
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "MemTotal:" {
			kib, _ := strconv.ParseInt(fields[1], 10, 64)
			memory = kib * 1024
			break
		}
	}
	return model, memory
}

func linuxDiskKind() string {
	flags, _ := filepath.Glob("/sys/block/*/queue/rotational")
	kind := "unknown"
	for _, path := range flags {
		name := filepath.Base(filepath.Dir(filepath.Dir(path)))
		if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") {
			continue
		}
		if readTrim(path) == "1" {
			return "rotational"
		}
		kind = "non_rotational"
	}
	return kind
}

func fsyncProbe(dir string) (int64, int64) {
	if dir == "" {
		dir = os.TempDir()
	}
	f, err := os.CreateTemp(dir, "fsync-probe-")
	if err != nil {
		return 0, 0
	}
	defer os.Remove(f.Name())
	defer f.Close()
	block := make([]byte, 4096)
	samples := make([]time.Duration, 0, 64)
	for range 64 {
		start := time.Now()
		if _, err := f.WriteAt(block, 0); err != nil || f.Sync() != nil {
			return 0, 0
		}
		samples = append(samples, time.Since(start))
	}
	slices.Sort(samples)
	return Percentile(samples, 50).Microseconds(), Percentile(samples, 99).Microseconds()
}
