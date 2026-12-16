//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type capEnv struct {
	t                                    *testing.T
	dir, fake, tmp, backups, report, bin string
	lock, install, script                string
	extra                                []string
}

func newCapEnv(t *testing.T) *capEnv {
	t.Helper()
	needTools(t, "bash", "jq", "flock", "timeout")
	made, err := os.MkdirTemp("", "capacity")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(made) })
	dir, err := filepath.EvalSymlinks(made)
	if err != nil {
		t.Fatal(err)
	}
	e := &capEnv{t: t, dir: dir}
	e.fake, e.tmp, e.backups, e.bin = e.sub("fake"), e.sub("tmp"), e.sub("backups"), e.sub("bin")
	e.report = filepath.Join(dir, "capacity", "report")
	e.lock = filepath.Join(dir, "lock")
	e.install = filepath.Join(dir, "install.env")
	e.script, _ = filepath.Abs(filepath.Join("..", "..", "deploy", "taskto-capacity.sh"))
	fakeDocker, err := os.ReadFile(filepath.Join("testdata", "fake-docker"))
	if err != nil {
		t.Fatal(err)
	}
	e.write("bin/docker", string(fakeDocker))
	if err := os.Chmod(filepath.Join(dir, "bin/docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *capEnv) sub(name string) string {
	p := filepath.Join(e.dir, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *capEnv) write(name, content string) {
	e.t.Helper()
	p := filepath.Join(e.dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *capEnv) shim(name, body string) {
	e.t.Helper()
	e.write("bin/"+name, "#!/bin/sh\n"+body+"\n")
	if err := os.Chmod(filepath.Join(e.bin, name), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

func (e *capEnv) archiveName(stamp string) string {
	return "before-update-from-v1.0.0-to-v1.0.1-" + stamp + ".tar.gz"
}

func (e *capEnv) file(name string, size int) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.backups, name), bytes.Repeat([]byte("x"), size), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

func (e *capEnv) command(args ...string) *exec.Cmd {
	cmd := exec.Command("bash", append([]string{e.script}, args...)...)
	cmd.Dir = e.dir
	path := os.Getenv("PATH")
	if _, err := os.Stat(e.bin); err == nil {
		path = e.bin + string(os.PathListSeparator) + path
	}
	cmd.Env = append([]string{
		"PATH=" + path, "HOME=" + e.dir, "TMPDIR=" + e.tmp, "FAKE_DIR=" + e.fake,
		"DOCKER=" + filepath.Join(e.bin, "docker"),
		"TASKTO_UPDATE_INSTALL_ENV=" + e.install, "TASKTO_UPDATE_BACKUPS=" + e.backups,
		"TASKTO_CAPACITY_LOCK=" + e.lock, "TASKTO_CAPACITY_REPORT=" + e.report,
		"TASKTO_CAPACITY_OWNER=" + strconv.Itoa(os.Getuid()), "TASKTO_CAPACITY_TRUSTED_ROOT=" + e.dir,
		"TASKTO_CAPACITY_DOCKER_TIMEOUT=5",
	}, e.extra...)
	return cmd
}

func (e *capEnv) run(args ...string) (int, string) {
	e.t.Helper()
	out, err := e.command(args...).CombinedOutput()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			e.t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	e.t.Logf("taskto-capacity %v: exit %d\n%s", args, code, out)
	if left, _ := os.ReadDir(e.tmp); len(left) != 0 {
		e.t.Errorf("the collector left %d files in its temporary directory", len(left))
	}
	return code, string(out)
}

func (e *capEnv) mustRun() {
	e.t.Helper()
	if code, out := e.run(); code != 0 {
		e.t.Fatalf("exit %d\n%s", code, out)
	}
}

func (e *capEnv) statFilesystem(answer string) {
	e.t.Helper()
	real, err := exec.LookPath("stat")
	if err != nil {
		e.t.Fatal(err)
	}
	e.shim("stat", `for a in "$@"; do [ "$a" != -f ] || { echo "`+answer+`"; exit 0; }; done; exec `+real+` "$@"`)
}

func (e *capEnv) record(name string) {
	e.t.Helper()
	real, err := exec.LookPath(name)
	if err != nil {
		e.t.Fatal(err)
	}
	log := filepath.Join(e.dir, "ops.log")
	e.shim(name, `echo "`+name+` $*" >>"`+log+`"; exec `+real+` "$@"`)
}

func treeState(t *testing.T, roots ...string) string {
	t.Helper()
	var b strings.Builder
	for _, root := range roots {
		var files []string
		err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, "%s %v\n", p, info.Mode())
			if info.Mode().IsRegular() {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			fmt.Fprintf(&b, "%s: %v\n", root, err)
		}
		for _, p := range files {
			data, _ := os.ReadFile(p)
			fmt.Fprintf(&b, "%s: %s\n", p, data)
		}
	}
	return b.String()
}

func (e *capEnv) raw() []byte {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.report, "report.json"))
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

func (e *capEnv) parsed() capacityReport {
	e.t.Helper()
	r, err := parseCapacityReport(e.raw())
	if err != nil {
		e.t.Fatalf("%v\n%s", err, e.raw())
	}
	return r
}

type capacityArchives struct {
	Count        *int64 `json:"count"`
	Bytes        *int64 `json:"bytes"`
	PartialCount *int64 `json:"partial_count"`
	PartialBytes *int64 `json:"partial_bytes"`
}

type capacityFilesystem struct {
	Total     *int64 `json:"total_bytes"`
	Available *int64 `json:"available_bytes"`
}

type capacityReport struct {
	Version     *int64              `json:"version"`
	Collected   string              `json:"collected"`
	Archives    *capacityArchives   `json:"archives"`
	Filesystem  *capacityFilesystem `json:"archive_filesystem"`
	DockerImage *int64              `json:"docker_images_bytes"`
}

const capacityMaxInt = 9007199254740991

var capacityTime = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)

func parseCapacityReport(raw []byte) (capacityReport, error) {
	var r capacityReport
	if len(raw) > 512 {
		return r, fmt.Errorf("%d bytes, the collector writes under 512", len(raw))
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, err
	}
	if dec.More() {
		return r, fmt.Errorf("content after the object")
	}
	if r.Version == nil || *r.Version != 1 {
		return r, fmt.Errorf("version")
	}
	if !capacityTime.MatchString(r.Collected) {
		return r, fmt.Errorf("collected %q", r.Collected)
	}
	if _, err := time.Parse(time.RFC3339, r.Collected); err != nil {
		return r, err
	}
	in := func(name string, v *int64) error {
		if v == nil {
			return fmt.Errorf("%s is missing", name)
		}
		if *v < 0 || *v > capacityMaxInt {
			return fmt.Errorf("%s = %d is out of range", name, *v)
		}
		return nil
	}
	if a := r.Archives; a != nil {
		for name, v := range map[string]*int64{"count": a.Count, "bytes": a.Bytes, "partial_count": a.PartialCount, "partial_bytes": a.PartialBytes} {
			if err := in("archives."+name, v); err != nil {
				return r, err
			}
		}
	}
	if f := r.Filesystem; f != nil {
		if err := in("total_bytes", f.Total); err != nil {
			return r, err
		}
		if err := in("available_bytes", f.Available); err != nil {
			return r, err
		}
		if *f.Total < 1 || *f.Available > *f.Total {
			return r, fmt.Errorf("filesystem %d available of %d", *f.Available, *f.Total)
		}
	}
	if r.DockerImage != nil {
		return r, in("docker_images_bytes", r.DockerImage)
	}
	return r, nil
}

func keysOf(t *testing.T, raw []byte) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCapacityWritesTheReportOfTheDocumentedFormat(t *testing.T) {
	t.Parallel()
	e := newCapEnv(t)
	e.file(e.archiveName("20260101-120000"), 1000)
	e.file(e.archiveName("20260102-120000"), 2000)
	e.file(e.archiveName("20260103-120000"), 3000)
	e.file(e.archiveName("20260104-120000")+".part", 500)
	before := time.Now().UTC().Add(-time.Second)
	e.mustRun()
	after := time.Now().UTC().Add(time.Second)

	raw := e.raw()
	r := e.parsed()
	if *r.Archives.Count != 3 || *r.Archives.Bytes != 6000 || *r.Archives.PartialCount != 1 || *r.Archives.PartialBytes != 500 {
		t.Errorf("archives = %+v", *r.Archives)
	}
	if r.DockerImage == nil || *r.DockerImage != 4186000000 {
		t.Errorf("docker_images_bytes = %v", r.DockerImage)
	}
	if r.Filesystem == nil || *r.Filesystem.Total <= 0 || *r.Filesystem.Available > *r.Filesystem.Total {
		t.Errorf("archive_filesystem = %+v", r.Filesystem)
	}
	if out, err := exec.Command("df", "-Pk", e.backups).Output(); err == nil {
		f := strings.Fields(strings.Split(strings.TrimSpace(string(out)), "\n")[1])
		if kib, err := strconv.ParseInt(f[1], 10, 64); err == nil && *r.Filesystem.Total != kib*1024 {
			t.Errorf("total_bytes = %d, df says %d", *r.Filesystem.Total, kib*1024)
		}
	}
	at, err := time.Parse(time.RFC3339, r.Collected)
	if err != nil || at.Before(before.Truncate(time.Second)) || at.After(after) {
		t.Errorf("collected = %q (%v), want a time between %v and %v", r.Collected, err, before, after)
	}
	if !bytes.HasSuffix(raw, []byte("}\n")) || bytes.Count(raw, []byte("\n")) != 1 {
		t.Errorf("not one line: %q", raw)
	}
	info, err := os.Stat(filepath.Join(e.report, "report.json"))
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, %v", info.Mode(), err)
	}
	entries, _ := os.ReadDir(e.report)
	if len(entries) != 1 {
		t.Errorf("the report directory has %d entries, want only report.json", len(entries))
	}
	want := map[string]bool{"version": true, "collected": true, "archives": true, "archive_filesystem": true, "docker_images_bytes": true}
	for k := range keysOf(t, raw) {
		if !want[k] {
			t.Errorf("unexpected field %q", k)
		}
	}
}

func TestCapacityDocumentationHasValidExamplesAndEveryField(t *testing.T) {
	t.Parallel()
	doc := readRepoFile(t, "docs/capacity-report.md")
	blocks := regexp.MustCompile("(?s)```json\n(.*?)\n```").FindAllStringSubmatch(doc, -1)
	if len(blocks) < 2 {
		t.Fatalf("%d json examples, want the full report and the empty one", len(blocks))
	}
	for i, b := range blocks {
		if _, err := parseCapacityReport([]byte(b[1] + "\n")); err != nil {
			t.Errorf("example %d: %v\n%s", i, err, b[1])
		}
	}
	for _, field := range []string{"version", "collected", "archives", "archives.count", "archives.bytes", "archives.partial_count", "archives.partial_bytes",
		"archive_filesystem", "archive_filesystem.total_bytes", "archive_filesystem.available_bytes", "docker_images_bytes"} {
		if !strings.Contains(doc, "| `"+field+"` |") {
			t.Errorf("docs/capacity-report.md has no row for %s", field)
		}
	}
	for _, rule := range []string{"4096 bytes", "9007199254740991", "1 hour", "5 minutes", "missing", "invalid", "stale", "read-only"} {
		if !strings.Contains(doc, rule) {
			t.Errorf("docs/capacity-report.md doesn't say %q", rule)
		}
	}
}

func TestCapacityCountsOnlyTheUpdatersOwnRegularArchives(t *testing.T) {
	t.Parallel()
	e := newCapEnv(t)
	e.file(e.archiveName("20260101-120000"), 100)
	outside := filepath.Join(e.dir, "outside-secret-name.tar.gz")
	if err := os.WriteFile(outside, bytes.Repeat([]byte("y"), 9999), 0o600); err != nil {
		t.Fatal(err)
	}
	hostile := []string{
		"before-update-from-v1-to-v2-20260102-120000.tar.gz.bak",
		"before-update-from-v1 v2-to-v3-20260102-120000.tar.gz",
		"before-update-from-v1-to-v2-2026010-120000.tar.gz",
		"before-update-from-$(touch pwned)-to-v2-20260102-120000.tar.gz",
		"before-update-from-v1-to-v2-20260102-120000.tar.gz.part.part",
		"nightly-backup-20260102.tar.gz",
		"before-update-from-v1-to-v2-20260102-120000.tar.gz\n",
		"before-update-from-v1-to-v2-20260102-120000.tar.gzZ",
	}
	for _, name := range hostile {
		e.file(name, 777)
	}
	if err := os.Symlink(outside, filepath.Join(e.backups, e.archiveName("20260103-120000"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(e.backups, e.archiveName("20260103-120000")+".part")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(e.backups, e.archiveName("20260104-120000")), 0o755); err != nil {
		t.Fatal(err)
	}
	e.file(e.archiveName("20260105-120000")+".part", 40)
	e.mustRun()
	r := e.parsed()
	if *r.Archives.Count != 1 || *r.Archives.Bytes != 100 || *r.Archives.PartialCount != 1 || *r.Archives.PartialBytes != 40 {
		t.Errorf("archives = %+v, want one of 100 bytes and one partial of 40", *r.Archives)
	}
	raw := e.raw()
	for _, leak := range []string{"before-update", "secret-name", "pwned", "backups", e.dir, ".tar.gz", "v1.0.0"} {
		if bytes.Contains(raw, []byte(leak)) {
			t.Errorf("the report holds %q: %s", leak, raw)
		}
	}
	if _, err := os.Stat(filepath.Join(e.backups, "pwned")); err == nil {
		t.Error("a name was run as a command")
	}
}

func TestCapacityLeavesOutWhatItCannotMeasure(t *testing.T) {
	t.Parallel()
	t.Run("no backup directory", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		if err := os.Remove(e.backups); err != nil {
			t.Fatal(err)
		}
		e.mustRun()
		r := e.parsed()
		if r.Archives != nil || r.Filesystem != nil {
			t.Errorf("measured a directory that isn't there: %+v %+v", r.Archives, r.Filesystem)
		}
		if r.DockerImage == nil {
			t.Error("Docker's figure was dropped with the archives'")
		}
	})
	t.Run("the archives can't be listed", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.file(e.archiveName("20260101-120000"), 10)
		real, err := exec.LookPath("find")
		if err != nil {
			t.Fatal(err)
		}
		e.shim("find", `case "$1" in `+e.backups+`) echo "find: denied" >&2; exit 1;; esac; exec `+real+` "$@"`)
		e.mustRun()
		r := e.parsed()
		if r.Archives != nil {
			t.Errorf("archives = %+v when the directory couldn't be listed", *r.Archives)
		}
		if r.Filesystem == nil || r.DockerImage == nil {
			t.Errorf("the other figures were dropped: %+v", r)
		}
	})
	t.Run("a directory that is searchable and not readable", func(t *testing.T) {
		t.Parallel()
		if os.Geteuid() == 0 {
			t.Skip("root reads every directory")
		}
		e := newCapEnv(t)
		e.file(e.archiveName("20260101-120000"), 10)
		if err := os.Chmod(e.backups, 0o300); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(e.backups, 0o755) })
		e.mustRun()
		if r := e.parsed(); r.Archives != nil {
			t.Errorf("archives = %+v from a directory that can't be listed", *r.Archives)
		}
	})
	t.Run("a directory with nothing in it is a count of zero", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.mustRun()
		r := e.parsed()
		if r.Archives == nil || *r.Archives.Count != 0 || *r.Archives.Bytes != 0 || *r.Archives.PartialCount != 0 || *r.Archives.PartialBytes != 0 {
			t.Errorf("archives = %+v, want four zeros", r.Archives)
		}
	})
	t.Run("no filesystem figure", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		real, err := exec.LookPath("stat")
		if err != nil {
			t.Fatal(err)
		}
		e.shim("stat", `for a in "$@"; do [ "$a" != -f ] || exit 1; done; exec `+real+` "$@"`)
		e.file(e.archiveName("20260101-120000"), 10)
		e.mustRun()
		r := e.parsed()
		if r.Filesystem != nil {
			t.Errorf("archive_filesystem = %+v after stat -f failed", r.Filesystem)
		}
		if r.Archives == nil || *r.Archives.Count != 1 || r.DockerImage == nil {
			t.Errorf("the other figures were dropped: %+v", r)
		}
	})
	t.Run("Docker fails", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.write("fake/fail", "^system df\n")
		e.mustRun()
		r := e.parsed()
		if r.DockerImage != nil {
			t.Errorf("docker_images_bytes = %d from a failing Docker", *r.DockerImage)
		}
		if r.Archives == nil || r.Filesystem == nil {
			t.Error("the host's figures were dropped with Docker's")
		}
	})
	t.Run("no Docker", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.extra = []string{"DOCKER=" + filepath.Join(e.dir, "no-docker")}
		e.mustRun()
		if e.parsed().DockerImage != nil {
			t.Error("a figure without Docker")
		}
	})
	t.Run("Docker doesn't answer", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.write("fake/system-df-hang", "")
		e.extra = []string{"TASKTO_CAPACITY_DOCKER_TIMEOUT=1"}
		start := time.Now()
		e.mustRun()
		if time.Since(start) > 30*time.Second {
			t.Errorf("the collector waited %v for Docker", time.Since(start))
		}
		if e.parsed().DockerImage != nil {
			t.Error("a figure from a Docker that never answered")
		}
	})
}

func TestCapacityReadsDockerSizesStrictly(t *testing.T) {
	t.Parallel()
	row := func(size string) string {
		b, _ := json.Marshal(map[string]string{"Type": "Images", "Size": size, "Active": "1", "TotalCount": "1", "Reclaimable": "0B (0%)"})
		return string(b)
	}
	valid := map[string]int64{"0B": 0, "512B": 512, "12.3kB": 12300, "1.5MB": 1500000, "4.186GB": 4186000000, "1.234TB": 1234000000000, "2PB": 2000000000000000}
	for size, want := range valid {
		t.Run("valid "+size, func(t *testing.T) {
			t.Parallel()
			e := newCapEnv(t)
			e.write("fake/system-df", row(size)+"\n")
			e.mustRun()
			if r := e.parsed(); r.DockerImage == nil || *r.DockerImage != want {
				t.Errorf("docker_images_bytes = %v, want %d", r.DockerImage, want)
			}
		})
	}
	bad := map[string]string{
		"not JSON":              "Images 4GB\n",
		"no Images row":         `{"Type":"Containers","Size":"1GB"}` + "\n",
		"two Images rows":       row("1GB") + "\n" + row("2GB") + "\n",
		"a space":               row("1.5 GB") + "\n",
		"an unknown unit":       row("4GiB") + "\n",
		"words":                 row("lots") + "\n",
		"negative":              row("-5GB") + "\n",
		"an exponent":           row("1e3GB") + "\n",
		"a newline":             row("1GB\nrm -rf") + "\n",
		"too big":               row("99999PB") + "\n",
		"a number not a text":   `{"Type":"Images","Size":4186}` + "\n",
		"no size":               `{"Type":"Images"}` + "\n",
		"a command substituted": row("$(id)GB") + "\n",
		"empty":                 "",
	}
	for name, out := range bad {
		t.Run("refuses "+name, func(t *testing.T) {
			t.Parallel()
			e := newCapEnv(t)
			e.write("fake/system-df", out+"\n")
			if out == "" {
				e.write("fake/system-df", "\n")
			}
			e.mustRun()
			r := e.parsed()
			if r.DockerImage != nil {
				t.Errorf("docker_images_bytes = %d from %q", *r.DockerImage, out)
			}
			if strings.Contains(string(e.raw()), "rm -rf") || strings.Contains(string(e.raw()), "$(id)") {
				t.Error("text of Docker's answer is in the report")
			}
		})
	}
}

func TestCapacityRunsOnlyDockerSystemDf(t *testing.T) {
	t.Parallel()
	e := newCapEnv(t)
	e.mustRun()
	b, _ := os.ReadFile(filepath.Join(e.fake, "calls"))
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "system df ") {
		t.Errorf("Docker was called with %q, want one `system df`", lines)
	}
	for _, never := range []string{"rm", "prune", "kill", "stop", "exec", "run", "pull", "compose", "image", "volume", "update"} {
		for _, l := range lines {
			if strings.HasPrefix(l, never+" ") {
				t.Errorf("Docker %s was called", never)
			}
		}
	}
	script := readRepoFile(t, "deploy/taskto-capacity.sh")
	for _, never := range []string{"docker.sock", "systemctl", "docker image", "docker rm", "docker volume"} {
		if strings.Contains(script, never) {
			t.Errorf("the collector mentions %q", never)
		}
	}
}

func TestCapacityKeepsEveryNumberInRange(t *testing.T) {
	t.Parallel()
	e := newCapEnv(t)
	e.extra = []string{"TASKTO_CAPACITY_MAX_INT=10000"}
	e.file(e.archiveName("20260101-120000"), 6000)
	e.file(e.archiveName("20260102-120000"), 6000)
	e.write("fake/system-df", `{"Type":"Images","Size":"20kB"}`+"\n")
	e.mustRun()
	r := e.parsed()
	if r.Archives != nil {
		t.Errorf("archives = %+v, a sum above the bound", *r.Archives)
	}
	if r.DockerImage != nil {
		t.Errorf("docker_images_bytes = %d above the bound", *r.DockerImage)
	}
	if r.Filesystem != nil {
		t.Errorf("archive_filesystem = %+v above the bound", *r.Filesystem)
	}
	e2 := newCapEnv(t)
	e2.extra = []string{"TASKTO_CAPACITY_MAX_INT=10000"}
	e2.file(e2.archiveName("20260101-120000"), 6000)
	e2.mustRun()
	if r := e2.parsed(); r.Archives == nil || *r.Archives.Bytes != 6000 {
		t.Errorf("a sum within the bound was dropped: %+v", r.Archives)
	}
	t.Run("each operand in range and their product above it", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.extra = []string{"TASKTO_CAPACITY_MAX_INT=10000"}
		e.statFilesystem("4096 100 50")
		e.mustRun()
		if f := e.parsed().Filesystem; f != nil {
			t.Errorf("archive_filesystem = %+v, 409600 bytes above the bound of 10000", f)
		}
	})
	t.Run("a product exactly at the bound is kept", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.extra = []string{"TASKTO_CAPACITY_MAX_INT=10000"}
		e.statFilesystem("100 100 40")
		e.mustRun()
		if f := e.parsed().Filesystem; f == nil || *f.Total != 10000 || *f.Available != 4000 {
			t.Errorf("archive_filesystem = %+v, want 10000 and 4000", f)
		}
	})
}

func TestCapacityReadsTheFilesystemOfTheArchives(t *testing.T) {
	t.Parallel()
	real, err := exec.LookPath("stat")
	if err != nil {
		t.Skip("no stat")
	}
	shim := func(e *capEnv, answer string) {
		e.shim("stat", `for a in "$@"; do [ "$a" != -f ] || { echo "`+answer+`"; exit 0; }; done; exec `+real+` "$@"`)
	}
	t.Run("available is what a user can use, of the total", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		shim(e, "4096 100 50")
		e.mustRun()
		if f := e.parsed().Filesystem; f == nil || *f.Total != 409600 || *f.Available != 204800 {
			t.Errorf("archive_filesystem = %+v, want 409600 total and 204800 available", f)
		}
	})
	for name, answer := range map[string]string{
		"more available than total": "4096 100 200",
		"no block size":             "0 100 50",
		"no data blocks":            "4096 0 0",
		"a negative number":         "4096 100 -1",
		"not numbers":               "4096 lots 50",
		"too few fields":            "4096 100",
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			t.Parallel()
			e := newCapEnv(t)
			shim(e, answer)
			e.mustRun()
			if f := e.parsed().Filesystem; f != nil {
				t.Errorf("archive_filesystem = %+v from %q", f, answer)
			}
		})
	}
}

func TestCapacityWritesWholeOrNotAtAll(t *testing.T) {
	t.Parallel()
	old := `{"version":1,"collected":"2026-01-01T00:00:00Z"}` + "\n"
	setup := func(t *testing.T) *capEnv {
		e := newCapEnv(t)
		e.write("capacity/report/report.json", old)
		return e
	}
	for name, shim := range map[string]string{
		"the rename fails":      "mv",
		"the sync fails":        "sync",
		"the file's mode fails": "chmod",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := setup(t)
			e.shim(shim, "exit 1")
			code, out := e.run()
			if code != 1 || !strings.Contains(out, "can't write") {
				t.Errorf("exit %d, want 1 and a reason\n%s", code, out)
			}
			if got := string(e.raw()); got != old {
				t.Errorf("the old report was changed: %q", got)
			}
			entries, _ := os.ReadDir(e.report)
			if len(entries) != 1 {
				t.Errorf("%d entries left, want only report.json", len(entries))
			}
		})
	}
	t.Run("a killed run's temporary file is removed by the next", func(t *testing.T) {
		t.Parallel()
		e := setup(t)
		e.write("capacity/report/.report.AbCd1234", `{"version":1`)
		e.write("capacity/report/notes.txt", "keep")
		e.mustRun()
		entries, _ := os.ReadDir(e.report)
		var names []string
		for _, ent := range entries {
			names = append(names, ent.Name())
		}
		if strings.Join(names, ",") != "notes.txt,report.json" {
			t.Errorf("entries = %v", names)
		}
		if got := string(e.raw()); got == old {
			t.Error("the report wasn't replaced")
		}
	})
	t.Run("a directory where report.json goes is not written into", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		if err := os.MkdirAll(filepath.Join(e.report, "report.json"), 0o755); err != nil {
			t.Fatal(err)
		}
		code, out := e.run()
		if code != 1 || !strings.Contains(out, "can't write") {
			t.Errorf("exit %d, want 1 and a reason\n%s", code, out)
		}
		entries, _ := os.ReadDir(filepath.Join(e.report, "report.json"))
		if len(entries) != 0 {
			t.Errorf("%d files were moved into the directory", len(entries))
		}
		if info, err := os.Lstat(filepath.Join(e.report, "report.json")); err != nil || !info.IsDir() {
			t.Errorf("report.json is no longer the directory: %v %v", info, err)
		}
		left, _ := os.ReadDir(e.report)
		if len(left) != 1 {
			t.Errorf("%d entries left, want only report.json", len(left))
		}
	})
	t.Run("the file is synced, moved into place, and its directory synced after", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.record("sync")
		e.record("mv")
		e.mustRun()
		e.parsed()
		ops, _ := os.ReadFile(filepath.Join(e.dir, "ops.log"))
		lines := strings.Split(strings.TrimSpace(string(ops)), "\n")
		if len(lines) != 3 ||
			!strings.HasPrefix(lines[0], "sync -- "+e.report+"/.report.") ||
			!strings.HasPrefix(lines[1], "mv -f -T "+e.report+"/.report.") || !strings.HasSuffix(lines[1], " "+e.report+"/report.json") ||
			lines[2] != "sync -- "+e.report {
			t.Errorf("operations = %q, want sync of the file, the rename, then sync of the directory", lines)
		}
	})
	t.Run("the directory's sync fails: the report is whole, and the run says it isn't safe", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		real, err := exec.LookPath("sync")
		if err != nil {
			t.Fatal(err)
		}
		e.shim("sync", `for a in "$@"; do last=$a; done; [ ! -d "$last" ] || exit 1; exec `+real+` "$@"`)
		code, out := e.run()
		if code != 1 || !strings.Contains(out, "couldn't be synced") || !strings.Contains(out, "can't write") {
			t.Errorf("exit %d, want 1 and the reason\n%s", code, out)
		}
		e.parsed()
		if entries, _ := os.ReadDir(e.report); len(entries) != 1 {
			t.Errorf("%d entries, want only report.json", len(entries))
		}
	})
	t.Run("the report is made in a new file, never written through a link", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		target := filepath.Join(e.dir, "victim")
		e.write("victim", "untouched")
		if err := os.MkdirAll(e.report, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(e.report, "report.json")); err != nil {
			t.Fatal(err)
		}
		e.mustRun()
		if b, _ := os.ReadFile(target); string(b) != "untouched" {
			t.Errorf("the link's target was written: %q", b)
		}
		if info, err := os.Lstat(filepath.Join(e.report, "report.json")); err != nil || info.Mode()&os.ModeSymlink != 0 {
			t.Errorf("report.json is still a link: %v %v", info, err)
		}
		e.parsed()
	})
}

func TestCapacityWritesOnlyInADirectoryOnlyRootCanWrite(t *testing.T) {
	t.Parallel()
	old := `{"version":1,"collected":"2026-01-01T00:00:00Z"}` + "\n"
	refused := func(t *testing.T, e *capEnv, want string) {
		t.Helper()
		code, out := e.run()
		if code != 1 || !strings.Contains(out, want) {
			t.Fatalf("exit %d, want 1 with %q\n%s", code, want, out)
		}
		if b, err := os.ReadFile(filepath.Join(e.report, "report.json")); err == nil && string(b) != old {
			t.Errorf("the report was written: %q", b)
		}
		entries, _ := os.ReadDir(e.report)
		for _, ent := range entries {
			if ent.Name() != "report.json" {
				t.Errorf("%s was made", ent.Name())
			}
		}
	}
	t.Run("a directory above it is writable by its group", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.write("capacity/report/report.json", old)
		if err := os.Chmod(filepath.Join(e.dir, "capacity"), 0o775); err != nil {
			t.Fatal(err)
		}
		refused(t, e, "can be written by others")
	})
	t.Run("it is root's and writable by others: refused, and its mode is left as it is", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.write("capacity/report/report.json", old)
		if err := os.Chmod(e.report, 0o757); err != nil {
			t.Fatal(err)
		}
		before := treeState(t, filepath.Join(e.dir, "capacity"))
		refused(t, e, "can be written by others")
		if after := treeState(t, filepath.Join(e.dir, "capacity")); after != before {
			t.Errorf("the refused directory was changed:\n%s\nthen\n%s", before, after)
		}
	})
	t.Run("it belongs to someone else", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.write("capacity/report/report.json", old)
		e.extra = []string{"TASKTO_CAPACITY_OWNER=" + strconv.Itoa(os.Getuid()+1)}
		refused(t, e, "isn't owned by uid")
	})
	t.Run("a link to a directory under one others can write", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		shared := e.sub("shared")
		if err := os.Chmod(shared, 0o775); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(shared, "open")
		if err := os.Mkdir(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(e.report), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, e.report); err != nil {
			t.Fatal(err)
		}
		code, out := e.run()
		if code != 1 || !strings.Contains(out, "can be written by others") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if entries, _ := os.ReadDir(target); len(entries) != 0 {
			t.Errorf("%d files were written through the link", len(entries))
		}
	})
	t.Run("a missing directory under one others can write is not made", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		if err := os.Mkdir(filepath.Join(e.dir, "capacity"), 0o775); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(e.dir, "capacity"), 0o775); err != nil {
			t.Fatal(err)
		}
		before := treeState(t, filepath.Join(e.dir, "capacity"))
		code, out := e.run()
		if code != 1 || !strings.Contains(out, "can be written by others") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if after := treeState(t, filepath.Join(e.dir, "capacity")); after != before {
			t.Errorf("a refused path changed the disk:\n%s\nthen\n%s", before, after)
		}
		if _, err := os.Lstat(e.report); err == nil {
			t.Error("the report directory was made")
		}
	})
	t.Run("a link to a protected directory under one others can write: refused, the target's mode kept", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		shared := e.sub("shared")
		if err := os.Chmod(shared, 0o775); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(shared, "private")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(e.report), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, e.report); err != nil {
			t.Fatal(err)
		}
		before := treeState(t, shared, filepath.Dir(e.report))
		code, out := e.run()
		if code != 1 || !strings.Contains(out, "can be written by others") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if after := treeState(t, shared, filepath.Dir(e.report)); after != before {
			t.Errorf("a refused path changed the disk:\n%s\nthen\n%s", before, after)
		}
	})
	t.Run("a directory that exists and only its owner can use keeps its mode", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.write("capacity/report/report.json", old)
		if err := os.Chmod(e.report, 0o700); err != nil {
			t.Fatal(err)
		}
		e.mustRun()
		if info, err := os.Stat(e.report); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("mode = %v %v, want it left at 0700", info, err)
		}
		e.parsed()
	})
	t.Run("every link on the way is followed, and the report goes to the real directory", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		final := e.sub("final")
		hops := e.sub("hops")
		if err := os.Symlink(final, filepath.Join(hops, "second")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(e.report), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../hops/second", e.report); err != nil {
			t.Fatal(err)
		}
		e.mustRun()
		if _, err := os.Stat(filepath.Join(final, "report.json")); err != nil {
			t.Errorf("no report in the real directory: %v", err)
		}
		if entries, _ := os.ReadDir(hops); len(entries) != 1 {
			t.Errorf("%d entries in the directory of the link, want only the link", len(entries))
		}
	})
	t.Run("a second link beneath a directory others can write: refused", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		final := e.sub("final")
		open := e.sub("open")
		if err := os.Chmod(open, 0o775); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(final, filepath.Join(open, "hop")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(e.report), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(open, "hop"), e.report); err != nil {
			t.Fatal(err)
		}
		before := treeState(t, final, open)
		code, out := e.run()
		if code != 1 || !strings.Contains(out, "can be written by others") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if after := treeState(t, final, open); after != before {
			t.Errorf("a refused path changed the disk:\n%s\nthen\n%s", before, after)
		}
	})
	t.Run("a loop of links is refused", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		if err := os.MkdirAll(filepath.Dir(e.report), 0o755); err != nil {
			t.Fatal(err)
		}
		other := filepath.Join(e.dir, "capacity", "other")
		if err := os.Symlink(other, e.report); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(e.report, other); err != nil {
			t.Fatal(err)
		}
		if code, out := e.run(); code != 1 || !strings.Contains(out, "can be written by others") {
			t.Errorf("exit %d\n%s", code, out)
		}
	})
	t.Run("a path that isn't absolute or has odd characters", func(t *testing.T) {
		t.Parallel()
		for _, p := range []string{"relative/dir", "/tmp/a b", "/tmp/a$(id)", "/tmp/a;b", "/tmp/../etc"} {
			e := newCapEnv(t)
			e.extra = []string{"TASKTO_CAPACITY_REPORT=" + p}
			code, out := e.run()
			if code != 1 || !strings.Contains(out, "plain characters") && !strings.Contains(out, "can be written by others") && !strings.Contains(out, "isn't owned") {
				t.Errorf("%q: exit %d\n%s", p, code, out)
			}
		}
	})
	t.Run("a directory that isn't there is made, root's", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.mustRun()
		info, err := os.Stat(e.report)
		if err != nil || info.Mode().Perm() != 0o755 {
			t.Errorf("%v %v", info, err)
		}
		e.parsed()
	})
}

func TestCapacityTakesItsDirectoryFromInstallEnv(t *testing.T) {
	t.Parallel()
	e := newCapEnv(t)
	moved := filepath.Join(e.dir, "moved", "dir")
	e.write("install.env", "TASKTO_MODE='caddy'\nTASKTO_CAPACITY_REPORT='"+moved+"'\n")
	e.extra = []string{"TASKTO_CAPACITY_REPORT="}
	e.mustRun()
	if _, err := os.Stat(filepath.Join(moved, "report.json")); err != nil {
		t.Errorf("not in the directory install.env names: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.report, "report.json")); err == nil {
		t.Error("also written to the default")
	}
	e2 := newCapEnv(t)
	e2.write("install.env", "TASKTO_CAPACITY_REPORT='"+filepath.Join(e2.dir, "elsewhere")+"'\n")
	e2.mustRun()
	if _, err := os.Stat(filepath.Join(e2.report, "report.json")); err != nil {
		t.Errorf("the environment didn't win over install.env: %v", err)
	}
}

func TestCapacityRunsOneAtATime(t *testing.T) {
	t.Parallel()
	e := newCapEnv(t)
	f, err := os.OpenFile(e.lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	code, out := e.run()
	if code != 0 || !strings.Contains(out, "another run is going") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(e.report, "report.json")); err == nil {
		t.Error("a second run wrote a report")
	}
	if b, _ := os.ReadFile(filepath.Join(e.fake, "calls")); len(b) != 0 {
		t.Errorf("a second run called Docker: %s", b)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	e.mustRun()
	e.parsed()
}

func TestCapacityTakesNoArguments(t *testing.T) {
	t.Parallel()
	e := newCapEnv(t)
	for _, args := range [][]string{{"--now"}, {"/etc/passwd"}, {"--report", e.dir}} {
		if code, _ := e.run(args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	if _, err := os.Stat(filepath.Join(e.report, "report.json")); err == nil {
		t.Error("a run with an argument wrote a report")
	}
}

func TestCapacityDeployFilesAgree(t *testing.T) {
	t.Parallel()
	service := readRepoFile(t, "deploy/taskto-capacity.service")
	timer := readRepoFile(t, "deploy/taskto-capacity.timer")
	if !strings.Contains(service, "ExecStart=/usr/local/sbin/taskto-capacity\n") || !strings.Contains(service, "Type=oneshot") {
		t.Error("the service doesn't run /usr/local/sbin/taskto-capacity once")
	}
	if !strings.Contains(timer, "OnCalendar=*:0/15:00") {
		t.Error("the timer isn't every 15 minutes")
	}
	compose := readRepoFile(t, "compose.yaml")
	if !regexp.MustCompile(`- type: bind\n\s+source: \$\{TASKTO_CAPACITY_REPORT_SOURCE:-/var/lib/taskto-capacity/report\}\n\s+target: /capacity-report\n\s+read_only: true\n`).MatchString(compose) {
		t.Error("compose.yaml doesn't mount the report directory read-only at /capacity-report")
	}
	if strings.Count(compose, "/var/lib/taskto-capacity") != 1 || strings.Contains(compose, "docker.sock") {
		t.Error("the report directory is mounted more than once, or the Docker socket is in compose.yaml")
	}
	runbook := readRepoFile(t, "deploy/INSTALL.md")
	install := readRepoFile(t, "docs/install.md")
	for name, text := range map[string]string{"deploy/INSTALL.md": runbook, "docs/install.md": install} {
		for _, want := range []string{"taskto-capacity", "/var/lib/taskto-capacity/report", "read-only", "TASKTO_CAPACITY_REPORT_SOURCE"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s doesn't say %q", name, want)
			}
		}
	}
	for _, f := range []string{"taskto-capacity.sh", "taskto-capacity.service", "taskto-capacity.timer"} {
		if !strings.Contains(runbook, f) {
			t.Errorf("the runbook doesn't install %s", f)
		}
	}
	if strings.Contains(runbook, "install -d -m 755 /var/lib/taskto-capacity") || strings.Contains(runbook, "install -d -m 755 \"${TASKTO_CAPACITY_REPORT") {
		t.Error("the runbook makes the report directory itself, before the collector has checked the path")
	}
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	if !strings.Contains(ci, "deploy/taskto-capacity.sh") {
		t.Error("CI's shellcheck doesn't cover the collector")
	}
}

func (e *updEnv) capacity() string {
	e.t.Helper()
	return filepath.Join(e.dir, "capacity", "report")
}

func TestCapacitySafetyChecksTheReportDirectory(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*updEnv, string) {
		e := newUpdEnv(t)
		e.release(updNew, "", false, false)
		cap := e.capacity()
		for _, d := range []string{cap, filepath.Join(cap, "inner")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(cap, filepath.Join(e.dir, "link-capacity")); err != nil {
			t.Fatal(err)
		}
		e.extra = []string{"TASKTO_CAPACITY_REPORT=" + cap}
		return e, cap
	}
	replacer := func(e *updEnv, cap string) *strings.Replacer {
		return strings.NewReplacer("CAP", cap, "{linkcap}", filepath.Join(e.dir, "link-capacity"), "STATE", e.state, "DIR", e.dir)
	}
	refused := func(t *testing.T, e *updEnv, cap, edit, want string) {
		t.Helper()
		e.write("fake/config-edit", replacer(e, cap).Replace(edit))
		if code, out := e.run(); code != 1 {
			t.Fatalf("exit %d, want 1\n%s", code, out)
		}
		st := e.wantStatus("failed", "break a safety rule")
		if !strings.Contains(strings.ToLower(fmtReason(st)), strings.ToLower(want)) {
			t.Errorf("reason = %v, want %q", st["reason"], want)
		}
		e.wantUntouched()
		if e.count(`^compose start`) != 0 {
			t.Error("a candidate that breaks the rule was started")
		}
	}
	t.Run("the default directory, read-only, is fine", func(t *testing.T) {
		t.Parallel()
		e := newUpdEnv(t)
		e.release(updNew, "", false, false)
		if code, out := e.run(); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		e.wantStatus("updated", "")
	})
	t.Run("a moved directory, read-only, is fine", func(t *testing.T) {
		t.Parallel()
		e, _ := setup(t)
		if code, out := e.run(); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		e.wantStatus("updated", "")
	})
	t.Run("the exact directory by a link, read-only, is fine", func(t *testing.T) {
		t.Parallel()
		e, cap := setup(t)
		e.write("fake/config-edit", replacer(e, cap).Replace(`(.services.taskto.volumes[] | select(.target == "/capacity-report") | .source) = "{linkcap}"`))
		if code, out := e.run(); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		e.wantStatus("updated", "")
	})
	for name, tc := range map[string]struct{ edit, want string }{
		"the server mounts it writable":                         {`(.services.taskto.volumes[] | select(.target == "/capacity-report") | .read_only) = false`, "capacity report directory"},
		"the server mounts it writable by a link":               {`.services.taskto.volumes += [{type: "bind", source: "{linkcap}", target: "/w"}]`, "capacity report directory"},
		"the server mounts it a second time, writable":          {`.services.taskto.volumes += [{type: "bind", source: "CAP", target: "/w"}]`, "capacity report directory"},
		"the server mounts a directory above it, read-only":     {`.services.taskto.volumes += [{type: "bind", source: "DIR/capacity", target: "/a", read_only: true}]`, "capacity report directory"},
		"the server mounts a directory inside it, read-only":    {`.services.taskto.volumes += [{type: "bind", source: "CAP/inner", target: "/i", read_only: true}]`, "capacity report directory"},
		"the server mounts a path with .. that leads inside it": {`.services.taskto.volumes += [{type: "bind", source: "DIR/x/../capacity/report/inner", target: "/i", read_only: true}]`, "capacity report directory"},
		"the server has a secret that is a file inside it":      {`.services.taskto.secrets = [{source: "s", target: "/run/secrets/s"}] | .secrets.s = {file: "CAP/report.json"}`, "capacity report directory"},
		"the server has a config that is a file inside it":      {`.services.taskto.configs = [{source: "c", target: "/c"}] | .configs.c = {file: "CAP/report.json"}`, "capacity report directory"},
		"another service mounts it read-only":                   {`.services.caddy.volumes += [{type: "bind", source: "CAP", target: "/r", read_only: true}]`, "other than the server"},
		"another service mounts it by a link":                   {`.services.caddy.volumes += [{type: "bind", source: "{linkcap}", target: "/r", read_only: true}]`, "other than the server"},
		"another service mounts a directory above it":           {`.services.caddy.volumes += [{type: "bind", source: "DIR", target: "/r", read_only: true}]`, "other than the server"},
		"another service mounts a directory inside it":          {`.services.caddy.volumes += [{type: "bind", source: "CAP/inner", target: "/r", read_only: true}]`, "other than the server"},
		"another service has it through a config":               {`.services.caddy.configs = [{source: "c"}] | .configs.c.file = "CAP/report.json"`, "other than the server"},
		"another service has it through a secret":               {`.services.caddy.secrets = [{source: "s"}] | .secrets.s.file = "CAP/report.json"`, "other than the server"},
		"the worker mounts it":                                  {`.services["cli-worker"].volumes += [{type: "bind", source: "CAP", target: "/r", read_only: true}]`, "host path"},
		"the report mount's source is an unrelated directory":   {`(.services.taskto.volumes[] | select(.target == "/capacity-report") | .source) = "DIR/unrelated"`, "capacity report directory"},
		"the report mount is a named volume":                    {`(.services.taskto.volumes[] | select(.target == "/capacity-report") | .type) = "volume"`, "capacity report directory"},
		"the server mounts the Docker socket beside it":         {`.services.taskto.volumes += [{type: "bind", source: "/var/run/docker.sock", target: "/var/run/docker.sock"}]`, "docker socket"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, cap := setup(t)
			refused(t, e, cap, tc.edit, tc.want)
		})
	}
	t.Run("another service has a volume that binds it", func(t *testing.T) {
		t.Parallel()
		e, cap := setup(t)
		e.write("fake/volume-options", "taskto_capvol "+cap+"\n")
		refused(t, e, cap, `.services.caddy.volumes += [{type: "volume", source: "capvol", target: "/r", volume: {}}]
			| .volumes.capvol = {name: "taskto_capvol", external: true}`, "other than the server")
	})
	t.Run("the server has a volume that binds a directory inside it", func(t *testing.T) {
		t.Parallel()
		e, cap := setup(t)
		e.write("fake/volume-options", "taskto_capvol "+filepath.Join(cap, "inner")+"\n")
		refused(t, e, cap, `.services.taskto.volumes += [{type: "volume", source: "capvol", target: "/r", read_only: true, volume: {}}]
			| .volumes.capvol = {name: "taskto_capvol", external: true}`, "capacity report directory")
	})
	t.Run("the setting in install.env is the one checked", func(t *testing.T) {
		t.Parallel()
		e := newUpdEnv(t)
		e.release(updNew, "", false, false)
		moved := filepath.Join(e.dir, "moved-report")
		b, _ := os.ReadFile(e.install)
		e.write("etc/install.env", string(b)+"TASKTO_CAPACITY_REPORT='"+moved+"'\n")
		refused(t, e, moved, `.services.taskto.volumes += [{type: "bind", source: "`+moved+`", target: "/w"}]`, "capacity report directory")
	})
	for name, tc := range map[string]struct{ env, want string }{
		"the updater's state":          {"STATE", "place of its own"},
		"a directory inside the state": {"STATE/capacity", "place of its own"},
		"the public directory":         {"STATE/public", "place of its own"},
		"the request directory":        {"STATE/request", "place of its own"},
		"a directory above the state":  {"DIR", "place of its own"},
		"inside the request directory": {"STATE/request/report", "place of its own"},
		"inside the public directory":  {"STATE/public/report", "place of its own"},
	} {
		t.Run("the report directory is "+name, func(t *testing.T) {
			t.Parallel()
			e, cap := setup(t)
			path := replacer(e, cap).Replace(tc.env)
			e.extra = []string{"TASKTO_CAPACITY_REPORT=" + path}
			refused(t, e, cap, `.`, tc.want)
		})
	}
}

func TestCapacitySafetyChecksRunningReportMounts(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"read-only", "writable", "another service", "another service, read-only alias", "above it", "inside it", "volume", "inspect failure", "an unrelated source at /capacity-report"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			cap := e.capacity()
			if err := os.MkdirAll(filepath.Join(cap, "inner"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(cap, filepath.Join(e.dir, "link-capacity")); err != nil {
				t.Fatal(err)
			}
			want := ""
			switch kind {
			case "writable":
				e.mutate(updOld, "capacitywrite")
				want = "capacity report directory"
			case "an unrelated source at /capacity-report":
				e.mutate(updOld, "capacitysource")
				want = "capacity report directory"
			case "above it":
				e.mutate(updOld, "extrabind")
				e.write("fake/extra-bind", filepath.Dir(cap)+" false\n")
				want = "capacity report directory"
			case "inside it":
				e.mutate(updOld, "extrabind")
				e.write("fake/extra-bind", filepath.Join(cap, "inner")+" false\n")
				want = "capacity report directory"
			case "another service", "another service, read-only alias":
				src := cap
				if kind != "another service" {
					src = filepath.Join(e.dir, "link-capacity")
				}
				data, _ := json.Marshal([]map[string]any{{"Type": "bind", "Source": src, "Destination": "/r", "RW": false}})
				e.write("fake/caddy-mounts", string(data))
				want = "other than the server"
			case "volume":
				data, _ := json.Marshal([]map[string]any{{"Type": "volume", "Name": "taskto_capvol", "Destination": "/r", "RW": false}})
				e.write("fake/caddy-mounts", string(data))
				e.write("fake/volume-options", "taskto_capvol "+cap+"\n")
				want = "other than the server"
			case "inspect failure":
				data, _ := json.Marshal([]map[string]any{{"Type": "bind", "Source": cap, "Destination": "/r", "RW": false}})
				e.write("fake/caddy-mounts", string(data))
				e.failCalls(`^inspect id-caddy`)
				want = "can't inspect another service"
			}
			cmd := e.command()
			cmd.Args[1] = filepath.Join(filepath.Dir(e.script), "safety-check.sh")
			cmd.Env = append(cmd.Env, "TASKTO_ROOT="+e.srv, "TASKTO_CAPACITY_REPORT="+cap)
			out, err := cmd.CombinedOutput()
			t.Logf("safety-check: %v\n%s", err, out)
			if want == "" {
				if err != nil || !strings.Contains(string(out), "OK") {
					t.Fatalf("the report directory read-only: %v\n%s", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(string(out), want) {
				t.Fatalf("unsafe mount accepted or the wrong reason (want %q): %v\n%s", want, err, out)
			}
		})
	}
}

func TestCapacityRunbookRefusesWhatTheFormatRefuses(t *testing.T) {
	t.Parallel()
	needTools(t, "jq")
	runbook := readRepoFile(t, "deploy/INSTALL.md")
	m := regexp.MustCompile(`(?s)jq -e --argjson now "\$\(date \+%s\)" '(.*?)' "\$dir/report\.json"`).FindStringSubmatch(runbook)
	if m == nil {
		t.Fatal("the runbook's check of the report isn't where the test looks for it")
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	archives := `{"count":3,"bytes":10,"partial_count":0,"partial_bytes":0}`
	filesystem := `{"total_bytes":1000,"available_bytes":500}`
	report := func(extra string) string {
		return `{"version":1,"collected":"` + now + `"` + extra + `}`
	}
	accepts := func(raw string) bool {
		dir := t.TempDir()
		file := filepath.Join(dir, "report.json")
		if err := os.WriteFile(file, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("jq", "-e", "--argjson", "now", strconv.FormatInt(time.Now().Unix(), 10), m[1], file)
		return cmd.Run() == nil
	}
	for name, raw := range map[string]string{
		"nothing measured":  report(""),
		"everything":        report(`,"archives":` + archives + `,"archive_filesystem":` + filesystem + `,"docker_images_bytes":4186000000`),
		"a full filesystem": report(`,"archive_filesystem":{"total_bytes":1000,"available_bytes":0}`),
	} {
		if !accepts(raw) {
			t.Errorf("%s: a report of the format was refused", name)
		}
	}
	for name, raw := range map[string]string{
		"a filesystem of zero bytes":           report(`,"archive_filesystem":{"total_bytes":0,"available_bytes":0}`),
		"more available than total":            report(`,"archive_filesystem":{"total_bytes":10,"available_bytes":11}`),
		"a filesystem with one field":          report(`,"archive_filesystem":{"total_bytes":10}`),
		"an incomplete archives object":        report(`,"archives":{"count":1,"bytes":1}`),
		"an empty archives object":             report(`,"archives":{}`),
		"zero filesystem and half the archive": report(`,"archives":{"count":0,"bytes":0},"archive_filesystem":{"total_bytes":0,"available_bytes":0}`),
		"a text where a number goes":           report(`,"docker_images_bytes":"4"`),
		"a key that isn't in the format":       report(`,"hostname":1`),
		"a time too old":                       `{"version":1,"collected":"2020-01-01T00:00:00Z"}`,
		"null archives":                        report(`,"archives":null`),
		"false archives":                       report(`,"archives":false`),
		"null archive filesystem":              report(`,"archive_filesystem":null`),
		"false archive filesystem":             report(`,"archive_filesystem":false`),
		"null images":                          report(`,"docker_images_bytes":null`),
		"false images":                         report(`,"docker_images_bytes":false`),
	} {
		if accepts(raw) {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCapacityTakesLinkTargetsExactly(t *testing.T) {
	t.Parallel()
	t.Run("a target that ends in a newline is not the directory without it", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		plain := e.sub("actual")
		odd := e.sub("actual\n")
		if err := os.Symlink(odd, filepath.Join(e.dir, "alias")); err != nil {
			t.Fatal(err)
		}
		e.report = filepath.Join(e.dir, "alias")
		code, out := e.run()
		if code != 1 {
			t.Fatalf("exit %d, want 1\n%s", code, out)
		}
		for _, d := range []string{plain, odd} {
			if _, err := os.Stat(filepath.Join(d, "report.json")); err == nil {
				t.Errorf("a report was written in %q", d)
			}
		}
	})
	t.Run("a target with another control character", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		odd := e.sub("tab\there")
		if err := os.Symlink(odd, filepath.Join(e.dir, "alias")); err != nil {
			t.Fatal(err)
		}
		e.report = filepath.Join(e.dir, "alias")
		if code, out := e.run(); code != 1 {
			t.Fatalf("exit %d, want 1\n%s", code, out)
		}
		if _, err := os.Stat(filepath.Join(odd, "report.json")); err == nil {
			t.Error("a report was written")
		}
	})
	t.Run("a plain target is still followed", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		actual := e.sub("actual")
		if err := os.Symlink(actual, filepath.Join(e.dir, "alias")); err != nil {
			t.Fatal(err)
		}
		e.report = filepath.Join(e.dir, "alias")
		e.mustRun()
		if _, err := os.Stat(filepath.Join(actual, "report.json")); err != nil {
			t.Errorf("no report in the target: %v", err)
		}
	})
}

func TestCapacityMeasuresArchivesBehindALinkedDirectory(t *testing.T) {
	t.Parallel()
	t.Run("a linked archive directory is measured", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		e.file(e.archiveName("20260101-120000"), 10)
		alias := filepath.Join(e.dir, "archive-alias")
		if err := os.Symlink(e.backups, alias); err != nil {
			t.Fatal(err)
		}
		e.backups = alias
		e.mustRun()
		got := e.parsed()
		if got.Archives == nil || got.Archives.Count == nil || got.Archives.Bytes == nil || *got.Archives.Count != 1 || *got.Archives.Bytes != 10 {
			t.Fatalf("report = %s, want one archive of 10 bytes", e.raw())
		}
		if got.Filesystem == nil {
			t.Errorf("the filesystem of the linked directory wasn't measured: %s", e.raw())
		}
	})
	t.Run("a link to a directory with a control character is left out, never zero", func(t *testing.T) {
		t.Parallel()
		e := newCapEnv(t)
		odd := filepath.Join(e.dir, "odd\n")
		if err := os.MkdirAll(odd, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(odd, e.archiveName("20260101-120000")), []byte("0123456789"), 0o600); err != nil {
			t.Fatal(err)
		}
		alias := filepath.Join(e.dir, "archive-alias")
		if err := os.Symlink(odd, alias); err != nil {
			t.Fatal(err)
		}
		e.backups = alias
		e.mustRun()
		keys := keysOf(t, e.raw())
		if _, ok := keys["archives"]; ok {
			t.Errorf("archives are in the report: %s", e.raw())
		}
		if _, ok := keys["archive_filesystem"]; ok {
			t.Errorf("the filesystem is in the report: %s", e.raw())
		}
	})
}

func TestCapacitySafetyChecksTakeHostPathsExactly(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"static, a link to the directory and a newline", "running, a link to the directory and a newline"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			cap := e.capacity()
			if err := os.MkdirAll(cap+"\n", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(cap, 0o755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(e.dir, "link-capacity")
			if err := os.Symlink(cap+"\n", link); err != nil {
				t.Fatal(err)
			}
			cmd := e.command()
			cmd.Args[1] = filepath.Join(filepath.Dir(e.script), "safety-check.sh")
			if strings.HasPrefix(kind, "static") {
				e.write("fake/config-edit-install", `(.services.taskto.volumes[] | select(.target == "/capacity-report") | .source) = "`+link+`"`)
				cmd.Args = append(cmd.Args, "--static", e.srv)
			} else {
				e.mutate(updOld, "capacitysource")
				fake, err := os.ReadFile(filepath.Join(e.dir, "bin", "docker"))
				if err != nil {
					t.Fatal(err)
				}
				e.write("bin/docker", strings.Replace(string(fake), "/unrelated-capacity-directory", link, 1))
			}
			cmd.Env = append(cmd.Env, "TASKTO_ROOT="+e.srv, "TASKTO_CAPACITY_REPORT="+cap)
			out, err := cmd.CombinedOutput()
			t.Logf("safety-check: %v\n%s", err, out)
			if err == nil || strings.Contains(string(out), "OK") {
				t.Fatalf("a mount that leads to a different directory was accepted: %v\n%s", err, out)
			}
		})
	}
}

func TestCapacityStaticCheckRefusesAnythingButABindAtTheReportDestination(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]string{
		"a config instead of the volume":      `.services.taskto.volumes |= map(select(.target != "/capacity-report")) | .services.taskto.configs = [{source: "replacement", target: "/capacity-report"}] | .configs.replacement.file = "DIR/unrelated.txt"`,
		"a config beside the volume":          `.services.taskto.configs = [{source: "replacement", target: "/capacity-report"}] | .configs.replacement.file = "DIR/unrelated.txt"`,
		"a config inside the destination":     `.services.taskto.configs = [{source: "replacement", target: "/capacity-report/report.json"}] | .configs.replacement.file = "DIR/unrelated.txt"`,
		"a secret at the destination":         `.services.taskto.volumes |= map(select(.target != "/capacity-report")) | .services.taskto.secrets = [{source: "replacement", target: "/capacity-report"}] | .secrets.replacement.file = "DIR/unrelated.txt"`,
		"a tmpfs at the destination":          `(.services.taskto.volumes[] | select(.target == "/capacity-report") | .type) = "tmpfs"`,
		"a named volume at the destination":   `(.services.taskto.volumes[] | select(.target == "/capacity-report") | .type) = "volume"`,
		"a volume inside the destination":     `.services.taskto.volumes += [{type: "tmpfs", target: "/capacity-report/inner"}]`,
		"a config named by its default place": `.services.taskto.volumes |= map(select(.target != "/capacity-report")) | .services.taskto.configs = [{source: "capacity-report"}] | .configs["capacity-report"].file = "DIR/unrelated.txt"`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			cap := e.capacity()
			if err := os.MkdirAll(cap, 0o755); err != nil {
				t.Fatal(err)
			}
			e.write("unrelated.txt", "text")
			e.write("fake/config-edit-install", strings.ReplaceAll(edit, "DIR", e.dir))
			cmd := e.command()
			cmd.Args[1] = filepath.Join(filepath.Dir(e.script), "safety-check.sh")
			cmd.Args = append(cmd.Args, "--static", e.srv)
			cmd.Env = append(cmd.Env, "TASKTO_ROOT="+e.srv, "TASKTO_CAPACITY_REPORT="+cap)
			out, err := cmd.CombinedOutput()
			t.Logf("safety-check: %v\n%s", err, out)
			if err == nil || !strings.Contains(string(out), "capacity report directory") {
				t.Fatalf("wanted the refusal of a mount at the report destination, got %v\n%s", err, out)
			}
		})
	}
}
