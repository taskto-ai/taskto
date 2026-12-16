package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	pathpkg "path"
	"regexp"
	"strconv"
	"strings"
)

var ErrCitesPrivateFile = errors.New("the text cites a personal file and other people can read the conversation")

type PrivateSpaceCheck func(ctx context.Context, workspace, user, space int64) bool

func (s *Service) SetPrivateSpaceCheck(check PrivateSpaceCheck) { s.privateSpace = check }

var (
	citedRoute = regexp.MustCompile(`(?:^|[^0-9A-Za-z_])w/(\d+)/(knowledge|files)(?:/([^/\s)>\]"'?#]*))?(?:[^0-9A-Za-z_-]|$)`)
	linkBreak  = regexp.MustCompile(`[\s()<>\[\]"'` + "`" + `]+`)
	urlSpaces  = strings.NewReplacer("\t", "", "\n", "", "\r", "", `\`, "/")
	dotEscape  = regexp.MustCompile(`(?i)%2e`)
)

type citationScan struct {
	s         *Service
	workspace int64
	known     map[[2]int64]bool
}

func (s *Service) newCitationScan(workspace int64) *citationScan {
	return &citationScan{s: s, workspace: workspace, known: map[[2]int64]bool{}}
}

func (s *Service) citesPrivateFiles(ctx context.Context, workspace, user int64, content string) bool {
	return s.newCitationScan(workspace).cites(ctx, user, content)
}

func (c *citationScan) cites(ctx context.Context, user int64, content string) bool {
	if c.s.privateSpace == nil {
		return false
	}
	for _, m := range routeMatches(content) {
		if ws, err := strconv.ParseInt(m[1], 10, 64); err != nil || ws != c.workspace {
			continue
		}
		if m[2] == "files" {
			return true
		}
		space, ok := citedSpace(m[3])
		if ok && c.private(ctx, user, space) {
			return true
		}
	}
	return false
}

func (c *citationScan) private(ctx context.Context, user, space int64) bool {
	key := [2]int64{user, space}
	if private, ok := c.known[key]; ok {
		return private
	}
	private := c.s.privateSpace(ctx, c.workspace, user, space)
	c.known[key] = private
	return private
}

func routeMatches(content string) [][]string {
	content = dotEscape.ReplaceAllString(urlSpaces.Replace(content), ".")
	matches := citedRoute.FindAllStringSubmatch(content, -1)
	for _, token := range linkBreak.Split(content, -1) {
		if strings.Contains(token, "/") {
			matches = append(matches, citedRoute.FindAllStringSubmatch(pathpkg.Clean(token), -1)...)
		}
	}
	return matches
}

func citedSpace(item string) (int64, bool) {
	decoded, err := url.PathUnescape(item)
	if err != nil {
		return 0, false
	}
	digits, _, _ := strings.Cut(decoded, ":")
	space, err := strconv.ParseInt(digits, 10, 64)
	return space, err == nil && space > 0
}

func withCited(data json.RawMessage) (json.RawMessage, error) {
	var in inputData
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, err
	}
	in.Cited = true
	return json.Marshal(in)
}

type entryView struct {
	Kind  string          `json:"kind"`
	Data  json.RawMessage `json:"data"`
	Model []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"model"`
}

func (c *citationScan) entryCites(ctx context.Context, owner int64, e entryView) bool {
	switch e.Kind {
	case "taskto.input":
		var input inputData
		if json.Unmarshal(e.Data, &input) == nil && input.Cited {
			return true
		}
	case "taskto.note":
		var note struct {
			Author int64  `json:"author"`
			Text   string `json:"text"`
		}
		return json.Unmarshal(e.Data, &note) == nil && c.cites(ctx, note.Author, note.Text)
	}
	for _, m := range e.Model {
		if m.Role != "user" {
			continue
		}
		var text string
		if json.Unmarshal(m.Content, &text) != nil {
			text = textOf(m.Content)
		}
		if c.cites(ctx, owner, text) {
			return true
		}
	}
	return false
}
