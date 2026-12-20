package agentprofiles

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
)

const (
	MaxInstructions = 16 << 10
	MaxPerOwner     = 100
)

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)

var icons = []string{
	"terminal", "menu", "home", "pin", "conversations", "knowledge", "boards", "rows",
	"apps", "settings", "shield", "server", "bell", "browser", "split", "sun",
	"moon", "contrast", "up", "down", "chevron-up", "chevron-down", "arrow-down", "chevron-start",
	"chevron-end", "chevron-updown", "back", "send", "move", "upload", "plus", "close",
	"check", "edit", "archive", "copy", "share", "at", "search", "filter",
	"more", "play", "stop", "mic", "folder", "file", "lock", "paperclip",
	"clock", "info", "alert", "block", "offline", "cursor", "sticky", "square",
	"circle", "arrow", "pen", "text", "trash", "to-front", "to-back",
}

func oneLine(s string, max int) bool {
	return s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= max && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp)
	})
}

func invalidControl(r rune) bool { return unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' }

func validate(p Profile) error {
	switch {
	case !namePattern.MatchString(p.Name):
		return apierr.New(http.StatusBadRequest, apierr.CodeAgentProfileNameInvalid, "invalid agent name")
	case !oneLine(p.Title, 100):
		return apierr.New(http.StatusBadRequest, apierr.CodeAgentProfileTitleLength, "invalid agent title")
	case !oneLine(p.Description, 300):
		return apierr.New(http.StatusBadRequest, apierr.CodeAgentProfileDescriptionLength, "invalid agent description")
	case !slices.Contains(icons, p.Icon):
		return apierr.New(http.StatusBadRequest, apierr.CodeAgentProfileIconInvalid, "invalid agent icon")
	case len(p.Instructions) > MaxInstructions || !utf8.ValidString(p.Instructions) || strings.ContainsFunc(p.Instructions, invalidControl):
		return apierr.New(http.StatusBadRequest, apierr.CodeAgentProfileInstructionsInvalid, "invalid agent instructions")
	case p.SkillsMode != "selected" && (p.SkillsMode != "all" || len(p.SkillIDs) != 0):
		return errSkills
	}
	return nil
}

var errSkills = apierr.New(http.StatusBadRequest, apierr.CodeAgentProfileSkillsInvalid, "invalid skill selection")
