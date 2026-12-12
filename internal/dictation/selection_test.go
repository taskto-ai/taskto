package dictation

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/pinned"
)

type gatedTransport struct {
	base  http.RoundTripper
	mu    sync.Mutex
	gate  chan struct{}
	paths map[string]int
}

func (g *gatedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	g.mu.Lock()
	g.paths[r.URL.Path]++
	gate := g.gate
	g.mu.Unlock()
	if gate != nil && r.URL.Path == "/encoder.int8.onnx" {
		<-gate
	}
	return g.base.RoundTrip(r)
}

func (g *gatedTransport) hits(path string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.paths[path]
}

type picker struct {
	t     *testing.T
	f     *fakeFiles
	dir   string
	trans *gatedTransport
	mu    sync.Mutex
	made  map[string]int
	svc   *Service
	spoil bool
}

func newPicker(t *testing.T, hold bool) *picker {
	t.Helper()
	if !pinned.Supported() {
		t.Skip("local engines need Unix")
	}
	f := newFakeFiles(t, map[string][]byte{})
	sherpaSpec(t, f)
	trans := &gatedTransport{base: f.Client().Transport, paths: map[string]int{}}
	if hold {
		trans.gate = make(chan struct{})
	}
	p := &picker{t: t, f: f, dir: t.TempDir(), trans: trans, made: map[string]int{}}
	p.svc = New(Config{Egress: egress.Policy{}, NewLocal: p.factory})
	return p
}

func (p *picker) factory(model string) (Local, error) {
	p.mu.Lock()
	p.made[model]++
	p.mu.Unlock()
	s := sherpaSpec(p.t, p.f)
	s.id = model
	if p.spoil {
		p.f.set("/tokens.txt", []byte("bytes the pin does not name"))
	}
	return newLocal(s, p.dir, testPlatform, &http.Client{Transport: p.trans}), nil
}

func (p *picker) choose(model string) {
	p.svc.SetLocal(model)
	p.svc.WarmLocal()
}

func (p *picker) madeOf(model string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.made[model]
}

func TestChoosingAModelDownloadsItOnceAndReselectingStartsNothingMore(t *testing.T) {
	p := newPicker(t, false)
	p.choose("parakeet-v3")
	chosen := p.svc.selected()
	if chosen == nil || chosen.Model() != "parakeet-v3" {
		t.Fatalf("selected = %v", chosen)
	}
	waitState(t, chosen, LocalReady)
	if n := p.trans.hits("/runtime.tar.bz2"); n != 1 {
		t.Fatalf("the runtime was fetched %d times", n)
	}
	for range 3 {
		p.choose("parakeet-v3")
	}
	p.svc.SetLocal(LocalOff)
	if p.svc.selected() != nil {
		t.Fatal("off kept an engine selected")
	}
	p.choose("parakeet-v3")
	if p.svc.selected() != chosen {
		t.Fatal("selecting the model again made another engine")
	}
	if p.madeOf("parakeet-v3") != 1 || p.trans.hits("/runtime.tar.bz2") != 1 || p.trans.hits("/encoder.int8.onnx") != 1 {
		t.Fatalf("made %d engines, %d runtime and %d encoder fetches", p.madeOf("parakeet-v3"), p.trans.hits("/runtime.tar.bz2"), p.trans.hits("/encoder.int8.onnx"))
	}
}

func TestSelectingOffAndAgainWhileItDownloadsStartsNoSecondDownloader(t *testing.T) {
	p := newPicker(t, true)
	p.choose("parakeet-v3")
	chosen := p.svc.selected()
	waitState(t, chosen, LocalDownloading)
	deadline := time.Now().Add(5 * time.Second)
	for p.trans.hits("/encoder.int8.onnx") == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	p.svc.SetLocal(LocalOff)
	p.choose("parakeet-v3")
	p.choose("parakeet-v3")
	close(p.trans.gate)
	waitState(t, chosen, LocalReady)
	if p.svc.selected() != chosen || p.madeOf("parakeet-v3") != 1 {
		t.Fatalf("another engine was made: %d", p.madeOf("parakeet-v3"))
	}
	if n := p.trans.hits("/encoder.int8.onnx"); n != 1 {
		t.Fatalf("the encoder was fetched %d times", n)
	}
}

func TestOffFreesNothingAndTheLocalEngineAnswersOff(t *testing.T) {
	p := newPicker(t, false)
	p.choose("parakeet-v3")
	waitState(t, p.svc.selected(), LocalReady)
	p.svc.SetLocal(LocalOff)
	if _, err := os.Stat(filepath.Join(p.dir, "parakeet-v3", readyFile)); err != nil {
		t.Fatalf("off removed the model: %v", err)
	}
	_, _, err := p.svc.engine(1, settings{engine: EngineLocal})
	if u, ok := unavailable(err); !ok || u.Code != apierr.CodeDictationLocalOff {
		t.Fatalf("err = %v", err)
	}
}

func TestAChoiceThatIsNotDownloadedStartsNothingUntilItIsWarmed(t *testing.T) {
	f := newFakeFiles(t, map[string][]byte{})
	e := newLocal(sherpaSpec(t, f), t.TempDir(), testPlatform, f.Client())
	svc := New(Config{Local: e})
	if st := e.State(); st.State != LocalNotDownloaded || len(f.hits) != 0 {
		t.Fatalf("a start downloaded: %+v, %v", st, f.hits)
	}
	svc.WarmLocal()
	waitState(t, e, LocalReady)
	if n := f.hits["/runtime.tar.bz2"]; n != 1 {
		t.Fatalf("the runtime was fetched %d times", n)
	}
}

func TestTheModelsListSaysTheirPinnedSizeAndState(t *testing.T) {
	f := newFakeFiles(t, map[string][]byte{})
	s := sherpaSpec(t, f)
	var want int64
	for _, d := range s.files(testPlatform) {
		want += d.size
	}
	dir := t.TempDir()
	svc := New(Config{NewLocal: func(model string) (Local, error) {
		s := sherpaSpec(t, f)
		s.id = model
		platform := testPlatform
		if model == ModelWhistle {
			platform = "plan9/mips"
		}
		return newLocal(s, dir, platform, f.Client()), nil
	}})
	got := svc.LocalModels()
	if len(got) != 2 || got[0].Model != ModelParakeet || got[1].Model != ModelWhistle {
		t.Fatalf("models = %+v", got)
	}
	if got[0].SizeBytes != want || got[0].State != LocalNotDownloaded {
		t.Fatalf("parakeet = %+v, want %d bytes not downloaded", got[0], want)
	}
	if got[1].State != LocalUnavailable || got[1].ErrorCode != apierr.CodeDictationLocalNoBuild || got[1].ErrorParams["platform"] != "plan9/mips" || got[1].ErrorParams["model"] != got[1].Model || got[1].SizeBytes != 0 {
		t.Fatalf("an unsupported build = %+v", got[1])
	}
	if len(f.hits) != 0 {
		t.Fatalf("listing the models downloaded: %v", f.hits)
	}
}

func TestARequestReadsOneEngineWhileTheSelectionChanges(t *testing.T) {
	local := &fakeLocal{state: LocalState{State: LocalReady}, text: "x"}
	e := newEnv(t, local, egress.Policy{}, func(c *Config) {
		c.NewLocal = func(string) (Local, error) { return local, nil }
	})
	_, ws := e.setup()
	stop := make(chan struct{})
	var flips sync.WaitGroup
	flips.Add(1)
	go func() {
		defer flips.Done()
		for {
			select {
			case <-stop:
				return
			default:
				e.svc.SetLocal(LocalOff)
				e.svc.SetLocal("fake-model")
			}
		}
	}()
	for range 3000 {
		if _, err := e.svc.status(ctx, ws); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	flips.Wait()
}

func TestTwoLocalModelsNeverRunTwoJobsAtOnce(t *testing.T) {
	p := newPicker(t, false)
	p.choose("parakeet-v3")
	first := p.svc.selected()
	waitState(t, first, LocalReady)
	p.choose("whistle")
	second := p.svc.selected()
	waitState(t, second, LocalReady)
	if first == second {
		t.Fatal("two models share an engine")
	}
	localJobs <- struct{}{}
	defer func() { <-localJobs }()
	for _, e := range []Local{first, second} {
		waiting, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		_, err := e.Transcribe(waiting, tone(SampleRate, nil), Options{})
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s ran while another local job held the slot: %v", e.Model(), err)
		}
	}
}

type namedLocal struct {
	*fakeLocal
	model  string
	onWarm func()
}

func (n *namedLocal) Model() string { return n.model }

func (n *namedLocal) Warm() {
	n.fakeLocal.Warm()
	if n.onWarm != nil {
		n.onWarm()
	}
}

func TestTheWarmRouteAnswersForTheEngineItWarmed(t *testing.T) {
	first := &namedLocal{fakeLocal: &fakeLocal{state: LocalState{State: LocalReady}}, model: "first"}
	second := &namedLocal{fakeLocal: &fakeLocal{state: LocalState{State: LocalReady}}, model: "second"}
	e := newEnv(t, nil, egress.Policy{}, func(c *Config) {
		c.NewLocal = func(model string) (Local, error) {
			if model == "second" {
				return second, nil
			}
			return first, nil
		}
	})
	e.svc.SetLocal("first")
	first.onWarm = func() { e.svc.SetLocal("second") }
	owner, ws := e.setup()
	rec := owner.do(http.MethodPost, route(ws, "warm"), nil)
	expect(t, rec, http.StatusOK)
	reply := decode[StatusReply](t, rec)
	if first.warms != 1 || second.warms != 0 {
		t.Fatalf("warms = %d and %d", first.warms, second.warms)
	}
	if reply.Local == nil || reply.Local.Model != "first" {
		t.Fatalf("the reply is for %+v, the engine warmed was first", reply.Local)
	}
}

func TestTheWarmRouteAnswersForTheWorkspaceSettingsItWarmedUnder(t *testing.T) {
	local := &namedLocal{fakeLocal: &fakeLocal{state: LocalState{State: LocalDownloading}}, model: "first"}
	e := newEnv(t, nil, egress.Policy{}, func(c *Config) { c.Local = local })
	owner, ws := e.setup()
	local.onWarm = func() {
		expect(t, owner.do(http.MethodPatch, route(ws, ""), map[string]any{"engine": "api"}), http.StatusOK)
	}
	rec := owner.do(http.MethodPost, route(ws, "warm"), nil)
	expect(t, rec, http.StatusOK)
	reply := decode[StatusReply](t, rec)
	if local.warms != 1 {
		t.Fatalf("warms = %d", local.warms)
	}
	if reply.Engine != EngineLocal || reply.Settings.Engine != EngineLocal || reply.Local == nil || reply.ReasonCode != apierr.CodeDictationLocalDownloading {
		t.Fatalf("the reply is for %q (settings %q), local %+v, reason %q; the workspace was on the local engine when it warmed", reply.Engine, reply.Settings.Engine, reply.Local, reply.ReasonCode)
	}
}
