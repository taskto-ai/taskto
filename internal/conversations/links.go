package conversations

import (
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const maxLinked = 3

var (
	relativeLink = regexp.MustCompile(`(?:^|[(<\["'])/w/(\d+)/conversations/(\d+)\b`)
	linkPath     = regexp.MustCompile(`^/w/(\d+)/conversations/(\d+)\b`)
	absoluteLink = regexp.MustCompile(`(?i)^(?:\[[^\]]*\]\(|[(<\["']*)(https?://.*)$`)
)

func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

func (s *Service) SetPublicURL(raw string) { s.origin = originOf(raw) }

func (s *Service) candidates(content string) [][2]string {
	var found [][2]string
	for _, word := range strings.Fields(content) {
		if strings.Contains(word, "://") {
			if m := s.absoluteIn(word); m != nil {
				found = append(found, [2]string{m[1], m[2]})
			}
			continue
		}
		for _, m := range relativeLink.FindAllStringSubmatch(word, -1) {
			found = append(found, [2]string{m[1], m[2]})
		}
	}
	return found
}

func (s *Service) absoluteIn(word string) []string {
	start := absoluteLink.FindStringSubmatch(word)
	if start == nil || s.origin == "" {
		return nil
	}
	raw := start[1]
	u, err := url.Parse(raw)
	if err != nil || originOf(raw) != s.origin {
		return nil
	}
	return linkPath.FindStringSubmatch(u.Path)
}

func (s *Service) linkedIn(content string, workspace, current int64) []int64 {
	var ids []int64
	for _, m := range s.candidates(content) {
		ws, err := strconv.ParseInt(m[0], 10, 64)
		if err != nil || ws != workspace {
			continue
		}
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || id == current || slices.Contains(ids, id) {
			continue
		}
		ids = append(ids, id)
		if len(ids) == maxLinked {
			break
		}
	}
	return ids
}
