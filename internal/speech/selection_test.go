package speech

import (
	"net/http"
	"os"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/pinned"
)

func newChoice(t *testing.T) (*localFixture, *Service, *int) {
	t.Helper()
	l := newLocalFixture(t)
	made := 0
	svc := New(Config{Egress: egress.Policy{}, NewLocal: func(string) (Engine, error) {
		made++
		return l.e, nil
	}})
	return l, svc, &made
}

func TestChoosingTheVoiceDownloadsItOnceAndReselectingStartsNothingMore(t *testing.T) {
	l, svc, made := newChoice(t)
	svc.SetLocal(ModelSupertonic)
	if svc.selected() != Engine(l.e) {
		t.Fatal("the voice was not selected")
	}
	l.wait(LocalReady)
	fetched := l.f.hitCount()
	if fetched != len(l.files) {
		t.Fatalf("%d requests for %d pinned files", fetched, len(l.files))
	}
	for range 3 {
		svc.SetLocal(ModelSupertonic)
	}
	svc.SetLocal(LocalOff)
	if svc.selected() != nil {
		t.Fatal("off kept the voice selected")
	}
	svc.SetLocal(ModelSupertonic)
	if *made != 1 || l.f.hitCount() != fetched || svc.selected() != Engine(l.e) {
		t.Fatalf("made %d engines, %d requests after %d", *made, l.f.hitCount(), fetched)
	}
}

func TestSelectingOffAndAgainWhileTheVoiceDownloadsStartsNoSecondDownloader(t *testing.T) {
	l := newLocalFixture(t)
	gate := make(chan struct{})
	var once sync.Once
	l.e.client.Transport = holdFirst{base: l.f.Client().Transport, gate: gate, once: &once}
	made := 0
	svc := New(Config{NewLocal: func(string) (Engine, error) { made++; return l.e, nil }})
	svc.SetLocal(ModelSupertonic)
	l.wait(LocalDownloading)
	svc.SetLocal(LocalOff)
	svc.SetLocal(ModelSupertonic)
	svc.SetLocal(ModelSupertonic)
	close(gate)
	l.wait(LocalReady)
	if made != 1 || l.f.hitCount() != len(l.files) {
		t.Fatalf("made %d engines, %d requests for %d files", made, l.f.hitCount(), len(l.files))
	}
}

func TestOffFreesNothingAndTheLocalVoiceAnswersOff(t *testing.T) {
	l, svc, _ := newChoice(t)
	svc.SetLocal(ModelSupertonic)
	l.wait(LocalReady)
	svc.SetLocal(LocalOff)
	if _, err := os.Stat(l.root()); err != nil {
		t.Fatalf("off removed the voice: %v", err)
	}
	_, _, err := svc.engine(1, settings{engine: EngineLocal})
	if u, ok := unavailable(err); !ok || u.Code != apierr.CodeSpeechLocalOff {
		t.Fatalf("err = %v", err)
	}
}

func TestAVoiceChosenAtStartDownloadsNothingUntilItIsWarmed(t *testing.T) {
	l := newLocalFixture(t)
	svc := New(Config{Local: l.e})
	if l.f.hitCount() != 0 || l.e.State().State != LocalNotDownloaded {
		t.Fatal("a start downloaded")
	}
	svc.WarmLocal()
	l.wait(LocalReady)
	if l.f.hitCount() != len(l.files) {
		t.Fatalf("%d requests", l.f.hitCount())
	}
}

func TestTheVoiceListSaysItsPinnedSizeAndAnUnsupportedBuild(t *testing.T) {
	l, svc, _ := newChoice(t)
	got := svc.LocalModels()
	if len(got) != 1 || got[0].Model != ModelSupertonic || got[0].SizeBytes != pinned.Total(l.files) || got[0].State != LocalNotDownloaded {
		t.Fatalf("models = %+v", got)
	}
	if l.f.hitCount() != 0 {
		t.Fatal("listing downloaded")
	}
	none := New(Config{NewLocal: func(string) (Engine, error) {
		return newLocal(nil, t.TempDir(), "plan9/mips", l.f.Client()), nil
	}}).LocalModels()
	if len(none) != 1 || none[0].State != LocalUnavailable || none[0].ErrorCode != apierr.CodeSpeechLocalNoBuild ||
		none[0].ErrorParams["platform"] != "plan9/mips" || none[0].SizeBytes != 0 {
		t.Fatalf("an unsupported build = %+v", none)
	}
}

type holdFirst struct {
	base http.RoundTripper
	gate chan struct{}
	once *sync.Once
}

func (h holdFirst) RoundTrip(r *http.Request) (*http.Response, error) {
	h.once.Do(func() { <-h.gate })
	return h.base.RoundTrip(r)
}

func TestSavingTheSameChoiceAgainDoesNotRetryAFailedVoiceDownload(t *testing.T) {
	l := newLocalFixture(t)
	l.f.set("/model.tar.bz2", []byte("not the pinned bytes"))
	svc := New(Config{NewLocal: func(string) (Engine, error) { return l.e, nil }})
	svc.SetLocal(ModelSupertonic)
	l.wait(LocalFailed)
	before := l.f.hitCount()
	for range 3 {
		svc.SetLocal(ModelSupertonic)
	}
	if st := l.e.State(); st.State != LocalFailed || l.f.hitCount() != before {
		t.Fatalf("an unrelated save retried: %+v, %d requests after %d", st, l.f.hitCount(), before)
	}
}
