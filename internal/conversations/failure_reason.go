package conversations

import (
	"net/netip"
	"regexp"
	"strings"
)

const redactedAddress = "[redacted]"

var failureWords = []struct {
	code    string
	pattern *regexp.Regexp
}{
	{"too_long", regexp.MustCompile(`(?i)context (length|window)|too (long|large)|maximum (context|prompt)|token limit|prompt is too`)},
	{"limit", regexp.MustCompile(`(?i)rate.?limit|too many requests|quota|usage limit|insufficient (funds|credit)|billing`)},
	{"sign_in", regexp.MustCompile(`(?i)unauthori[sz]ed|authenticat|invalid[^.]*(api )?key|sign.?in|log.?in|token (has )?expired`)},
	{"unavailable", regexp.MustCompile(`(?i)overloaded|unavailable|time.?d? ?out|econn|enotfound|fetch failed|socket|network`)},
}

var statusCodes = map[string]string{
	"401": "sign_in",
	"403": "sign_in",
	"402": "limit",
	"429": "limit",
	"413": "too_long",
	"408": "unavailable",
	"500": "unavailable",
	"502": "unavailable",
	"503": "unavailable",
	"504": "unavailable",
}

var statusLabels = map[string]bool{
	"status": true, "code": true, "http": true,
	"http_status": true, "http-status": true, "status_code": true, "status-code": true,
}

const (
	spaces  = `\t\n\r\f `
	runChar = `(?:[^` + spaces + `"'<>]|'[^` + spaces + `"'<>,;:.)\]}])`
)

var (
	leadingStatus = regexp.MustCompile(`(?i)^[` + spaces + `]*(?:[^\n(:]{0,40}\()?([1-5]\d\d)\)?(?::|[` + spaces + `]|$)`)
	labeledStatus = regexp.MustCompile(`(?i)(?:^|[^\w.-])(?:http[_` + spaces + `-]?status|status[_` + spaces + `-]?code|status|http|code)[` + spaces + `]*[:=]?[` + spaces + `]*([1-5]\d\d)(?:$|[^\w])`)
	measured      = regexp.MustCompile(`(?i)^[` + spaces + `]*(?:bytes?|bits?|[kmgt]i?b|ms|milliseconds?|seconds?|secs?|minutes?|hours?|items?|rows?|lines?|chars?|characters?|files?|records?)\b`)
	absolutePath  = regexp.MustCompile(`(^|[^\w.:-])/` + runChar + `+`)
)

const computerFailurePrefix = "computer_model_"

var computerFailure = regexp.MustCompile(`\b` + computerFailurePrefix + `(offline|paused|unsafe|off|busy|refused|missing|unsupported|program|key|slow|too_large|cut|failed)\b`)

func FailureCode(raw string) string { return failureCode(raw) }

func failureCode(raw string) string {
	if code := computerFailure.FindString(raw); code != "" {
		return code
	}
	text := classifiable(raw)
	if code := statusCodes[statusOf(text)]; code != "" {
		return code
	}
	for _, rule := range failureWords {
		if rule.pattern.MatchString(text) {
			return rule.code
		}
	}
	return ""
}

func classifiable(raw string) string {
	return absolutePath.ReplaceAllString(redact(raw, true), "$1 ")
}

func decides(status string) bool {
	return strings.HasPrefix(status, "4") || strings.HasPrefix(status, "5")
}

func statusOf(text string) string {
	if found := leadingStatus.FindStringSubmatchIndex(text); found != nil &&
		!measured.MatchString(text[found[1]:]) && decides(text[found[2]:found[3]]) {
		return text[found[2]:found[3]]
	}
	for rest := text; ; {
		found := labeledStatus.FindStringSubmatchIndex(rest)
		if found == nil {
			return ""
		}
		if status := rest[found[2]:found[3]]; decides(status) {
			return status
		}
		rest = rest[found[3]:]
	}
}

var (
	urlAddress       = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://` + runChar + `+`)
	relativeURL      = regexp.MustCompile(`(^|[^\w:/.-])//[^` + spaces + `"'<>/]` + runChar + `*`)
	bracketedAddress = regexp.MustCompile(`(?i)\[[0-9a-f:.]*:[0-9a-f:.]*(?:%[\w.~-]+)?\](?::\d{1,5})?`)
	ipv4Address      = regexp.MustCompile(`(?i)(^|[^\w.])((?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?)(\w*)`)
	ipv6Address      = regexp.MustCompile(`(?i)(^|[^\w:.])([0-9a-f:.]*:[0-9a-f:.]*(?:%[\w.~-]+)?)([\w:]*)`)
	hostPort         = regexp.MustCompile(`(?i)(^|[^\w.-])([a-z0-9_-]+(?:\.[a-z0-9_-]+)*:\d{1,5})(\w*)`)
	dottedHost       = regexp.MustCompile(`(?i)(^|[^\w.-])((?:[a-z0-9_-]+\.)+[a-z]{2,})([\w-]*)`)
	localhostName    = regexp.MustCompile(`(?i)(^|[^\w.-])(localhost)([\w-]*)`)
	lookupHost       = regexp.MustCompile(`(?i)\b((?:ENOTFOUND|EAI_[A-Z]+)[` + spaces + `]+)([a-z0-9_-]+(?:\.[a-z0-9_-]+)*\.?)([\w-]*)`)
	lookupName       = regexp.MustCompile(`(?i)\b(lookup[` + spaces + `]+)([a-z0-9_-]+(?:\.[a-z0-9_-]+)*\.?)([` + spaces + `]+on[` + spaces + `]|:[` + spaces + `]*(?:no such host|server misbehaving|temporary failure|name or service|i/o timeout))`)
	networkLead      = regexp.MustCompile(`(?i)\b(?:dial|tcp[46]?|udp[46]?|connect(?:ing|ed)?|to|at|on|from|via|host|econn\w+|proxy|endpoint|server|address)[` + spaces + `]+$`)
	portFollow       = regexp.MustCompile(`^:(?:[` + spaces + `]|$)`)
)

func redactAddresses(text string) string {
	return redact(text, false)
}

func redact(text string, keepLabels bool) string {
	text = urlAddress.ReplaceAllString(text, redactedAddress)
	text = relativeURL.ReplaceAllString(text, "${1}"+redactedAddress)
	text = bracketedAddress.ReplaceAllString(text, redactedAddress)
	text = rewrite(text, ipv4Address, func(core string) string { return redactedAddress })
	text = rewrite(text, ipv6Address, redactIPv6)
	text = redactHostPorts(text, keepLabels)
	text = rewrite(text, dottedHost, func(core string) string { return redactedAddress })
	text = rewrite(text, localhostName, func(core string) string { return redactedAddress })
	text = lookupName.ReplaceAllString(text, "${1}"+redactedAddress+"${3}")
	return lookupHost.ReplaceAllStringFunc(text, func(match string) string {
		found := lookupHost.FindStringSubmatch(match)
		if found[3] != "" {
			return match
		}
		return found[1] + redactedAddress
	})
}

func redactHostPorts(text string, keepLabels bool) string {
	var out strings.Builder
	last := 0
	for _, at := range hostPort.FindAllStringSubmatchIndex(text, -1) {
		if at[7] > at[6] {
			continue
		}
		core := text[at[4]:at[5]]
		replacement := redactedAddress
		if keepLabels && keepsLabel(text, at[4], at[5]) || !redactsHostPort(core) {
			replacement = core
		}
		out.WriteString(text[last:at[4]])
		out.WriteString(replacement)
		last = at[5]
	}
	out.WriteString(text[last:])
	return out.String()
}

func keepsLabel(text string, from, to int) bool {
	name := strings.ToLower(text[from : strings.LastIndex(text[from:to], ":")+from])
	return statusLabels[name] && !networkLead.MatchString(text[:from]) && !portFollow.MatchString(text[to:])
}

func rewrite(text string, pattern *regexp.Regexp, replace func(core string) string) string {
	return pattern.ReplaceAllStringFunc(text, func(match string) string {
		found := pattern.FindStringSubmatch(match)
		if found[3] != "" {
			return match
		}
		return found[1] + replace(found[2])
	})
}

func redactIPv6(core string) string {
	address := strings.TrimRight(core, ".")
	if parsed, err := netip.ParseAddr(address); err != nil || !parsed.Is6() {
		return core
	}
	return redactedAddress + core[len(address):]
}

func redactsHostPort(core string) bool {
	name := core[:strings.LastIndex(core, ":")]
	return strings.IndexFunc(name, func(r rune) bool { return r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }) >= 0
}
