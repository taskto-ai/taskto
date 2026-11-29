package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

type apiEngine struct {
	client  *http.Client
	baseURL string
	model   string
	voice   string
	key     string
}

const maxAudioBytes = 32 << 20

func (e apiEngine) Speak(ctx context.Context, text string, opts Options) (Audio, error) {
	body, err := json.Marshal(map[string]string{"model": e.model, "voice": e.voice, "input": text, "response_format": "wav"})
	if err != nil {
		return Audio{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+"/audio/speech", bytes.NewReader(body))
	if err != nil {
		return Audio{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.key != "" {
		req.Header.Set("Authorization", "Bearer "+e.key)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return Audio{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxAudioBytes))
		return Audio{}, fmt.Errorf("the text-to-speech API answered %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAudioBytes+1))
	if err != nil {
		return Audio{}, err
	}
	if len(raw) > maxAudioBytes {
		return Audio{}, fmt.Errorf("the text-to-speech API's audio is over %d bytes", maxAudioBytes)
	}
	if !isWAV(raw) {
		return Audio{}, fmt.Errorf("the text-to-speech API's answer is not WAV audio")
	}
	return Audio{Format: "wav", Bytes: raw}, nil
}

func isWAV(b []byte) bool {
	return len(b) > 44 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WAVE" &&
		bytes.Contains(b[12:], []byte("fmt ")) && bytes.Contains(b[12:], []byte("data"))
}
