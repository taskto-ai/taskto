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

var drawingOmitted = map[string]string{
	"en": "drawing omitted",
	"pt": "desenho omitido",
}

func permissionNotice(language string) string {
	primary, _, _ := strings.Cut(language, "-")
	if strings.EqualFold(primary, "pt") {
		return "O agente precisa de sua permissão. Consulte os detalhes e responda na conversa."
	}
	return "The agent needs your permission. Review the details and respond in the conversation."
}

func Plain(markdown, language string) string {
	primary, _, _ := strings.Cut(strings.ToLower(language), "-")
	if codeOmitted[primary] == "" {
		primary = "en"
	}
	s := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(markdown)
	s = omitCode(s, codeOmitted[primary], drawingOmitted[primary])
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
