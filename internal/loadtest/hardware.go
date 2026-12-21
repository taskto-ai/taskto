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
	CPU             string   `json:"cpu"`
	CPUs            int      `json:"cpus"`
	Memory          string   `json:"memory"`
	DiskKind        string   `json:"disk_kind"`
	FsyncP50US      int64    `json:"fsync_p50_us"`
	FsyncP99US      int64    `json:"fsync_p99_us"`
	OS              string   `json:"os"`
	CgroupMemoryMax string   `json:"cgroup_memory_max"`
	CgroupCPUMax    string   `json:"cgroup_cpu_max"`
	Go              string   `json:"go"`
	NodeVersion     string   `json:"node_version"`
	TasktoVersion   string   `json:"taskto_version"`
	Commit          string   `json:"commit"`
	Settings        []string `json:"settings_differing_from_default"`
	HardwareOf      string   `json:"hardware_of"`
}

const unknown = "unknown"

const (
	hardwareOfServer    = "server_and_generator"
	hardwareOfGenerator = "load_generator"
)

func ReadHardware(probeDir, tasktoVersion, commit string, settings []string) Hardware {
	h := Hardware{
		CPUs:          runtime.NumCPU(),
		OS:            systemName(),
		Go:            runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH,
		CPU:           unknown,
		Memory:        unknown,
		TasktoVersion: CleanText(tasktoVersion),
		Commit:        closedCommit(commit),
		Settings:      []string{},
		DiskKind:      unknown,
	}
	if h.Commit == "" {
		h.Commit = buildCommit()
	}
	for _, s := range settings {
		h.Settings = append(h.Settings, closedFlagName(s))
	}
	h.NodeVersion = CleanText(command("node", "--version"))
	var memory int64
	switch runtime.GOOS {
	case "linux":
		h.CPU, memory = linuxCPUAndMemory()
		h.DiskKind = linuxDiskKind()
		h.CgroupMemoryMax = CleanText(readTrim("/sys/fs/cgroup/memory.max"))
		h.CgroupCPUMax = CleanText(readTrim("/sys/fs/cgroup/cpu.max"))
	case "darwin":
		h.CPU = CleanText(command("sysctl", "-n", "machdep.cpu.brand_string"))
		memory, _ = strconv.ParseInt(command("sysctl", "-n", "hw.memsize"), 10, 64)
	}
	if h.CPU == "" {
		h.CPU = unknown
	}
	if memory > 0 {
		h.Memory = strconv.FormatInt(memory/(1<<20), 10) + " MiB"
	}
	h.FsyncP50US, h.FsyncP99US = fsyncProbe(probeDir)
	return h
}

func systemName() string {
	fields := make([]string, 0, 3)
	for _, args := range [][]string{{"-s"}, {"-r"}, {"-m"}} {
		field := CleanText(command("uname", args...))
		if field == "" {
			return unknown
		}
		fields = append(fields, field)
	}
	return strings.Join(fields, " ")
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
	return diskKindIn("/sys/block")
}

func diskKindIn(blockDir string) string {
	flags, _ := filepath.Glob(filepath.Join(blockDir, "*", "queue", "rotational"))
	kind := unknown
	for _, path := range flags {
		name := filepath.Base(filepath.Dir(filepath.Dir(path)))
		if !storageDevice(name) {
			continue
		}
		if readTrim(path) == "1" {
			return "rotational"
		}
		kind = "non_rotational"
	}
	return kind
}

func storageDevice(name string) bool {
	for _, prefix := range []string{"loop", "ram", "sr", "zram"} {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	return true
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
