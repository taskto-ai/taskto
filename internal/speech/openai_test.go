package speech

import (
	"encoding/binary"
	"math"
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

func riff(chunks ...[]byte) []byte {
	var body []byte
	for _, c := range chunks {
		body = append(body, c...)
	}
	out := append([]byte("RIFF\x00\x00\x00\x00WAVE"), body...)
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(out[8:])&math.MaxUint32))
	return out
}

func chunk(id string, size uint32, body []byte) []byte {
	out := append([]byte(id), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(out[4:8], size)
	return append(out, body...)
}

func format() []byte {
	b := make([]byte, 16)
	binary.LittleEndian.PutUint16(b[0:2], 1)
	binary.LittleEndian.PutUint16(b[2:4], 1)
	binary.LittleEndian.PutUint32(b[4:8], 22050)
	return b
}

func TestOnlyWellFormedRIFFChunksAreWAV(t *testing.T) {
	good := riff(chunk("fmt ", 16, format()), chunk("data", 4, make([]byte, 4)))
	if !isWAV(good) || !isWAV(wav(10)) {
		t.Fatal("a well-formed WAV was refused")
	}
	if odd := riff(chunk("fmt ", 16, format()), chunk("LIST", 1, []byte{1, 0}), chunk("data", 4, make([]byte, 4))); !isWAV(odd) {
		t.Fatal("a WAV with an odd-sized chunk and its pad byte was refused")
	}

	magic := make([]byte, 60)
	copy(magic[0:], "RIFF")
	copy(magic[8:], "WAVE")
	copy(magic[12:], "fmt ")
	copy(magic[40:], "data")

	truncated := good[:len(good)-1]
	shortData := riff(chunk("fmt ", 16, format()), chunk("data", 400, make([]byte, 4)))
	cases := map[string][]byte{
		"only the magic and the chunk names": magic,
		"a truncated file":                   truncated,
		"a data chunk longer than the file":  shortData,
		"a RIFF size past the file":          append(append([]byte{}, good[:4]...), append([]byte{0xff, 0xff, 0xff, 0x7f}, good[8:]...)...),
		"data before fmt":                    riff(chunk("data", 4, make([]byte, 4)), chunk("fmt ", 16, format())),
		"no data":                            riff(chunk("fmt ", 16, format())),
		"no fmt":                             riff(chunk("data", 4, make([]byte, 4))),
		"an empty data chunk":                riff(chunk("fmt ", 16, format()), chunk("data", 0, nil)),
		"a short fmt":                        riff(chunk("fmt ", 8, make([]byte, 8)), chunk("data", 4, make([]byte, 4))),
		"a zero sample rate":                 riff(chunk("fmt ", 16, make([]byte, 16)), chunk("data", 4, make([]byte, 4))),
		"a half chunk header at the end":     riff(chunk("fmt ", 16, format()), chunk("data", 4, make([]byte, 4)), []byte("LIS")),
		"an odd chunk without its pad byte":  riff(chunk("fmt ", 16, format()), chunk("data", 4, make([]byte, 4)), chunk("LIST", 1, []byte{1})),
		"two fmt chunks":                     riff(chunk("fmt ", 16, format()), chunk("fmt ", 16, format()), chunk("data", 4, make([]byte, 4))),
	}
	for name, b := range cases {
		if isWAV(b) {
			t.Errorf("%s was accepted as WAV", name)
		}
	}
}
