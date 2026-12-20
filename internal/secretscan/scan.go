package secretscan

import (
	"bytes"
	"cmp"
	"regexp"
	"slices"
)

type Mode string

const (
	Off   Mode = "off"
	Warn  Mode = "warn"
	Block Mode = "block"
)

func ParseMode(s string) (Mode, bool) {
	switch m := Mode(s); m {
	case Off, Warn, Block:
		return m, true
	}
	return Off, false
}

type Kind string

const (
	KindPrivateKey    Kind = "private_key"
	KindAWSAccessKey  Kind = "aws_access_key"
	KindGitHubToken   Kind = "github_token"
	KindGitLabToken   Kind = "gitlab_token"
	KindSlackToken    Kind = "slack_token"
	KindStripeKey     Kind = "stripe_key"
	KindGoogleAPIKey  Kind = "google_api_key"
	KindAIProviderKey Kind = "ai_provider_key"
	KindNPMToken      Kind = "npm_token"
	KindSendGridKey   Kind = "sendgrid_key"
)

type Finding struct {
	Kind Kind `json:"kind"`
	Line int  `json:"line"`
}

const MaxFindings = 20

type rule struct {
	kind    Kind
	needles []string
	re      *regexp.Regexp
	valid   func(match []byte) bool
}

var rules = []rule{
	{
		kind:    KindPrivateKey,
		needles: []string{"PRIVATE KEY"},
		re:      regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----[ \t]*\r?\n(?:[A-Za-z0-9-]+: [^\n]*\n)*[ \t\r\n]*[A-Za-z0-9+/]{40,}`),
	},
	{
		kind:    KindAWSAccessKey,
		needles: []string{"AKIA", "ASIA"},
		re:      regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
		valid:   func(m []byte) bool { return !bytes.HasSuffix(m, []byte("EXAMPLE")) },
	},
	{
		kind:    KindGitHubToken,
		needles: []string{"gh", "github_pat_"},
		re:      regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36}\b|\bgithub_pat_[A-Za-z0-9_]{82}\b`),
	},
	{
		kind:    KindGitLabToken,
		needles: []string{"glpat-"},
		re:      regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20}\b`),
	},
	{
		kind:    KindSlackToken,
		needles: []string{"xox"},
		re:      regexp.MustCompile(`\bxox[abprs]-(?:[0-9]{8,14}-){1,3}[A-Za-z0-9]{20,}\b`),
	},
	{
		kind:    KindStripeKey,
		needles: []string{"_live_"},
		re:      regexp.MustCompile(`\b[sr]k_live_[0-9A-Za-z]{24,99}\b`),
	},
	{
		kind:    KindGoogleAPIKey,
		needles: []string{"AIza"},
		re:      regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
	},
	{
		kind:    KindAIProviderKey,
		needles: []string{"sk-"},
		re:      regexp.MustCompile(`\bsk-ant-(?:api|admin)[0-9]{2}-[A-Za-z0-9_-]{80,}|\bsk-(?:proj|svcacct|admin)-[A-Za-z0-9_-]{40,}|\bsk-[A-Za-z0-9]{20}T3BlbkFJ[A-Za-z0-9]{20}`),
	},
	{
		kind:    KindNPMToken,
		needles: []string{"npm_"},
		re:      regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`),
	},
	{
		kind:    KindSendGridKey,
		needles: []string{"SG."},
		re:      regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}\b`),
	},
}

func Kinds() []Kind {
	out := make([]Kind, len(rules))
	for i, r := range rules {
		out[i] = r.kind
	}
	return out
}

func Scan(content []byte) []Finding {
	var found []Finding
	seen := map[Finding]bool{}
	for _, r := range rules {
		if !r.mayMatch(content) {
			continue
		}
		for _, loc := range r.re.FindAllIndex(content, -1) {
			if r.valid != nil && !r.valid(content[loc[0]:loc[1]]) {
				continue
			}
			f := Finding{Kind: r.kind, Line: 1 + bytes.Count(content[:loc[0]], []byte{'\n'})}
			if seen[f] {
				continue
			}
			seen[f] = true
			found = append(found, f)
			if len(found) >= MaxFindings {
				return sortFindings(found)
			}
		}
	}
	return sortFindings(found)
}

func (r rule) mayMatch(content []byte) bool {
	return slices.ContainsFunc(r.needles, func(n string) bool { return bytes.Contains(content, []byte(n)) })
}

func sortFindings(found []Finding) []Finding {
	slices.SortFunc(found, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Kind, b.Kind))
	})
	return found
}
