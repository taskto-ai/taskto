package speech

import (
	"regexp"
	"strconv"
	"strings"
)

const MaxRunes = 4000

var (
	imageRe      = regexp.MustCompile(`!\[([^\]]*)\]\(` + inParagraph(")") + `\)`)
	linkRe       = regexp.MustCompile(`\[([^\]]*)\]\(` + inParagraph(")") + `\)`)
	tagRe        = regexp.MustCompile(`</?[a-zA-Z]` + inParagraph(">") + `>`)
	inlineCodeRe = regexp.MustCompile("`([^`]*)`")
	emphasisRe   = regexp.MustCompile(`(\*\*|__|~~|\*)([^*_~\n]+)(\*\*|__|~~|\*)`)
	blockRe      = regexp.MustCompile(`(?m)^[ \t]*(?:#{1,6}[ \t]+|>[ \t]?|[-*+][ \t]+|\d+[.)][ \t]+)`)
	ruleRe       = regexp.MustCompile(`(?m)^[ \t]*(?:[-*_][ \t]*){3,}$|^[ \t]*\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)+\|?[ \t]*$`)
	spacesRe     = regexp.MustCompile(`[ \t]+`)
	heldRe       = regexp.MustCompile(`\x00\d+\x00`)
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

var pageOmitted = map[string]string{
	"en": "page omitted",
	"pt": "página omitida",
}

func permissionNotice(language string) string {
	primary, _, _ := strings.Cut(language, "-")
	if strings.EqualFold(primary, "pt") {
		return "O agente precisa de sua permissão. Consulte os detalhes e responda na conversa."
	}
	return "The agent needs your permission. Review the details and respond in the conversation."
}

func inParagraph(end string) string {
	return `(?:[^\n\x00` + end + `]|\n[ \t]*[^ \t\n\x00` + end + `])*(?:\n[ \t]*)?`
}

func Plain(markdown, language string) string {
	primary, _, _ := strings.Cut(strings.ToLower(language), "-")
	if codeOmitted[primary] == "" {
		primary = "en"
	}
	s := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(markdown)
	var views []string
	s = omitCode(s, codeOmitted[primary], drawingOmitted[primary], pageOmitted[primary], func(source string) string {
		said := sayView(source, primary)
		if said == "" {
			return ""
		}
		views = append(views, said)
		return "\x00" + strconv.Itoa(len(views)-1) + "\x00"
	})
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
	s = heldRe.ReplaceAllStringFunc(s, func(held string) string {
		at, _ := strconv.Atoi(strings.Trim(held, "\x00"))
		return views[at]
	})
	return strings.TrimSpace(s)
}
