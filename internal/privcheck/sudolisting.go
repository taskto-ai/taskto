//go:build unix

package privcheck

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxSudoListing = 64 << 10
	maxSudoRules   = 256
	sudoIndent     = "    "
)

type SudoRule struct {
	RunAs        string   `json:"run_as"`
	Tags         []string `json:"tags"`
	Command      string   `json:"command"`
	Passwordless bool     `json:"passwordless"`
}

type SudoListing struct {
	Program  string     `json:"program"`
	Defaults []string   `json:"defaults"`
	Rules    []SudoRule `json:"rules"`
}

var errUnreadListing = errors.New("its form is not one that can be read with certainty")

var (
	sudoDefaultsHeader = regexp.MustCompile(`^Matching Defaults entries for \S+ on \S+:$`)
	sudoSpecificHeader = regexp.MustCompile(`^Runas and Command-specific defaults for \S+:$`)
	sudoRulesHeader    = regexp.MustCompile(`^User \S+ may run the following commands on \S+:$`)
	sudoRuleLine       = regexp.MustCompile(`^(\([^()\\]+\)) (\S.*)$`)
	sudoTag            = regexp.MustCompile(`^([A-Z_]+): `)
	sudoItemStart      = regexp.MustCompile(`^(?:[A-Z_]+: |[A-Z_]+=|ALL(?:$|, )|!|/|\^|sudoedit|list|sha(?:224|256|384|512):)`)
	sudoPathOnly       = regexp.MustCompile(`^/[A-Za-z0-9._+@/-]*[A-Za-z0-9_+@-]$`)
	sudoHarmlessTags   = []string{"EXEC", "NOEXEC", "FOLLOW", "NOFOLLOW", "INTERCEPT", "NOINTERCEPT", "LOG_INPUT", "NOLOG_INPUT", "LOG_OUTPUT", "NOLOG_OUTPUT", "MAIL", "NOMAIL", "NOSETENV"}
	sudoOppositeTags   = map[string]string{"EXEC": "NOEXEC", "FOLLOW": "NOFOLLOW", "INTERCEPT": "NOINTERCEPT", "LOG_INPUT": "NOLOG_INPUT", "LOG_OUTPUT": "NOLOG_OUTPUT", "MAIL": "NOMAIL", "SETENV": "NOSETENV"}
	sudoEscaped        = regexp.MustCompile(`\\.`)
	sudoQuoted         = regexp.MustCompile(`"[^"]*"`)
)

func parseSudoListing(program, text string) (SudoListing, error) {
	listing := SudoListing{Program: program, Defaults: []string{}, Rules: []SudoRule{}}
	if len(text) > maxSudoListing || !utf8.ValidString(text) {
		return SudoListing{}, errUnreadListing
	}
	const none, defaults, rules = 0, 1, 2
	section, headers := none, 0
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if strings.ContainsFunc(line, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return SudoListing{}, errUnreadListing
		}
		body, indented := strings.CutPrefix(line, sudoIndent)
		switch {
		case line == "":
		case sudoDefaultsHeader.MatchString(line), sudoSpecificHeader.MatchString(line):
			section = defaults
		case sudoRulesHeader.MatchString(line):
			section = rules
			headers++
		case !indented || body == "" || strings.HasPrefix(body, " ") || section == none:
			return SudoListing{}, errUnreadListing
		case section == defaults:
			listing.Defaults = append(listing.Defaults, body)
		default:
			parsed, err := parseSudoRule(body)
			if err != nil {
				return SudoListing{}, err
			}
			listing.Rules = append(listing.Rules, parsed...)
		}
	}
	if headers != 1 || len(listing.Rules) > maxSudoRules {
		return SudoListing{}, errUnreadListing
	}
	return listing, nil
}

func parseSudoRule(line string) ([]SudoRule, error) {
	parts := sudoRuleLine.FindStringSubmatch(line)
	if parts == nil {
		return nil, errUnreadListing
	}
	items, err := splitSudoItems(parts[2])
	if err != nil {
		return nil, err
	}
	var rules []SudoRule
	passwordless := false
	tags := []string{}
	for _, item := range items {
		for {
			tag := sudoTag.FindStringSubmatch(item)
			if tag == nil {
				break
			}
			item = item[len(tag[0]):]
			switch name := tag[1]; {
			case name == "NOPASSWD":
				passwordless = true
			case name == "PASSWD":
				passwordless = false
			case name == "SETENV" || slices.Contains(sudoHarmlessTags, name):
				tags = withSudoTag(tags, name)
			default:
				return nil, errUnreadListing
			}
		}
		command := strings.TrimPrefix(item, "!")
		if command != "ALL" && !strings.HasPrefix(command, "/") {
			return nil, errUnreadListing
		}
		rules = append(rules, SudoRule{RunAs: parts[1], Tags: tags, Command: item, Passwordless: passwordless})
	}
	return rules, nil
}

func withSudoTag(tags []string, name string) []string {
	kept := []string{}
	for _, tag := range tags {
		if tag != name && sudoOppositeTags[tag] != name && sudoOppositeTags[name] != tag {
			kept = append(kept, tag)
		}
	}
	kept = append(kept, name)
	slices.Sort(kept)
	return kept
}

func splitSudoItems(text string) ([]string, error) {
	var items []string
	start, slashes := 0, 0
	for i := range len(text) {
		switch text[i] {
		case '\\':
			slashes++
			continue
		case ',':
			if slashes%2 == 0 && strings.HasPrefix(text[i:], ", ") {
				if !sudoItemStart.MatchString(text[i+2:]) {
					return nil, errUnreadListing
				}
				items = append(items, text[start:i])
				start = i + 2
			}
		}
		slashes = 0
	}
	items = append(items, text[start:])
	for _, item := range items {
		if item == "" || strings.TrimSpace(item) != item {
			return nil, errUnreadListing
		}
	}
	return items, nil
}
