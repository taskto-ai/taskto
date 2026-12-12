package dictation

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/pinned"
)

func requireUnix(t *testing.T) {
	t.Helper()
	if !pinned.Supported() {
		t.Skip("local engines need Unix")
	}
}

func assertNoLeftovers(t *testing.T, dir, id string, which ...string) {
	t.Helper()
	for _, leftover := range which {
		if _, err := os.Stat(filepath.Join(dir, id+leftover)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left behind: %v", leftover, err)
		}
	}
}

func TestLocalResumesFromAnInterruptedDownload(t *testing.T) {
	requireUnix(t)
	f := newFakeFiles(t, map[string][]byte{})
	s := sherpaSpec(t, f)
	dir := t.TempDir()
	partial := filepath.Join(dir, s.id+".partial")
	if err := os.MkdirAll(partial, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partial, "decoder.int8.onnx"), []byte("fake decoder.int8.onnx"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partial, "tokens.txt"), []byte("not the pinned bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newLocal(s, dir, testPlatform, f.Client())
	if e.State().State != LocalNotDownloaded {
		t.Fatalf("an unfinished download read as %+v", e.State())
	}
	e.Warm()
	waitState(t, e, LocalReady)
	if n := f.hits["/decoder.int8.onnx"]; n != 0 {
		t.Fatalf("a verified file of the interrupted run was downloaded %d times", n)
	}
	if n := f.hits["/tokens.txt"]; n != 1 {
		t.Fatalf("a file of the interrupted run that did not verify was downloaded %d times", n)
	}
	b, err := os.ReadFile(filepath.Join(dir, s.id, "tokens.txt"))
	if err != nil || string(b) != "fake tokens.txt" {
		t.Fatalf("tokens.txt = %q, %v", b, err)
	}
	assertNoLeftovers(t, dir, s.id, ".partial", ".previous", ".old")
}

func TestLocalDownloadsAgainAnExistingFileThatDoesNotVerify(t *testing.T) {
	requireUnix(t)
	f := newFakeFiles(t, map[string][]byte{})
	s := sherpaSpec(t, f)
	dir := t.TempDir()
	root := filepath.Join(dir, s.id)
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "encoder.int8.onnx"), []byte("FAKE encoder.int8.onnx"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "decoder.int8.onnx"), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "tokens.txt"), 0o700); err != nil {
		t.Fatal(err)
	}
	e := newLocal(s, dir, testPlatform, f.Client())
	e.Warm()
	waitState(t, e, LocalReady)
	for _, name := range []string{"encoder.int8.onnx", "decoder.int8.onnx", "tokens.txt"} {
		if n := f.hits["/"+name]; n != 1 {
			t.Fatalf("%s was downloaded %d times", name, n)
		}
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(b) != "fake "+name {
			t.Fatalf("%s = %q, %v", name, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "sub")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the old folder's extra content stayed: %v", err)
	}
}

func TestLocalReusesFilesOfAFinishedDownloadWhenTheModelChangesPartly(t *testing.T) {
	requireUnix(t)
	f := newFakeFiles(t, map[string][]byte{})
	s := sherpaSpec(t, f)
	dir := t.TempDir()
	first := newLocal(s, dir, testPlatform, f.Client())
	first.Warm()
	waitState(t, first, LocalReady)
	s2 := sherpaSpec(t, f)
	f.set("/joiner.int8.onnx", []byte("a newer joiner"))
	s2.model[3] = f.download("/joiner.int8.onnx", "joiner.int8.onnx", nil)
	f.hits = map[string]int{}
	second := newLocal(s2, dir, testPlatform, f.Client())
	if second.State().State != LocalNotDownloaded {
		t.Fatalf("state = %+v", second.State())
	}
	second.Warm()
	waitState(t, second, LocalReady)
	if n := f.hits["/joiner.int8.onnx"]; n != 1 {
		t.Fatalf("the changed file was downloaded %d times", n)
	}
	for _, name := range []string{"/encoder.int8.onnx", "/decoder.int8.onnx", "/tokens.txt"} {
		if n := f.hits[name]; n != 0 {
			t.Fatalf("%s, which did not change, was downloaded %d times", name, n)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, s.id, "joiner.int8.onnx")); string(b) != "a newer joiner" {
		t.Fatalf("joiner = %q", b)
	}
	assertNoLeftovers(t, dir, s.id, ".partial", ".previous", ".old")
}

func TestLocalInterruptedExtractionInstallsNothingAndResumes(t *testing.T) {
	requireUnix(t)
	f := newFakeFiles(t, map[string][]byte{})
	s := sherpaSpec(t, f)
	good := readFixture(t, "runtime.tar.bz2")
	f.set("/runtime.tar.bz2", good[:len(good)/2])
	s = withRuntime(t, f, s)
	dir := t.TempDir()
	e := newLocal(s, dir, testPlatform, f.Client())
	e.Warm()
	st := waitState(t, e, LocalFailed)
	if st.ErrorCode == "" {
		t.Fatalf("state = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(dir, s.id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a failed extraction left the model's folder: %v", err)
	}
	f.set("/runtime.tar.bz2", good)
	s = withRuntime(t, f, s)
	e = newLocal(s, dir, testPlatform, f.Client())
	e.Warm()
	waitState(t, e, LocalReady)
	for _, name := range []string{"bin/sherpa-onnx-offline", "lib/libonnxruntime.so"} {
		if _, err := os.Stat(filepath.Join(dir, s.id, name)); err != nil {
			t.Fatal(err)
		}
	}
	assertNoLeftovers(t, dir, s.id, ".partial", ".previous", ".old")
}

func withRuntime(t *testing.T, f *fakeFiles, s spec) spec {
	t.Helper()
	rt := s.runtime[testPlatform][0]
	s.runtime = map[string][]download{testPlatform: {f.download("/runtime.tar.bz2", "", rt.members)}}
	return s
}

func TestLocalAnArchiveThatLacksAWantedFileInstallsNothing(t *testing.T) {
	requireUnix(t)
	f := newFakeFiles(t, map[string][]byte{})
	s := sherpaSpec(t, f)
	s.runtime = map[string][]download{testPlatform: {f.download("/runtime.tar.bz2", "", map[string]string{
		"bin/sherpa-onnx-offline": "bin/sherpa-onnx-offline", "lib/missing.so": "lib/missing.so",
	})}}
	dir := t.TempDir()
	e := newLocal(s, dir, testPlatform, f.Client())
	e.Warm()
	waitState(t, e, LocalFailed)
	if _, err := os.Stat(filepath.Join(dir, s.id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an incomplete archive left the model's folder: %v", err)
	}
}

func TestLocalRefusesWhatTheServerAnswersWrongly(t *testing.T) {
	requireUnix(t)
	cases := map[string]func(f *fakeFiles){
		"missing": func(f *fakeFiles) { delete(f.files, "/joiner.int8.onnx") },
		"longer":  func(f *fakeFiles) { f.files["/joiner.int8.onnx"] = []byte("fake joiner.int8.onnx and more") },
		"shorter": func(f *fakeFiles) { f.files["/joiner.int8.onnx"] = []byte("fake joiner") },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeFiles(t, map[string][]byte{})
			s := sherpaSpec(t, f)
			mutate(f)
			dir := t.TempDir()
			e := newLocal(s, dir, testPlatform, f.Client())
			e.Warm()
			waitState(t, e, LocalFailed)
			if _, err := os.Stat(filepath.Join(dir, s.id)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the model's folder exists: %v", err)
			}
		})
	}
}

func TestLocalDownloadStopsWhenItsContextEnds(t *testing.T) {
	requireUnix(t)
	f := newFakeFiles(t, map[string][]byte{})
	s := sherpaSpec(t, f)
	arrived := make(chan struct{})
	inner := f.Config.Handler
	f.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/encoder.int8.onnx" {
			close(arrived)
			<-r.Context().Done()
			return
		}
		inner.ServeHTTP(w, r)
	})
	dir := t.TempDir()
	e := newLocal(s, dir, testPlatform, f.Client())
	c, cancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() { result <- e.download(c) }()
	select {
	case <-arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the download never reached the stalled file")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the download did not stop")
	}
	if _, err := os.Stat(filepath.Join(dir, s.id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a cancelled download left the model's folder: %v", err)
	}
}

func TestLocalReportsProgressWhileDownloading(t *testing.T) {
	requireUnix(t)
	f := newFakeFiles(t, map[string][]byte{})
	s := sherpaSpec(t, f)
	release := make(chan struct{})
	arrived := make(chan struct{})
	inner := f.Config.Handler
	f.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/joiner.int8.onnx" {
			close(arrived)
			<-release
		}
		inner.ServeHTTP(w, r)
	})
	e := newLocal(s, t.TempDir(), testPlatform, f.Client())
	if e.Size() <= 0 {
		t.Fatalf("size = %d", e.Size())
	}
	e.Warm()
	select {
	case <-arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the download never reached the last file")
	}
	st := e.State()
	if st.State != LocalDownloading || st.Progress <= 0 || st.Progress > 0.99 {
		close(release)
		t.Fatalf("state = %+v", st)
	}
	close(release)
	if st := waitState(t, e, LocalReady); st.Progress != 0 {
		t.Fatalf("a ready engine reports progress %v", st.Progress)
	}
}

func TestLocalFilesAreMovedWithTheirFolderMode(t *testing.T) {
	requireUnix(t)
	f := newFakeFiles(t, map[string][]byte{"/cactus": []byte(cactusScript), "/whistle.cact": []byte("weights")})
	s := spec{id: "fake-whistle", kind: runCactus, maxPiece: 30, runtime: map[string][]download{
		testPlatform: {f.download("/cactus", "bin/cactus", nil)},
	}, model: []download{f.download("/whistle.cact", "whistle.cact", nil)}}
	dir := t.TempDir()
	e := newLocal(s, dir, testPlatform, f.Client())
	e.Warm()
	waitState(t, e, LocalReady)
	for name, want := range map[string]os.FileMode{"bin/cactus": 0o700, "whistle.cact": 0o600, readyFile: 0o600} {
		fi, err := os.Stat(filepath.Join(dir, s.id, name))
		if err != nil || fi.Mode().Perm() != want {
			t.Fatalf("%s: %v, %v", name, fi, err)
		}
	}
	reuseDir := t.TempDir()
	root := filepath.Join(reuseDir, s.id)
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "cactus"), []byte(cactusScript), 0o644); err != nil {
		t.Fatal(err)
	}
	again := newLocal(s, reuseDir, testPlatform, f.Client())
	hits := f.hits["/cactus"]
	again.Warm()
	waitState(t, again, LocalReady)
	if f.hits["/cactus"] != hits {
		t.Fatal("a verified runtime was downloaded again")
	}
	if fi, err := os.Stat(filepath.Join(root, "bin", "cactus")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("a reused runtime's mode: %v, %v", fi, err)
	}
}

func TestRunKillsAGrandchildAlongWithTheGroup(t *testing.T) {
	requireUnix(t)
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	script := filepath.Join(dir, "spawn")
	body := "#!/bin/sh\nsleep 60 &\necho $! > \"" + pidFile + "\"\nwait\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if _, err := run(c, command{argv: []string{script}, dir: dir}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("the grandchild %d outlived its group", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRunStartsTheCommandCleanAndFeedsItsInput(t *testing.T) {
	requireUnix(t)
	t.Setenv("TASKTO_TEST_SECRET", "not for the runtime")
	dir := t.TempDir()
	script := filepath.Join(dir, "env")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nenv | sort\ncat\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := run(ctx, command{argv: []string{script}, dir: dir, stdin: strings.NewReader("from stdin")})
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{"HOME=" + dir, "TMPDIR=" + dir, "CACTUS_TELEMETRY=0", "DO_NOT_TRACK=1", "LANG=C.UTF-8", "from stdin"} {
		if !strings.Contains(got, want) {
			t.Fatalf("output lacks %q: %s", want, got)
		}
	}
	if strings.Contains(got, "TASKTO_TEST_SECRET") {
		t.Fatalf("the secret reached the command: %s", got)
	}
}
