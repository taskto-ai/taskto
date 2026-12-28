package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	pathpkg "path"
	"regexp"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/apierr"
)

var ErrCitesPrivateFile = errors.New("the text cites a personal file and other people can read the conversation")

type PrivateSpaceCheck func(ctx context.Context, workspace, user, space int64) (bool, error)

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

func (s *Service) citesPrivateFiles(ctx context.Context, workspace, user int64, content string) (bool, error) {
	return s.newCitationScan(workspace).cites(ctx, user, content)
}

func (c *citationScan) cites(ctx context.Context, user int64, content string) (bool, error) {
	if c.s.privateSpace == nil {
		return false, nil
	}
	spaces, files := citedPlaces(c.workspace, content)
	if files {
		return true, nil
	}
	for _, space := range spaces {
		private, err := c.private(ctx, user, space)
		if err != nil || private {
			return private, err
		}
	}
	return false, nil
}

func citedPlaces(workspace int64, content string) (spaces []int64, files bool) {
	for _, m := range routeMatches(content) {
		if ws, err := strconv.ParseInt(m[1], 10, 64); err != nil || ws != workspace {
			continue
		}
		if m[2] == "files" {
			return nil, true
		}
		if space, ok := citedSpace(m[3]); ok {
			spaces = append(spaces, space)
		}
	}
	return spaces, false
}

func (c *citationScan) private(ctx context.Context, user, space int64) (bool, error) {
	key := [2]int64{user, space}
	if private, ok := c.known[key]; ok {
		return private, nil
	}
	private, err := c.s.privateSpace(ctx, c.workspace, user, space)
	if err != nil {
		return false, err
	}
	c.known[key] = private
	return private, nil
}

func (s *Service) refuseCitation(w http.ResponseWriter, r *http.Request, c Conversation, workspace, user int64, text string) bool {
	cited, err := s.citesPrivateFiles(r.Context(), workspace, user, text)
	if err == nil && cited {
		var others bool
		if others, err = s.hasOtherPeople(r.Context(), c.ID); err == nil && others {
			apierr.Write(w, http.StatusConflict, apierr.CodeConversationFilesShared, "a personal file can't be cited in a conversation that other people can read")
			return true
		}
	}
	if err != nil {
		serverError(w, r, err)
	}
	return err != nil
}

func routeMatches(content string) [][]string {
	var matches [][]string
	for _, text := range []string{content, urlSpaces.Replace(content)} {
		text = dotEscape.ReplaceAllString(text, ".")
		matches = append(matches, citedRoute.FindAllStringSubmatch(text, -1)...)
		for _, token := range linkBreak.Split(text, -1) {
			if strings.Contains(token, "/") {
				matches = append(matches, citedRoute.FindAllStringSubmatch(pathpkg.Clean(token), -1)...)
			}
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

func withPrivate(data json.RawMessage) (json.RawMessage, error) {
	var in inputData
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, err
	}
	in.Private = true
	return json.Marshal(in)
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
		Role     string          `json:"role"`
		ToolName string          `json:"toolName"`
		IsError  bool            `json:"isError"`
		Content  json.RawMessage `json:"content"`
	} `json:"model"`
}

func (e entryView) readsFileSource() bool {
	for _, m := range e.Model {
		if privateToolResult(m.Role, m.ToolName, m.IsError) {
			return true
		}
	}
	return false
}

func (c *citationScan) entryCites(ctx context.Context, owner int64, e entryView) (bool, error) {
	switch e.Kind {
	case "taskto.input":
		var input inputData
		if json.Unmarshal(e.Data, &input) == nil && (input.Cited || input.Private) {
			return true, nil
		}
	case "taskto.note":
		var note struct {
			Author int64  `json:"author"`
			Text   string `json:"text"`
		}
		if err := json.Unmarshal(e.Data, &note); err != nil {
			return false, err
		}
		return c.cites(ctx, note.Author, note.Text)
	}
	for _, m := range e.Model {
		if m.Role != "user" {
			continue
		}
		var text string
		if json.Unmarshal(m.Content, &text) != nil {
			text = textOf(m.Content)
		}
		if cited, err := c.cites(ctx, owner, text); cited || err != nil {
			return cited, err
		}
	}
	return false, nil
}
