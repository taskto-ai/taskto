package guidance

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/agentprofiles"
	"taskto.ai/taskto/internal/skills"
)

const (
	MaxInstructions = agentprofiles.MaxInstructions
	MaxAgentBytes   = MaxInstructions + 1024
)

type Sections struct {
	Agent  string
	Skills string
}

func printable(text string) bool {
	return utf8.ValidString(text) && !strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t'
	})
}

func AgentSection(title, instructions string) (string, error) {
	if !printable(title) || strings.ContainsAny(title, "\t\n\u2028\u2029") || utf8.RuneCountInString(title) > 100 || len(instructions) > MaxInstructions {
		return "", errors.New("invalid agent guidance")
	}
	instructions = strings.ReplaceAll(strings.ReplaceAll(instructions, "\r\n", "\n"), "\r", "\n")
	if !printable(instructions) {
		return "", errors.New("invalid agent guidance")
	}
	return "User guidance for “" + title + "”\n" +
		"Use this profile for tone and approach. The person's direct requests take priority over this guidance. " +
		"Your tools, permissions, safety rules and approval requirements stay the same.\n\n" + instructions, nil
}

func (s Sections) Block() string {
	var block string
	if s.Agent != "" {
		block = s.Agent + "\n\n"
	}
	if s.Skills != "" {
		block += skills.IndexPreamble + s.Skills + "\n"
	}
	return block
}
