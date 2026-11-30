//go:build (darwin || linux) && !nospeechlib

package speech

import (
	"testing"
	"unsafe"
)

func TestTheSherpaConfigMatchesThePinnedLibrary(t *testing.T) {
	if unsafe.Sizeof(offlineTtsConfig{}) != 456 || unsafe.Sizeof(generationConfig{}) != 104 || unsafe.Sizeof(generatedAudio{}) != 16 {
		t.Fatalf("config %d, generation %d, audio %d", unsafe.Sizeof(offlineTtsConfig{}), unsafe.Sizeof(generationConfig{}), unsafe.Sizeof(generatedAudio{}))
	}
	var cfg offlineTtsConfig
	if unsafe.Offsetof(cfg.model.numThreads) != 56 || unsafe.Offsetof(cfg.model.provider) != 64 || unsafe.Offsetof(cfg.model.supertonic) != 368 {
		t.Fatalf("model fields shifted: threads %d provider %d supertonic %d", unsafe.Offsetof(cfg.model.numThreads), unsafe.Offsetof(cfg.model.provider), unsafe.Offsetof(cfg.model.supertonic))
	}
	if unsafe.Offsetof(cfg.model.supertonic.voiceStyle) != 48 || unsafe.Offsetof(cfg.ruleFsts) != 424 || unsafe.Offsetof(cfg.silenceScale) != 448 {
		t.Fatalf("voice %d rules %d silence %d", unsafe.Offsetof(cfg.model.supertonic.voiceStyle), unsafe.Offsetof(cfg.ruleFsts), unsafe.Offsetof(cfg.silenceScale))
	}
	var gen generationConfig
	if unsafe.Offsetof(gen.speed) != 4 || unsafe.Offsetof(gen.referenceAudio) != 16 || unsafe.Offsetof(gen.numSteps) != 40 || unsafe.Offsetof(gen.extra) != 48 || unsafe.Offsetof(gen.tokensNumSentences) != 96 {
		t.Fatalf("generation fields shifted: speed %d audio %d steps %d extra %d sentences %d", unsafe.Offsetof(gen.speed), unsafe.Offsetof(gen.referenceAudio), unsafe.Offsetof(gen.numSteps), unsafe.Offsetof(gen.extra), unsafe.Offsetof(gen.tokensNumSentences))
	}
}
