package conversations

import (
	"fmt"
	"regexp"
	"slices"
)

const (
	providerTextKey  = "errorMessage"
	failureReasonKey = "failureReason"
	liveDocKey       = "pi.live"
)

var reasonPhrases = map[string]string{
	"too_long":    "context length",
	"limit":       "rate limit",
	"sign_in":     "unauthorized",
	"unavailable": "unavailable",
}

var failureRules = []struct {
	phrase  string
	pattern *regexp.Regexp
}{
	{"context length", regexp.MustCompile(`(?i)context (length|window)|too (long|large)|maximum (context|prompt)|token limit|prompt is too`)},
	{"rate limit", regexp.MustCompile(`(?i)rate.?limit|too many requests|quota|usage limit|\b429\b|insufficient (funds|credit)|billing`)},
	{"unauthorized", regexp.MustCompile(`(?i)unauthori[sz]ed|authenticat|invalid[^.]*(api )?key|sign.?in|log.?in|\b40[13]\b|token (has )?expired`)},
	{"unavailable", regexp.MustCompile(`(?i)overloaded|unavailable|time.?d? ?out|\b50[0234]\b|econn|enotfound|fetch failed|socket|network`)},
}

var liveKept = map[string][]string{
	"runFailure":        {"taskId", "inputs", "reason", "first"},
	"compactionFailure": {"taskId", "trigger"},
}

var retryKept = []string{"at"}

func neutralFailure(text string) string {
	for _, rule := range failureRules {
		if rule.pattern.MatchString(text) {
			return rule.phrase
		}
	}
	return ""
}

func neutralizeProviderText(holder map[string]any) bool {
	changed := false
	code, _ := holder[failureReasonKey].(string)
	phrase, coded := reasonPhrases[code]
	if _, present := holder[failureReasonKey]; present && !coded {
		delete(holder, failureReasonKey)
		changed = true
	}
	raw, present := holder[providerTextKey]
	if !present {
		return changed
	}
	text, isText := raw.(string)
	if !isText {
		delete(holder, providerTextKey)
		return true
	}
	if !coded {
		phrase = neutralFailure(text)
	}
	if phrase == "" {
		delete(holder, providerTextKey)
		return true
	}
	holder[providerTextKey] = phrase
	return changed || phrase != text
}

func keepOnly(holder map[string]any, kept []string) bool {
	changed := false
	for key := range holder {
		if !slices.Contains(kept, key) {
			delete(holder, key)
			changed = true
		}
	}
	return changed
}

func scrubLiveFailures(live map[string]any) bool {
	changed := false
	for key, kept := range liveKept {
		if section, ok := live[key].(map[string]any); ok {
			changed = keepOnly(section, kept) || changed
			if reason, ok := section["reason"].(string); ok && !closedReason.MatchString(reason) {
				delete(section, "reason")
				changed = true
			}
		}
	}
	if generation, ok := live["generation"].(map[string]any); ok {
		changed = scrubRetry(generation) || changed
	}
	switch statuses := live["compactions"].(type) {
	case []any:
		for _, status := range statuses {
			changed = scrubStatus(status) || changed
		}
	case map[string]any:
		for _, status := range statuses {
			changed = scrubStatus(status) || changed
		}
	}
	return changed
}

func scrubStatus(status any) bool {
	if holder, ok := status.(map[string]any); ok {
		return scrubRetry(holder)
	}
	return false
}

var closedReason = regexp.MustCompile(`^[a-z][a-z_]{0,39}$`)

func scrubRetry(holder map[string]any) bool {
	if retry, ok := holder["retry"].(map[string]any); ok {
		return keepOnly(retry, retryKept)
	}
	return false
}

func stepKey(step any) string {
	return fmt.Sprint(step)
}

func scrubAt(path []any, value any) (any, bool, bool) {
	node := value
	for i := len(path) - 1; i >= 0; i-- {
		node = map[string]any{stepKey(path[i]): node}
	}
	root := map[string]any{"": node}
	changed := scrub(root, nil)
	cur := root[""]
	for _, step := range path {
		holder, ok := cur.(map[string]any)
		if !ok {
			return nil, false, changed
		}
		if cur, ok = holder[stepKey(step)]; !ok {
			return nil, false, changed
		}
	}
	return cur, true, changed
}

func scrubOp(op any) (drop, changed bool) {
	parts, ok := op.([]any)
	if !ok || len(parts) < 2 {
		return false, false
	}
	if parts[0] == "r" && len(parts) == 2 {
		changed = scrub(map[string]any{"": parts[1]}, nil)
		return false, changed
	}
	path, ok := parts[1].([]any)
	if !ok || len(path) == 0 && parts[0] != "p" {
		return false, false
	}
	switch parts[0] {
	case "s":
		if len(parts) != 3 {
			return false, false
		}
		value, kept, changed := scrubAt(path, parts[2])
		if !kept {
			return true, false
		}
		parts[2] = value
		return false, changed
	case "p":
		if len(parts) != 5 {
			return false, false
		}
		value, kept, changed := scrubAt(path, parts[4])
		if !kept {
			return true, false
		}
		parts[4] = value
		return false, changed
	case "a":
		_, kept, _ := scrubAt(path, "")
		return !kept, false
	}
	return false, false
}
