package speech

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/pinned"
)

const (
	LocalNotDownloaded = "not_downloaded"
	LocalDownloading   = "downloading"
	LocalReady         = "ready"
	LocalFailed        = "failed"
	LocalUnavailable   = "unavailable"
)

const downloadTimeout = 2 * time.Hour

type LocalState struct {
	State       string        `json:"state"`
	Progress    float64       `json:"progress,omitempty"`
	Error       string        `json:"error,omitempty"`
	ErrorCode   apierr.Code   `json:"error_code,omitempty"`
	ErrorParams apierr.Params `json:"error_params,omitempty"`
}

type LocalEngine struct {
	files    []pinned.File
	dir      string
	client   *http.Client
	platform string
	total    int64
	check    pinned.Checker

	mu    sync.Mutex
	state LocalState
	done  atomic.Int64
	jobs  chan struct{}
}

func NewLocal(dir string, policy egress.Policy) *LocalEngine {
	return newLocal(filesFor(platform()), dir, platform(), pinned.Client(policy))
}

func newLocal(files []pinned.File, dir, platform string, client *http.Client) *LocalEngine {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	e := &LocalEngine{files: files, dir: dir, client: client, platform: platform, total: pinned.Total(files), jobs: make(chan struct{}, 1)}
	switch {
	case files == nil || !pinned.Supported():
		e.state = LocalState{
			State: LocalUnavailable, Error: fmt.Sprintf("the local voice has no build for %s", platform),
			ErrorCode: apierr.CodeSpeechLocalNoBuild, ErrorParams: apierr.Params{"platform": platform},
		}
	case e.check.Ready(e.root(), files):
		e.state = LocalState{State: LocalReady}
	default:
		e.state = LocalState{State: LocalNotDownloaded}
	}
	return e
}

func (e *LocalEngine) Credits() []Credit { return slices.Clone(credits) }

func (e *LocalEngine) root() string { return filepath.Join(e.dir, ModelSupertonic) }

func (e *LocalEngine) State() LocalState {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.state
	if st.State == LocalDownloading && e.total > 0 {
		st.Progress = min(float64(e.done.Load())/float64(e.total), 0.99)
	}
	return st
}

func (e *LocalEngine) Warm() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state.State != LocalNotDownloaded && e.state.State != LocalFailed {
		return
	}
	e.state = LocalState{State: LocalDownloading}
	e.done.Store(0)
	go e.fetch()
}

func (e *LocalEngine) fetch() {
	ctx, cancel := context.WithTimeout(context.Background(), downloadTimeout)
	defer cancel()
	started := time.Now()
	slog.Info("speech: downloading the local voice", "bytes", e.total, "dir", e.root())
	err := pinned.Install(ctx, e.client, e.root(), e.files, &e.done)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		slog.Error("speech: downloading the local voice failed", "err", err)
		e.state = LocalState{
			State: LocalFailed, Error: "downloading the local voice failed; the server log says why, and the next play tries again",
			ErrorCode: apierr.CodeSpeechLocalFailed,
		}
		return
	}
	slog.Info("speech: the local voice is ready", "took", time.Since(started).Round(time.Second))
	e.state = LocalState{State: LocalReady}
}

func (e *LocalEngine) notReady() error {
	e.mu.Lock()
	if e.state.State == LocalReady && !e.check.Ready(e.root(), e.files) {
		e.state = LocalState{State: LocalNotDownloaded}
	}
	ready := e.state.State == LocalReady
	e.mu.Unlock()
	if ready {
		return nil
	}
	e.Warm()
	return LocalReason(e.State())
}

func LocalReason(ls LocalState) *Unavailable {
	switch ls.State {
	case LocalNotDownloaded:
		return &Unavailable{Reason: "the local voice isn't downloaded yet: it downloads on first use", Code: apierr.CodeSpeechLocalNotDownloaded}
	case LocalDownloading:
		percent := int(ls.Progress * 100)
		return &Unavailable{
			Reason: fmt.Sprintf("the local voice is downloading (%d%%)", percent),
			Code:   apierr.CodeSpeechLocalDownloading, Params: apierr.Params{"percent": percent},
		}
	}
	if ls.Error != "" {
		return &Unavailable{Reason: ls.Error, Code: ls.ErrorCode, Params: ls.ErrorParams}
	}
	return &Unavailable{Reason: "the local voice can't run on this server", Code: apierr.CodeSpeechLocalNoBuild}
}

func (e *LocalEngine) Speak(ctx context.Context, text string, opts Options) (Audio, error) {
	lang, ok := voiceLanguage(opts.Language)
	if !ok {
		return Audio{}, &Unavailable{
			Reason: "the local voice doesn't speak " + lang,
			Code:   apierr.CodeSpeechLanguageUnsupported, Params: apierr.Params{"language": lang},
		}
	}
	if err := e.notReady(); err != nil {
		return Audio{}, err
	}
	select {
	case e.jobs <- struct{}{}:
		defer func() { <-e.jobs }()
	case <-ctx.Done():
		return Audio{}, ctx.Err()
	}
	if err := e.notReady(); err != nil {
		return Audio{}, err
	}
	if err := os.MkdirAll(e.dir, 0o700); err != nil {
		return Audio{}, err
	}
	work, err := os.MkdirTemp(e.dir, "job-")
	if err != nil {
		return Audio{}, err
	}
	defer os.RemoveAll(work)
	textPath := filepath.Join(work, "reply.txt")
	if err := os.WriteFile(textPath, []byte(text), 0o600); err != nil {
		return Audio{}, err
	}
	if err := os.Chmod(textPath, 0o600); err != nil {
		return Audio{}, err
	}
	out := filepath.Join(work, "speech.wav")
	root := e.root()
	exe, err := os.Executable()
	if err != nil {
		return Audio{}, err
	}
	argv := voiceArgs(exe, root, out, textPath, lang)
	if _, err := pinned.Run(ctx, pinned.Command{Argv: argv, Dir: work}); err != nil {
		return Audio{}, err
	}
	fi, err := os.Stat(out)
	if err != nil {
		return Audio{}, fmt.Errorf("the local voice wrote no audio")
	}
	if fi.Size() > maxAudioBytes {
		return Audio{}, fmt.Errorf("the local voice's audio is over %d bytes", maxAudioBytes)
	}
	raw, err := os.ReadFile(filepath.Clean(out))
	if err != nil {
		return Audio{}, err
	}
	if !isWAV(raw) {
		return Audio{}, fmt.Errorf("the local voice's output is not WAV audio")
	}
	return Audio{Format: "wav", Bytes: raw}, nil
}

func voiceArgs(exe, root, out, textFile, lang string) []string {
	return []string{
		exe,
		speechChildArg,
		"--runtime=" + filepath.Join(root, "bin", "sherpa-onnx-offline-tts"),
		"--lib=" + filepath.Join(root, "lib", cAPILib(runtime.GOOS+"/"+runtime.GOARCH)),
		"--supertonic-duration-predictor=" + filepath.Join(root, "duration_predictor.int8.onnx"),
		"--supertonic-text-encoder=" + filepath.Join(root, "text_encoder.int8.onnx"),
		"--supertonic-vector-estimator=" + filepath.Join(root, "vector_estimator.int8.onnx"),
		"--supertonic-vocoder=" + filepath.Join(root, "vocoder.int8.onnx"),
		"--supertonic-tts-json=" + filepath.Join(root, "tts.json"),
		"--supertonic-unicode-indexer=" + filepath.Join(root, "unicode_indexer.bin"),
		"--supertonic-voice-style=" + filepath.Join(root, "voice.bin"),
		"--lang=" + lang,
		"--num-steps=8",
		"--num-threads=2",
		"--output-filename=" + out,
		"--text-file=" + textFile,
	}
}
