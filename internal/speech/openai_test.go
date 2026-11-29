package speech

import (
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/egress"
)

func TestTheAPIEngineAsksForWavAndRefusesOtherAnswers(t *testing.T) {
	f := newFakeAPI(t)
	engine := apiEngine{client: egress.Policy{}.Client(speakTimeout), baseURL: f.URL + "/v1", model: "m", voice: "alloy", key: fakeKey}

	audio, err := engine.Speak(ctx, "hello", Options{})
	if err != nil || audio.Format != "wav" || !isWAV(audio.Bytes) {
		t.Fatalf("audio = %+v, err %v", audio, err)
	}
	if b := f.bodies[0]; b["voice"] != "alloy" || b["input"] != "hello" || b["response_format"] != "wav" || b["model"] != "m" || f.auth[0] != "Bearer "+fakeKey {
		t.Fatalf("request = %v, %q", b, f.auth[0])
	}

	f.reply = []byte(strings.Repeat("x", 100))
	if _, err := engine.Speak(ctx, "hello", Options{}); err == nil || !strings.Contains(err.Error(), "not WAV") {
		t.Fatalf("a non-WAV answer: err = %v", err)
	}
	f.reply = append([]byte("RIFF\x00\x00\x00\x00WAVE"), make([]byte, 40)...)
	if _, err := engine.Speak(ctx, "hello", Options{}); err == nil || !strings.Contains(err.Error(), "not WAV") {
		t.Fatalf("a WAV header with no chunks: err = %v", err)
	}
	f.reply = append(wav(10), make([]byte, maxAudioBytes)...)
	if _, err := engine.Speak(ctx, "hello", Options{}); err == nil || !strings.Contains(err.Error(), "over") {
		t.Fatalf("an oversized answer: err = %v", err)
	}
	f.code = http.StatusTooManyRequests
	if _, err := engine.Speak(ctx, "hello", Options{}); err == nil || !strings.Contains(err.Error(), "429 Too Many Requests") ||
		strings.Contains(err.Error(), fakeKey) {
		t.Fatalf("a refused request: err = %v", err)
	}
}

func TestTheAPIEngineSendsNoKeyHeaderWithoutAKey(t *testing.T) {
	f := newFakeAPI(t)
	engine := apiEngine{client: egress.Policy{}.Client(speakTimeout), baseURL: f.URL + "/v1", model: "m", voice: "alloy"}
	if _, err := engine.Speak(ctx, "hello", Options{}); err != nil || f.auth[0] != "" {
		t.Fatalf("err = %v, auth = %q", err, f.auth[0])
	}
}
