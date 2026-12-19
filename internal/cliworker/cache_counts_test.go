package cliworker

import (
	"testing"

	"taskto.ai/taskto/internal/usage"
)

func TestEachCLIsCacheReadCountsAreClassifiedAsInsideItsInputOrApart(t *testing.T) {
	inside := map[CLI]bool{Codex: true, Antigravity: true}
	for _, c := range Binaries {
		if got := usage.CacheReadInInput(usage.SourceCLI, string(c)); got != inside[c] {
			t.Errorf("%s: the price estimate treats its cache reads as inside its input = %v, want %v", c, got, inside[c])
		}
	}
}

func TestAntigravityNeverReportsMoreCacheReadsThanInput(t *testing.T) {
	r := agyResult{Usage: &struct {
		Input     *int64 `json:"input_tokens"`
		Output    *int64 `json:"output_tokens"`
		Thinking  *int64 `json:"thinking_tokens"`
		CacheRead *int64 `json:"cache_read_tokens"`
		Total     *int64 `json:"total_tokens"`
	}{Input: Count(10), Output: Count(5), Thinking: Count(0), CacheRead: Count(11), Total: Count(15)}}
	if _, err := r.tokens(); err == nil {
		t.Fatal("cache reads above the input were accepted, so the input would not include them")
	}
}
