package speech

import (
	"bytes"
	"context"
	"encoding/binary"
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
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return false
	}
	end := uint64(binary.LittleEndian.Uint32(b[4:8])) + 8
	if end < 12 || end > uint64(len(b)) {
		return false
	}
	rest := b[12:end]
	var haveFormat, haveData bool
	for len(rest) > 0 {
		if len(rest) < 8 {
			return false
		}
		id, size := string(rest[0:4]), uint64(binary.LittleEndian.Uint32(rest[4:8]))
		rest = rest[8:]
		if size > uint64(len(rest)) {
			return false
		}
		switch id {
		case "fmt ":
			if haveFormat || !validFormat(rest[:size]) {
				return false
			}
			haveFormat = true
		case "data":
			if !haveFormat || size == 0 {
				return false
			}
			haveData = true
		}
		rest = rest[min(size+size&1, uint64(len(rest))):]
	}
	return haveData
}

func validFormat(c []byte) bool {
	return len(c) >= 16 && binary.LittleEndian.Uint16(c[0:2]) != 0 &&
		binary.LittleEndian.Uint16(c[2:4]) != 0 && binary.LittleEndian.Uint32(c[4:8]) != 0
}
