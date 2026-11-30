//go:build (darwin || linux) && !nospeechlib

package speech

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego"
)

type vitsConfig struct {
	model, lexicon, tokens, dataDir      unsafe.Pointer
	noiseScale, noiseScaleW, lengthScale float32
	_                                    int32
	dictDir                              unsafe.Pointer
}

type matchaConfig struct {
	acoustic, vocoder, lexicon, tokens, dataDir unsafe.Pointer
	noiseScale, lengthScale                     float32
	dictDir                                     unsafe.Pointer
}

type kokoroConfig struct {
	model, voices, tokens, dataDir unsafe.Pointer
	lengthScale                    float32
	_                              int32
	dictDir, lexicon, lang         unsafe.Pointer
}

type kittenConfig struct {
	model, voices, tokens, dataDir unsafe.Pointer
	lengthScale                    float32
	_                              int32
	lexicon                        unsafe.Pointer
}

type zipvoiceConfig struct {
	tokens, encoder, decoder, vocoder, dataDir, lexicon unsafe.Pointer
	featScale, tShift, targetRMS, guidanceScale         float32
}

type pocketConfig struct {
	lmFlow, lmMain, encoder, decoder, textConditioner, vocabJSON, tokenScores unsafe.Pointer
	cache                                                                     int32
	_                                                                         int32
}

type supertonicConfig struct {
	durationPredictor, textEncoder, vectorEstimator, vocoder, ttsJSON, unicodeIndexer, voiceStyle unsafe.Pointer
}

type modelConfig struct {
	vits       vitsConfig
	numThreads int32
	debug      int32
	provider   unsafe.Pointer
	matcha     matchaConfig
	kokoro     kokoroConfig
	kitten     kittenConfig
	zipvoice   zipvoiceConfig
	pocket     pocketConfig
	supertonic supertonicConfig
}

type offlineTtsConfig struct {
	model           modelConfig
	ruleFsts        unsafe.Pointer
	maxNumSentences int32
	_               int32
	ruleFars        unsafe.Pointer
	silenceScale    float32
	_               int32
}

type generationConfig struct {
	silenceScale          float32
	speed                 float32
	sid                   int32
	_                     int32
	referenceAudio        unsafe.Pointer
	referenceAudioLen     int32
	referenceSampleRate   int32
	referenceText         unsafe.Pointer
	numSteps              int32
	_                     int32
	extra                 unsafe.Pointer
	phonemeCodepoints     unsafe.Pointer
	phonemeCodepointsLens unsafe.Pointer
	phonemeNumSentences   int32
	_                     int32
	tokens                unsafe.Pointer
	tokensLens            unsafe.Pointer
	tokensNumSentences    int32
	_                     int32
}

type generatedAudio struct {
	samples    unsafe.Pointer
	n          int32
	sampleRate int32
}

func speakLibrary(opts childOpts, text string) (handled bool, code int) {
	defer func() {
		if recover() != nil {
			handled, code = true, 1
		}
	}()
	onnx := filepath.Join(filepath.Dir(opts.lib), onnxLib())
	if _, err := purego.Dlopen(onnx, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		return false, 0
	}
	handle, err := purego.Dlopen(opts.lib, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return false, 0
	}
	var (
		create       func(config unsafe.Pointer) unsafe.Pointer
		destroy      func(tts uintptr)
		generate     func(tts uintptr, text string, config unsafe.Pointer, callback uintptr, arg uintptr) unsafe.Pointer
		destroyAudio func(audio uintptr)
		writeWave    func(samples unsafe.Pointer, n int32, rate int32, filename string) int32
	)
	purego.RegisterLibFunc(&create, handle, "SherpaOnnxCreateOfflineTts")
	purego.RegisterLibFunc(&destroy, handle, "SherpaOnnxDestroyOfflineTts")
	purego.RegisterLibFunc(&generate, handle, "SherpaOnnxOfflineTtsGenerateWithConfig")
	purego.RegisterLibFunc(&destroyAudio, handle, "SherpaOnnxDestroyOfflineTtsGeneratedAudio")
	purego.RegisterLibFunc(&writeWave, handle, "SherpaOnnxWriteWave")

	var pin runtime.Pinner
	defer pin.Unpin()
	cfg := offlineTtsConfig{}
	cfg.model.numThreads = opts.numThreads
	cfg.model.provider = pinString(&pin, "cpu")
	cfg.model.supertonic.durationPredictor = pinString(&pin, opts.duration)
	cfg.model.supertonic.textEncoder = pinString(&pin, opts.textEnc)
	cfg.model.supertonic.vectorEstimator = pinString(&pin, opts.vector)
	cfg.model.supertonic.vocoder = pinString(&pin, opts.vocoder)
	cfg.model.supertonic.ttsJSON = pinString(&pin, opts.ttsJSON)
	cfg.model.supertonic.unicodeIndexer = pinString(&pin, opts.indexer)
	cfg.model.supertonic.voiceStyle = pinString(&pin, opts.voice)
	tts := create(unsafe.Pointer(&cfg))
	if tts == nil {
		return true, 1
	}
	defer destroy(uintptr(tts))

	extra, err := json.Marshal(map[string]string{"lang": opts.lang})
	if err != nil {
		return true, 1
	}
	gen := generationConfig{speed: 1, numSteps: opts.numSteps, extra: pinString(&pin, string(extra))}
	audio := generate(uintptr(tts), text, unsafe.Pointer(&gen), 0, 0)
	if audio == nil {
		return true, 1
	}
	defer destroyAudio(uintptr(audio))
	got := (*generatedAudio)(audio)
	if got.n <= 0 || writeWave(got.samples, got.n, got.sampleRate, opts.out) != 1 {
		return true, 1
	}
	return true, 0
}

func pinString(pin *runtime.Pinner, s string) unsafe.Pointer {
	b := append([]byte(s), 0)
	pin.Pin(&b[0])
	return unsafe.Pointer(&b[0])
}

func onnxLib() string {
	if strings.HasSuffix(cAPILib(runtime.GOOS+"/"+runtime.GOARCH), ".dylib") {
		return "libonnxruntime.dylib"
	}
	return "libonnxruntime.so"
}
