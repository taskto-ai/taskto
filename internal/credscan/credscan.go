package credscan

import (
	"regexp"
	"strings"
)

var (
	provider = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:` +
		`sk[-_][a-z0-9_-]{20,}|rk_(?:live|test)_[a-z0-9]{16,}|gh[pousr]_[a-z0-9]{30,}|github_pat_[a-z0-9_]{30,}|` +
		`glpat-[a-z0-9_-]{20,}|xox[baprs]-[a-z0-9-]{20,}|xai-[a-z0-9]{20,}|AIza[\w-]{30,}|npm_[a-z0-9]{30,}|` +
		`hf_[a-z0-9]{30,}|ya29\.[\w.-]{30,}|op_service_account_[a-z0-9_-]{20,}|ops_[a-z0-9_+/=-]{16,}|ttp_[a-z0-9_-]{20,})`)
	privateKey = regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----`)
	jwt        = regexp.MustCompile(`eyJ[\w-]{10,}\.eyJ[\w-]{10,}\.[\w-]{10,}`)
	bearer     = regexp.MustCompile(`(?i)\bbearer\s+([a-z0-9._~+/=-]{20,})`)
	basic      = regexp.MustCompile(`(?i)\bbasic\s+([a-z0-9+/]{16,}={0,2})`)
	awsID      = regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`)
	awsSecret  = regexp.MustCompile(`(?i)aws[-_]?secret[-_]?access[-_]?key["']?\s*[:=]\s*["']?[A-Za-z0-9/+=]{40}\b`)
	base64Run  = regexp.MustCompile(`[A-Za-z0-9/+]{40}`)
	labeled    = regexp.MustCompile(`(?i)[a-z0-9_.-]*(?:api[-_]?key|secret|token|password|passwd|private[-_]?key|access[-_]?key)[a-z0-9_.-]*["']?\s*[:=]\s*["']?([^\s"']{20,})`)
)

func Likely(text string) bool {
	switch {
	case privateKey.MatchString(text), jwt.MatchString(text), awsSecret.MatchString(text):
		return true
	case providerKey(text), bearerToken(text), labeledSecret(text), awsPair(text):
		return true
	}
	return false
}

func providerKey(text string) bool {
	for _, m := range provider.FindAllString(text, -1) {
		if hasDigit(m) {
			return true
		}
	}
	return false
}

func bearerToken(text string) bool {
	for _, m := range bearer.FindAllStringSubmatch(text, -1) {
		if hasDigit(m[1]) && hasLetter(m[1]) {
			return true
		}
	}
	for _, m := range basic.FindAllStringSubmatch(text, -1) {
		if hasDigit(m[1]) && hasLetter(m[1]) {
			return true
		}
	}
	return false
}

func labeledSecret(text string) bool {
	for _, m := range labeled.FindAllStringSubmatch(text, -1) {
		if mixed(m[1]) && !reference(m[1]) {
			return true
		}
	}
	return false
}

func awsPair(text string) bool {
	if !awsID.MatchString(text) {
		return false
	}
	for _, run := range base64Run.FindAllString(text, -1) {
		if mixed(run) {
			return true
		}
	}
	return false
}

func reference(value string) bool {
	return strings.ContainsAny(value[:1], "$<{%(") || strings.HasPrefix(strings.ToLower(value), "http")
}

func mixed(value string) bool {
	var lower, upper, digit bool
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= 'A' && r <= 'Z':
			upper = true
		case r >= '0' && r <= '9':
			digit = true
		}
	}
	return lower && upper && digit
}

func hasDigit(value string) bool {
	return strings.ContainsAny(value, "0123456789")
}

func hasLetter(value string) bool {
	return strings.IndexFunc(value, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }) >= 0
}
