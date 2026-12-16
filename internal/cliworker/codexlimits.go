package cliworker

import (
	"bufio"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

func openRollout(codexHome, thread string) *os.File {
	if thread == "" || !sessionPattern.MatchString(thread) {
		return nil
	}
	root, err := os.OpenRoot(filepath.Join(codexHome, "sessions"))
	if err != nil {
		return nil
	}
	defer root.Close()
	matches, _ := fs.Glob(root.FS(), "*/*/*/rollout-*-"+thread+".jsonl")
	if len(matches) == 0 {
		return nil
	}
	f, err := root.Open(matches[len(matches)-1])
	if err != nil {
		return nil
	}
	return f
}

func codexLastCall(codexHome, thread string) *Tokens {
	f := openRollout(codexHome, thread)
	if f == nil {
		return nil
	}
	defer f.Close()
	return lastCallOf(f)
}

func lastCallOf(r io.Reader) *Tokens {
	var last *Tokens
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var line struct {
			Payload struct {
				Type string `json:"type"`
				Info *struct {
					Last *codexUsage `json:"last_token_usage"`
				} `json:"info"`
			} `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil || line.Payload.Type != "token_count" || line.Payload.Info == nil || line.Payload.Info.Last == nil {
			continue
		}
		u := line.Payload.Info.Last
		if call := callTokens(u.Input, u.CacheRead, u.CacheWrite); call != nil {
			last = call
		}
	}
	if sc.Err() != nil {
		return nil
	}
	return last
}

func codexLimitsAfter(codexHome, thread string, after int64) []Limit {
	f := openRollout(codexHome, thread)
	if f == nil {
		return nil
	}
	defer f.Close()
	if _, err := f.Seek(after, io.SeekStart); err != nil {
		return nil
	}
	type window struct {
		UsedPercent   *float64 `json:"used_percent"`
		WindowMinutes int      `json:"window_minutes"`
		ResetsAt      *int64   `json:"resets_at"`
	}
	var last []Limit
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var line struct {
			Type    string `json:"type"`
			Payload struct {
				Type       string `json:"type"`
				RateLimits *struct {
					Plan      string  `json:"plan_type"`
					Primary   *window `json:"primary"`
					Secondary *window `json:"secondary"`
				} `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil || line.Payload.Type != "token_count" || line.Payload.RateLimits == nil {
			continue
		}
		plan := line.Payload.RateLimits.Plan
		switch plan {
		case "free", "plus", "pro", "team", "business", "enterprise", "edu", "go":
		default:
			plan = ""
		}
		var limits []Limit
		for _, w := range []struct {
			name string
			w    *window
		}{{"primary", line.Payload.RateLimits.Primary}, {"secondary", line.Payload.RateLimits.Secondary}} {
			if w.w == nil || w.w.UsedPercent == nil {
				continue
			}
			limits = append(limits, Limit{
				Window: w.name, Plan: plan, UsedPercent: w.w.UsedPercent, WindowMinutes: w.w.WindowMinutes, ResetsAt: unixTime(w.w.ResetsAt),
			})
		}
		if len(limits) > 0 {
			last = limits
		}
	}
	if sc.Err() != nil {
		return nil
	}
	return last
}
