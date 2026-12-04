package privcheck

import (
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var doasConfs = []string{"/etc/doas.conf", "/usr/local/etc/doas.conf"}

var sudoNoPasswordTag = regexp.MustCompile(`(?:^\([^)]*\)|[^\\],)\s*(?:[A-Z_]+:\s*)*NOPASSWD:`)

var sudoDefaultsItem = regexp.MustCompile(`(?:\\.|"[^"]*"|[^,\\"])+`)

func passwordlessSudoListing(listing string) bool {
	for _, line := range strings.Split(listing, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "(") && sudoNoPasswordTag.MatchString(line) {
			return true
		}
		for _, item := range sudoDefaultsItem.FindAllString(line, -1) {
			if strings.TrimSpace(item) == "!authenticate" {
				return true
			}
		}
	}
	return false
}

var doasSetenv = regexp.MustCompile(`setenv\s*\{[^}]*\}`)

var doasOptions = map[string]bool{"nopass": true, "nolog": true, "persist": true, "keepenv": true}

func accountNames() []string {
	u, err := user.Current()
	if err != nil {
		return nil
	}
	names := []string{u.Username}
	ids, _ := u.GroupIds()
	for _, id := range ids {
		if g, err := user.LookupGroupId(id); err == nil {
			names = append(names, ":"+g.Name)
		}
	}
	return names
}

func passwordlessDoas(names []string) bool {
	for _, conf := range doasConfs {
		raw, err := os.ReadFile(filepath.Clean(conf))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(doasSetenv.ReplaceAllString(string(raw), ""), "\n") {
			tokens := strings.Fields(line)
			i := 1
			for i < len(tokens) && doasOptions[tokens[i]] {
				i++
			}
			if len(tokens) < 2 || tokens[0] != "permit" || !slices.Contains(tokens[1:i], "nopass") || i == len(tokens) || !slices.Contains(names, tokens[i]) {
				continue
			}
			if rest := tokens[i+1:]; len(rest) < 2 || rest[0] != "as" || rest[1] == "root" {
				return true
			}
		}
	}
	return false
}
