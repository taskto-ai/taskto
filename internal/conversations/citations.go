package conversations

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const maxCitedSpaces = 8

type PrivateSpaceCheck func(ctx context.Context, workspace, user, space int64) bool

func (s *Service) SetPrivateSpaceCheck(check PrivateSpaceCheck) { s.privateSpace = check }

var citedLink = regexp.MustCompile(`(?:^|[\s(<\["'])/w/(\d+)/(knowledge|files)(?:/([^/\s)>\]"'?#]+))?`)

func (s *Service) citesPrivateFiles(ctx context.Context, workspace, user int64, content string) bool {
	if s.privateSpace == nil {
		return false
	}
	if s.origin != "" {
		content = strings.ReplaceAll(content, s.origin+"/w/", "/w/")
	}
	asked := map[int64]bool{}
	for _, m := range citedLink.FindAllStringSubmatch(content, -1) {
		if ws, err := strconv.ParseInt(m[1], 10, 64); err != nil || ws != workspace {
			continue
		}
		if m[2] == "files" {
			return true
		}
		space, ok := citedSpace(m[3])
		if !ok || asked[space] {
			continue
		}
		if len(asked) >= maxCitedSpaces {
			return true
		}
		asked[space] = true
		if s.privateSpace(ctx, workspace, user, space) {
			return true
		}
	}
	return false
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
