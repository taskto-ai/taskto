package speech

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/pinned"
)

const testPlatform = "testos/testarch"

type fakeFiles struct {
	*httptest.Server
	mu    sync.Mutex
	files map[string][]byte
	hits  map[string]int
}

func newFakeFiles(t *testing.T) *fakeFiles {
	f := &fakeFiles{files: map[string][]byte{}, hits: map[string]int{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		b, ok := f.files[r.URL.Path]
		f.hits[r.URL.Path]++
		f.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeFiles) set(p string, b []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[p] = b
}

func (f *fakeFiles) hitCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.hits {
		n += c
	}
	return n
}

func (f *fakeFiles) pin(t *testing.T, p, fixture string, members []string) pinned.File {
	b, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	f.set(p, b)
	sum := sha256.Sum256(b)
	m := map[string]string{}
	for _, name := range members {
		m[name] = name
	}
	return pinned.File{URL: f.URL + p, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b)), Members: m}
}

func fixtureFiles(t *testing.T, f *fakeFiles) []pinned.File {
	return []pinned.File{
		f.pin(t, "/runtime.tar.bz2", "runtime.tar.bz2", []string{"bin/sherpa-onnx-offline-tts", "lib/libonnxruntime.so", "share/fake.wav"}),
		f.pin(t, "/model.tar.bz2", "model.tar.bz2", modelFiles),
	}
}

type localFixture struct {
	t     *testing.T
	f     *fakeFiles
	dir   string
	files []pinned.File
	e     *LocalEngine
}

func newLocalFixture(t *testing.T) *localFixture {
	if !pinned.Supported() {
		t.Skip("local engines need Unix")
	}
	f := newFakeFiles(t)
	files := fixtureFiles(t, f)
	dir := t.TempDir()
	return &localFixture{t: t, f: f, dir: dir, files: files, e: newLocal(files, dir, testPlatform, f.Client())}
}

func (l *localFixture) root() string { return filepath.Join(l.dir, ModelSupertonic) }

func (l *localFixture) ready() {
	l.t.Helper()
	_, err := l.e.Speak(ctx, "warm up", Options{Language: "en"})
	if u, ok := unavailable(err); !ok || u.Code != apierr.CodeSpeechLocalDownloading {
		l.t.Fatalf("the first speak: err = %v", err)
	}
	l.wait(LocalReady)
}

func (l *localFixture) wait(want string) LocalState {
	l.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st := l.e.State()
		if st.State == want {
			return st
		}
		if time.Now().After(deadline) {
			l.t.Fatalf("state = %+v, want %s", st, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (l *localFixture) read(name string) string {
	b, err := os.ReadFile(filepath.Join(l.root(), name))
	if err != nil {
		l.t.Fatal(err)
	}
	return string(b)
}

func TestTheLocalVoiceDownloadsVerifiesAndSpeaks(t *testing.T) {
	t.Setenv("TASKTO_TEST_SECRET", "the runtime must not see this")
	l := newLocalFixture(t)
	if st := l.e.State(); st.State != LocalNotDownloaded {
		t.Fatalf("state = %+v", st)
	}
	l.ready()
	for _, name := range append([]string{"bin/sherpa-onnx-offline-tts", "lib/libonnxruntime.so", pinned.ReadyFile}, modelFiles...) {
		if _, err := os.Stat(filepath.Join(l.root(), name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(l.root(), "include")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file nothing asked for was extracted: %v", err)
	}
	if fi, _ := os.Stat(filepath.Join(l.root(), "bin/sherpa-onnx-offline-tts")); fi.Mode().Perm() != 0o700 {
		t.Fatalf("the runtime's mode is %v", fi.Mode())
	}
	if fi, _ := os.Stat(filepath.Join(l.root(), "voice.bin")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("a model file's mode is %v", fi.Mode())
	}

	audio, err := l.e.Speak(ctx, "Olá, tudo bem?", Options{Language: "pt-BR"})
	if err != nil || audio.Format != "wav" || !isWAV(audio.Bytes) {
		t.Fatalf("audio = %+v, err %v", audio, err)
	}
	calls := l.read("calls.log")
	for _, want := range []string{"arg:--lang=pt\n", "arg:--supertonic-voice-style=" + l.root() + "/voice.bin\n", "text:Olá, tudo bem?\n"} {
		if !strings.Contains(calls, want) {
			t.Fatalf("the runtime's arguments lack %q:\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "arg:Olá, tudo bem?") {
		t.Fatalf("the reply is an argument:\n%s", calls)
	}
	environment := l.read("env.log")
	if strings.Contains(environment, "TASKTO_TEST_SECRET") || strings.Contains(environment, "the runtime must not see this") {
		t.Fatalf("the runtime saw the server's environment:\n%s", environment)
	}
	if cwd := strings.TrimSpace(l.read("cwd.log")); !strings.HasPrefix(cwd, l.dir+"/job-") && !strings.HasPrefix(cwd, resolved(l.dir)+"/job-") {
		t.Fatalf("the runtime ran in %q", cwd)
	}
	if jobs, _ := filepath.Glob(filepath.Join(l.dir, "job-*")); len(jobs) != 0 {
		t.Fatalf("left behind: %v", jobs)
	}
	for _, partial := range []string{l.root() + ".partial", l.root() + ".old"} {
		if _, err := os.Stat(partial); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v", partial, err)
		}
	}
}

func resolved(dir string) string {
	r, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return dir
	}
	return r
}

func TestTheReplyIsNotInAnyProcessArguments(t *testing.T) {
	l := newLocalFixture(t)
	l.ready()
	const phrase = "hold ZZREPLYTEXTZZ"
	release := filepath.Join(l.root(), "release")
	releaseJob := sync.OnceFunc(func() {
		if err := os.WriteFile(release, nil, 0o600); err != nil {
			t.Error(err)
		}
	})
	speakCtx, cancelSpeak := context.WithTimeout(ctx, time.Minute)
	done := make(chan error, 1)
	finished := make(chan struct{})
	t.Cleanup(func() {
		releaseJob()
		cancelSpeak()
		<-finished
	})
	go func() {
		defer close(finished)
		_, err := l.e.Speak(speakCtx, phrase, Options{Language: "en"})
		done <- err
	}()

	var name string
	waitFor(t, "the reply file with its text", done, func() bool {
		jobs, _ := filepath.Glob(filepath.Join(l.dir, "job-*", "reply.txt"))
		if len(jobs) != 1 {
			return false
		}
		body, err := os.ReadFile(jobs[0])
		if err != nil || string(body) != phrase {
			return false
		}
		name = jobs[0]
		return true
	})

	fi, err := os.Stat(name)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the reply file is %v, err %v", fi, err)
	}
	dir, err := os.Stat(filepath.Dir(name))
	if err != nil || dir.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the job directory is %v, err %v", dir, err)
	}
	waitFor(t, "the runtime to start", done, func() bool {
		calls, err := os.ReadFile(filepath.Join(l.root(), "calls.log"))
		return err == nil && strings.Contains(string(calls), "text:"+phrase+"\n")
	})
	if runtime.GOOS == "linux" {
		waitFor(t, "the synthesis process", done, func() bool { return procHas("reply.txt") })
		if pid, cmd := argvHas(phrase); pid != "" {
			t.Fatalf("the reply is in a process's arguments: %s %s", pid, cmd)
		}
	}
	for _, line := range strings.Split(l.read("calls.log"), "\n") {
		if strings.HasPrefix(line, "arg:") && strings.Contains(line, phrase) {
			t.Fatalf("the reply is an argument:\n%s", l.read("calls.log"))
		}
	}

	releaseJob()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the synthesis did not finish after it was released")
	}
}

func waitFor(t *testing.T, what string, done <-chan error, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !ok() {
		select {
		case err := <-done:
			t.Fatalf("the synthesis ended before %s was seen, err %v", what, err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was never seen", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func argvHas(secret string) (string, string) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return "", ""
	}
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil || !strings.Contains(strings.ReplaceAll(string(b), "\x00", " "), secret) {
			continue
		}
		return e.Name(), strings.ReplaceAll(string(b), "\x00", " ")
	}
	return "", ""
}

func procHas(dir string) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err == nil && strings.Contains(strings.ReplaceAll(string(b), "\x00", " "), dir) {
			return true
		}
	}
	return false
}

func TestATextThatLooksLikeAnOptionIsNeverOne(t *testing.T) {
	l := newLocalFixture(t)
	l.ready()
	elsewhere := filepath.Join(t.TempDir(), "taken.wav")
	text := "--output-filename=" + elsewhere
	audio, err := l.e.Speak(ctx, text, Options{Language: "en"})
	if err != nil || !isWAV(audio.Bytes) {
		t.Fatalf("audio = %+v, err %v", audio, err)
	}
	if _, err := os.Stat(elsewhere); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the text chose where the audio went: %v", err)
	}
	calls := l.read("calls.log")
	if !strings.Contains(calls, "text:"+text+"\n") || strings.Contains(calls, "arg:"+text) {
		t.Fatalf("the text was taken as an argument:\n%s", calls)
	}
}

func TestAFileThatDoesNotMatchItsPinIsNeverInstalled(t *testing.T) {
	l := newLocalFixture(t)
	good := l.f.files["/model.tar.bz2"]
	bad := append([]byte(nil), good...)
	bad[len(bad)/2] ^= 0xff
	l.f.set("/model.tar.bz2", bad)

	if _, err := l.e.Speak(ctx, "hello", Options{Language: "en"}); err == nil {
		t.Fatal("the first speak should be refused while downloading")
	}
	st := l.wait(LocalFailed)
	if st.ErrorCode != apierr.CodeSpeechLocalFailed || strings.Contains(st.Error, "sha256") {
		t.Fatalf("state = %+v", st)
	}
	if _, err := os.Stat(l.root()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a failed download left an install: %v", err)
	}
	if new(pinned.Checker).Ready(l.root(), l.files) {
		t.Fatal("a failed download reads as ready")
	}
	if _, err := os.Stat(l.root() + ".partial"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a partial install was left: %v", err)
	}

	l.f.set("/model.tar.bz2", good)
	if _, err := l.e.Speak(ctx, "hello", Options{Language: "en"}); err == nil {
		t.Fatal("the retry should be refused while downloading")
	}
	l.wait(LocalReady)
	if _, err := l.e.Speak(ctx, "hello", Options{Language: "en"}); err != nil {
		t.Fatal(err)
	}
}

func TestAnInstallThatLostAFileIsDownloadedAgainBeforeItRuns(t *testing.T) {
	l := newLocalFixture(t)
	l.ready()
	if err := os.Remove(filepath.Join(l.root(), "voice.bin")); err != nil {
		t.Fatal(err)
	}
	_, err := l.e.Speak(ctx, "hello", Options{Language: "en"})
	if u, ok := unavailable(err); !ok || u.Code != apierr.CodeSpeechLocalDownloading {
		t.Fatalf("err = %v", err)
	}
	l.wait(LocalReady)
	if _, err := l.e.Speak(ctx, "hello", Options{Language: "en"}); err != nil {
		t.Fatal(err)
	}
	if strings.Count(l.read("calls.log"), "call\n") != 1 {
		t.Fatalf("the runtime ran without its file:\n%s", l.read("calls.log"))
	}
}

func TestAnInstalledFileWithOtherBytesIsDownloadedAgainBeforeItRuns(t *testing.T) {
	for name, delta := range map[string]int{"shorter": -1, "same size": 0} {
		t.Run(name, func(t *testing.T) {
			l := newLocalFixture(t)
			l.ready()
			path := filepath.Join(l.root(), "bin", "sherpa-onnx-offline-tts")
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			ran := filepath.Join(t.TempDir(), "ran")
			script := "#!/bin/sh\ntouch " + ran + "\n"
			padding := strings.Repeat("#", int(fi.Size())+delta-len(script)-1) + "\n"
			if err := os.WriteFile(path, []byte(script+padding), 0o700); err != nil {
				t.Fatal(err)
			}
			later := fi.ModTime().Add(time.Hour)
			if err := os.Chtimes(path, later, later); err != nil {
				t.Fatal(err)
			}
			_, err = l.e.Speak(ctx, "hello", Options{Language: "en"})
			if u, ok := unavailable(err); !ok || u.Code != apierr.CodeSpeechLocalDownloading {
				t.Fatalf("err = %v", err)
			}
			l.wait(LocalReady)
			if _, err := l.e.Speak(ctx, "hello", Options{Language: "en"}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a changed runtime was run: %v", err)
			}
		})
	}
}

func TestAJobThatWaitedForTheVoiceChecksTheInstalledFilesAgainBeforeItRuns(t *testing.T) {
	l := newLocalFixture(t)
	l.ready()
	first := make(chan error, 1)
	go func() {
		_, err := l.e.Speak(ctx, "slow", Options{Language: "en"})
		first <- err
	}()
	for l.e.jobsInUse() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	second := make(chan error, 1)
	go func() {
		_, err := l.e.Speak(ctx, "second", Options{Language: "en"})
		second <- err
	}()
	time.Sleep(200 * time.Millisecond)
	path := filepath.Join(l.root(), "voice.bin")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", int(fi.Size()))), 0o600); err != nil {
		t.Fatal(err)
	}
	later := fi.ModTime().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	err = <-second
	if u, ok := unavailable(err); !ok || u.Code != apierr.CodeSpeechLocalDownloading {
		t.Fatalf("the queued job ran after the model changed: err = %v", err)
	}
	if n := strings.Count(l.read("calls.log"), "call\n"); n != 1 {
		t.Fatalf("calls = %d:\n%s", n, l.read("calls.log"))
	}
	l.wait(LocalReady)
}

func TestALanguageWithNoVoiceIsRefusedBeforeAnythingIsDownloaded(t *testing.T) {
	l := newLocalFixture(t)
	for _, tag := range []string{"zh-CN", "xx", "la"} {
		_, err := l.e.Speak(ctx, "hello", Options{Language: tag})
		if u, ok := unavailable(err); !ok || u.Code != apierr.CodeSpeechLanguageUnsupported {
			t.Fatalf("%s: err = %v", tag, err)
		}
	}
	if l.f.hitCount() != 0 || l.e.State().State != LocalNotDownloaded {
		t.Fatalf("a download started: %d requests, state %+v", l.f.hitCount(), l.e.State())
	}
	for tag, want := range map[string]string{"": "en", "pt-BR": "pt", "EN-us": "en", "ja": "ja"} {
		if got, ok := voiceLanguage(tag); !ok || got != want {
			t.Fatalf("%q: got %q, %v", tag, got, ok)
		}
	}
}

func TestOnlyOneLocalJobRunsAtATime(t *testing.T) {
	l := newLocalFixture(t)
	l.ready()
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := l.e.Speak(ctx, "slow", Options{Language: "en"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a job overlapped another: %v", err)
		}
	}
	if strings.Count(l.read("calls.log"), "call\n") != 3 {
		t.Fatalf("calls:\n%s", l.read("calls.log"))
	}
}

func TestAJobWaitingForTheVoiceEndsWithItsContextAndNeverRuns(t *testing.T) {
	l := newLocalFixture(t)
	l.ready()
	started := make(chan struct{})
	go func() {
		close(started)
		_, _ = l.e.Speak(ctx, "slow", Options{Language: "en"})
	}()
	<-started
	for l.e.jobsInUse() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	waiting, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	begun := time.Now()
	_, err := l.e.Speak(waiting, "second", Options{Language: "en"})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(begun) > 900*time.Millisecond {
		t.Fatalf("err = %v after %v", err, time.Since(begun))
	}
	for l.e.jobsInUse() != 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if strings.Contains(l.read("calls.log"), "second") {
		t.Fatalf("the waiting job ran:\n%s", l.read("calls.log"))
	}
}

func (e *LocalEngine) jobsInUse() int { return len(e.jobs) }

func TestTheRuntimeIsKilledWithItsChildrenAtTheCallersBound(t *testing.T) {
	l := newLocalFixture(t)
	l.ready()
	bound, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	begun := time.Now()
	_, err := l.e.Speak(bound, "sleep", Options{Language: "en"})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(begun) > 8*time.Second {
		t.Fatalf("err = %v after %v", err, time.Since(begun))
	}
	pid, perr := strconv.Atoi(strings.TrimSpace(l.read("child.pid")))
	if perr != nil {
		t.Fatal(perr)
	}
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("the runtime's child %d is still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAnAnswerThatIsNotWavOrIsTooBigOrMissingIsRefused(t *testing.T) {
	l := newLocalFixture(t)
	l.ready()
	for text, want := range map[string]string{
		"notwav": "not WAV", "huge": "over", "nofile": "wrote no audio", "fail": "exit status 3",
	} {
		audio, err := l.e.Speak(ctx, text, Options{Language: "en"})
		if err == nil || !strings.Contains(err.Error(), want) || len(audio.Bytes) != 0 {
			t.Fatalf("%s: audio %d bytes, err = %v", text, len(audio.Bytes), err)
		}
	}
}

func TestAFailureNeverCarriesTheReplyIntoTheError(t *testing.T) {
	l := newLocalFixture(t)
	l.ready()
	text := "fail this private sentence"
	_, err := l.e.Speak(ctx, text, Options{Language: "en"})
	if err == nil || !strings.Contains(err.Error(), "exit status 3") || strings.Contains(err.Error(), "boom") || strings.Contains(err.Error(), "private") {
		t.Fatalf("err = %v", err)
	}
}

func TestAPlatformWithNoBuildNeverDownloads(t *testing.T) {
	f := newFakeFiles(t)
	e := newLocal(nil, t.TempDir(), "plan9/mips", f.Client())
	st := e.State()
	if st.State != LocalUnavailable || st.ErrorCode != apierr.CodeSpeechLocalNoBuild || st.ErrorParams["platform"] != "plan9/mips" {
		t.Fatalf("state = %+v", st)
	}
	_, err := e.Speak(ctx, "hello", Options{Language: "en"})
	if u, ok := unavailable(err); !ok || u.Code != apierr.CodeSpeechLocalNoBuild || f.hitCount() != 0 {
		t.Fatalf("err = %v, %d requests", err, f.hitCount())
	}
}

func TestEveryPinnedPlatformNamesTheRuntimeAndTheModelByHash(t *testing.T) {
	for platform, rt := range runtimes {
		files := filesFor(platform)
		if len(files) != 2 || files[0].SHA256 != rt.SHA256 || len(files[0].SHA256) != 64 || len(files[1].SHA256) != 64 {
			t.Fatalf("%s: %+v", platform, files)
		}
		for _, f := range files {
			if !strings.HasPrefix(f.URL, "https://github.com/k2-fsa/sherpa-onnx/releases/download/") || f.Size <= 0 {
				t.Fatalf("%s: %+v", platform, f)
			}
		}
		capi := "lib/" + cAPILib(platform)
		if files[0].Members[capi] != capi || files[0].Members["bin/sherpa-onnx-offline-tts"] == "" {
			t.Fatalf("%s: the voice library is not pinned: %+v", platform, files[0].Members)
		}
	}
	if filesFor("plan9/mips") != nil || len(NewLocal(t.TempDir(), egress.Any).Credits()) == 0 {
		t.Fatal("an unknown platform has files, or the credits are empty")
	}
}

func TestTheLocalVoiceThroughTheRoutes(t *testing.T) {
	l := newLocalFixture(t)
	e := newEnv(t, egress.Policy{}, func(c *Config) { c.Local = l.e })
	owner, ws := e.setup()
	e.replies.allow(1, owner.id, true)

	st := decode[Status](t, owner.do(http.MethodGet, route(ws, ""), nil))
	if st.Engine != EngineLocal || st.Local == nil || st.Local.State != LocalNotDownloaded || st.ReasonCode != apierr.CodeSpeechLocalNotDownloaded ||
		len(st.Credits) == 0 {
		t.Fatalf("status = %+v", st)
	}
	rec := owner.do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusServiceUnavailable)
	if body := decode[struct {
		Code   apierr.Code   `json:"code"`
		Params apierr.Params `json:"params"`
	}](t, rec); body.Code != apierr.CodeSpeechLocalDownloading || body.Params["percent"] == nil {
		t.Fatalf("body = %+v", body)
	}
	l.wait(LocalReady)
	rec = owner.do(http.MethodPost, route(ws, "synthesis"), ask(1))
	expect(t, rec, http.StatusOK)
	if rec.Header().Get("Content-Type") != "audio/wav" || !isWAV(rec.Body.Bytes()) {
		t.Fatalf("reply = %v", rec.Header())
	}
	if st := decode[Status](t, owner.do(http.MethodGet, route(ws, ""), nil)); st.Reason != "" || st.Local.State != LocalReady {
		t.Fatalf("status = %+v", st)
	}

	unsupported := ask(1)
	unsupported["language"] = "zh-CN"
	rec = owner.do(http.MethodPost, route(ws, "synthesis"), unsupported)
	expect(t, rec, http.StatusUnprocessableEntity)
	if codeOf(t, rec) != apierr.CodeSpeechLanguageUnsupported {
		t.Fatalf("code = %s", codeOf(t, rec))
	}
}

func TestARelativeCacheDirectoryStillRunsTheRuntime(t *testing.T) {
	l := newLocalFixture(t)
	t.Chdir(t.TempDir())
	e := newLocal(l.files, "relative-cache", testPlatform, l.f.Client())
	if _, err := e.Speak(ctx, "hello", Options{Language: "en"}); err == nil {
		t.Fatal("the first speak should be refused while downloading")
	}
	deadline := time.Now().Add(10 * time.Second)
	for e.State().State != LocalReady {
		if time.Now().After(deadline) {
			t.Fatalf("state = %+v", e.State())
		}
		time.Sleep(10 * time.Millisecond)
	}
	audio, err := e.Speak(ctx, "hello", Options{Language: "en"})
	if err != nil || !isWAV(audio.Bytes) {
		t.Fatalf("audio %d bytes, err = %v", len(audio.Bytes), err)
	}
}

func TestAVerifiedVoiceLeftStagedByACrashIsInstalledWithoutFetchingAgain(t *testing.T) {
	l := newLocalFixture(t)
	l.ready()
	fetched := l.f.hitCount()
	if err := os.Rename(l.root(), l.root()+".partial"); err != nil {
		t.Fatal(err)
	}
	restarted := newLocal(l.files, l.dir, testPlatform, l.f.Client())
	if restarted.State().State != LocalNotDownloaded {
		t.Fatalf("a staged voice reads as %+v", restarted.State())
	}
	restarted.Warm()
	deadline := time.Now().Add(10 * time.Second)
	for restarted.State().State != LocalReady {
		if time.Now().After(deadline) {
			t.Fatalf("state = %+v", restarted.State())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := l.f.hitCount(); got != fetched {
		t.Fatalf("a verified staged voice was fetched again: %d requests, then %d", fetched, got)
	}
}
