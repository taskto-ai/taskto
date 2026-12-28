package conversations

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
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

var liveKept = map[string][]string{
	"runFailure":        {"taskId", "inputs", "reason", "first"},
	"compactionFailure": {"taskId", "trigger"},
}

var retryKept = []string{"at"}

func reasonPhrase(code string) string {
	if strings.HasPrefix(code, computerFailurePrefix) {
		return code
	}
	return reasonPhrases[code]
}

func neutralizeProviderText(holder map[string]any) bool {
	was, hadText := holder[providerTextKey]
	reason, hadReason := holder[failureReasonKey]
	delete(holder, failureReasonKey)
	if !hadText {
		return hadReason
	}
	text, _ := was.(string)
	code := failureCode(text)
	if code == "" {
		delete(holder, providerTextKey)
		return true
	}
	holder[providerTextKey] = reasonPhrase(code)
	holder[failureReasonKey] = code
	return was != reasonPhrase(code) || reason != code
}

func readableProviderText(holder map[string]any) bool {
	reason, hadReason := holder[failureReasonKey]
	raw, isText := holder[providerTextKey].(string)
	if !isText {
		delete(holder, failureReasonKey)
		return hadReason
	}
	code := failureCode(raw)
	text := redactAddresses(raw)
	holder[providerTextKey] = text
	if code == "" {
		delete(holder, failureReasonKey)
		return text != raw || hadReason
	}
	holder[failureReasonKey] = code
	return text != raw || reason != code
}

func redactStrings(v any) bool {
	changed := false
	switch v := v.(type) {
	case map[string]any:
		for key, child := range v {
			if text, ok := child.(string); ok {
				if redacted := redactAddresses(text); redacted != text {
					v[key] = redacted
					changed = true
				}
				continue
			}
			changed = redactStrings(child) || changed
		}
	case []any:
		for i, child := range v {
			if text, ok := child.(string); ok {
				if redacted := redactAddresses(text); redacted != text {
					v[i] = redacted
					changed = true
				}
				continue
			}
			changed = redactStrings(child) || changed
		}
	}
	return changed
}

func ownerFailures(v any) bool {
	changed := false
	switch v := v.(type) {
	case map[string]any:
		changed = readableProviderText(v)
		if live, ok := v[liveDocKey].(map[string]any); ok {
			changed = redactLiveFailures(live) || changed
		}
		for _, child := range v {
			changed = ownerFailures(child) || changed
		}
	case []any:
		for _, child := range v {
			changed = ownerFailures(child) || changed
		}
	}
	return changed
}

func redactLiveFailures(live map[string]any) bool {
	changed := false
	for _, key := range []string{"runFailure", "compactionFailure"} {
		changed = redactStrings(live[key]) || changed
	}
	if generation, ok := live["generation"].(map[string]any); ok {
		changed = redactStrings(generation["retry"]) || changed
	}
	switch statuses := live["compactions"].(type) {
	case []any:
		for _, status := range statuses {
			changed = redactStatusRetry(status) || changed
		}
	case map[string]any:
		for _, status := range statuses {
			changed = redactStatusRetry(status) || changed
		}
	}
	return changed
}

func redactStatusRetry(status any) bool {
	if holder, ok := status.(map[string]any); ok {
		return redactStrings(holder["retry"])
	}
	return false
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

const appendProbe = "http://probe.invalid:1/"

type walker func(any) bool

func scrubAt(path []any, value any, walk walker) (any, bool, bool) {
	node := value
	for i := len(path) - 1; i >= 0; i-- {
		node = map[string]any{stepKey(path[i]): node}
	}
	root := map[string]any{"": node}
	changed := walk(root)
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

func scrubOp(op any, walk walker) (drop, changed bool) {
	parts, ok := op.([]any)
	if !ok || len(parts) < 2 {
		return false, false
	}
	if parts[0] == "r" && len(parts) == 2 {
		changed = walk(map[string]any{"": parts[1]})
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
		value, kept, changed := scrubAt(path, parts[2], walk)
		if !kept {
			return true, false
		}
		parts[2] = value
		return false, changed
	case "p":
		if len(parts) != 5 {
			return false, false
		}
		value, kept, changed := scrubAt(path, parts[4], walk)
		if !kept {
			return true, false
		}
		parts[4] = value
		return false, changed
	case "a":
		probe, kept, _ := scrubAt(path, appendProbe, walk)
		return !kept || probe != appendProbe, false
	}
	return false, false
}
