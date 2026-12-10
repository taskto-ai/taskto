package conversations

import "regexp"

const providerTextKey = "errorMessage"

var failureRules = []struct {
	phrase  string
	pattern *regexp.Regexp
}{
	{"context length", regexp.MustCompile(`(?i)context (length|window)|too (long|large)|maximum (context|prompt)|token limit|prompt is too`)},
	{"rate limit", regexp.MustCompile(`(?i)rate.?limit|too many requests|quota|usage limit|\b429\b|insufficient (funds|credit)|billing`)},
	{"unauthorized", regexp.MustCompile(`(?i)unauthori[sz]ed|authenticat|invalid[^.]*(api )?key|sign.?in|log.?in|\b40[13]\b|token (has )?expired`)},
	{"unavailable", regexp.MustCompile(`(?i)overloaded|unavailable|time.?d? ?out|\b50[0234]\b|econn|enotfound|fetch failed|socket|network`)},
}

func neutralFailure(text string) string {
	for _, rule := range failureRules {
		if rule.pattern.MatchString(text) {
			return rule.phrase
		}
	}
	return ""
}

func neutralizeProviderText(holder map[string]any) bool {
	text, ok := holder[providerTextKey].(string)
	if !ok {
		return false
	}
	phrase := neutralFailure(text)
	if phrase == "" {
		delete(holder, providerTextKey)
		return true
	}
	holder[providerTextKey] = phrase
	return phrase != text
}

func neutralizeProviderTextOp(op any) (drop, changed bool) {
	parts, ok := op.([]any)
	if !ok || len(parts) < 2 {
		return false, false
	}
	path, ok := parts[1].([]any)
	if !ok || len(path) == 0 || path[len(path)-1] != providerTextKey {
		return false, false
	}
	if parts[0] == "s" && len(parts) == 3 {
		if text, isText := parts[2].(string); isText {
			phrase := neutralFailure(text)
			if phrase == "" {
				return true, false
			}
			parts[2] = phrase
			return false, phrase != text
		}
	}
	return true, false
}
