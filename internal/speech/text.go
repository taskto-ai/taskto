package speech

import (
	"regexp"
	"strings"
)

const MaxRunes = 4000

var (
	imageRe      = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	linkRe       = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	tagRe        = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
	inlineCodeRe = regexp.MustCompile("`([^`]*)`")
	emphasisRe   = regexp.MustCompile(`(\*\*|__|~~|\*)([^*_~\n]+)(\*\*|__|~~|\*)`)
	blockRe      = regexp.MustCompile(`(?m)^[ \t]*(?:#{1,6}[ \t]+|>[ \t]?|[-*+][ \t]+|\d+[.)][ \t]+)`)
	ruleRe       = regexp.MustCompile(`(?m)^[ \t]*(?:[-*_][ \t]*){3,}$|^[ \t]*\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)+\|?[ \t]*$`)
	spacesRe     = regexp.MustCompile(`[ \t]+`)
	blanksRe     = regexp.MustCompile(`\n{3,}`)
)

var codeOmitted = map[string]string{
	"en": "code omitted",
	"pt": "código omitido",
}

func permissionNotice(language string) string {
	primary, _, _ := strings.Cut(language, "-")
	if strings.EqualFold(primary, "pt") {
		return "O agente precisa de sua permissão. Consulte os detalhes e responda na conversa."
	}
	return "The agent needs your permission. Review the details and respond in the conversation."
}

func Plain(markdown, language string) string {
	omitted := codeOmitted["en"]
	if p, _, _ := strings.Cut(language, "-"); codeOmitted[strings.ToLower(p)] != "" {
		omitted = codeOmitted[strings.ToLower(p)]
	}
	s := strings.ReplaceAll(markdown, "\r\n", "\n")
	s = omitCode(s, omitted)
	s = ruleRe.ReplaceAllString(s, "")
	s = imageRe.ReplaceAllString(s, "$1")
	s = linkRe.ReplaceAllString(s, "$1")
	s = tagRe.ReplaceAllString(s, "")
	s = inlineCodeRe.ReplaceAllString(s, "$1")
	s = blockRe.ReplaceAllString(s, "")
	s = emphasisRe.ReplaceAllString(s, "$2")
	s = strings.ReplaceAll(s, "|", " ")
	s = spacesRe.ReplaceAllString(s, " ")
	s = blanksRe.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

func omitCode(s, omitted string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	var fence byte
	length := 0
	indented := false
	paragraph := false
	for _, line := range lines {
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)
		if fence != 0 {
			n := 0
			for n < len(trimmed) && trimmed[n] == fence {
				n++
			}
			if indent <= 3 && n >= length && strings.TrimSpace(trimmed[n:]) == "" {
				fence = 0
			}
			continue
		}
		if indent <= 3 && len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			n := 0
			for n < len(trimmed) && trimmed[n] == trimmed[0] {
				n++
			}
			if n >= 3 && (trimmed[0] == '~' || !strings.ContainsRune(trimmed[n:], '`')) {
				fence, length = trimmed[0], n
				out = append(out, "", omitted, "")
				indented = false
				paragraph = false
				continue
			}
		}
		blank := strings.TrimSpace(line) == ""
		if !blank && !paragraph && (indent >= 4 || strings.HasPrefix(trimmed, "\t")) {
			if !indented {
				out = append(out, "", omitted, "")
				indented = true
			}
			continue
		}
		if blank {
			paragraph = false
		} else if indent <= 3 && !strings.HasPrefix(trimmed, "\t") {
			indented = false
			paragraph = !strings.HasPrefix(blockRe.FindString(trimmed), "#") && !ruleRe.MatchString(line)
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
