package loadtest

import (
	"math"
	"regexp"
	"slices"
	"time"
)

type Op struct {
	Kind    string
	Elapsed time.Duration
	Status  int
	Code    string
}

type OpStats struct {
	Count     int            `json:"count"`
	Errors    int            `json:"errors"`
	Codes     map[string]int `json:"error_codes"`
	P50US     int64          `json:"p50_us"`
	P95US     int64          `json:"p95_us"`
	P99US     int64          `json:"p99_us"`
	MaxUS     int64          `json:"max_us"`
	PerSecond float64        `json:"per_second"`
}

func Percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p/100*float64(len(sorted)))) - 1
	return sorted[min(max(rank, 0), len(sorted)-1)]
}

func Summarize(ops []Op, elapsed time.Duration) OpStats {
	stats := OpStats{Count: len(ops), Codes: map[string]int{}}
	durations := make([]time.Duration, 0, len(ops))
	for _, op := range ops {
		durations = append(durations, op.Elapsed)
		if op.Status == 0 || op.Status >= 400 {
			stats.Errors++
			stats.Codes[op.Code]++
		}
	}
	slices.Sort(durations)
	stats.P50US = Percentile(durations, 50).Microseconds()
	stats.P95US = Percentile(durations, 95).Microseconds()
	stats.P99US = Percentile(durations, 99).Microseconds()
	stats.MaxUS = Percentile(durations, 100).Microseconds()
	if elapsed > 0 {
		stats.PerSecond = math.Round(float64(len(ops))/elapsed.Seconds()*100) / 100
	}
	return stats
}

var (
	codePattern = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
	textPattern = regexp.MustCompile(`[^A-Za-z0-9 ._:+/()=-]`)
)

func CleanCode(code string) string {
	if codePattern.MatchString(code) {
		return code
	}
	return "other"
}

func CleanText(s string) string {
	s = textPattern.ReplaceAllString(s, "")
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}
