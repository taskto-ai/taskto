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

var passwordlessSudoListing = regexp.MustCompile(`NOPASSWD|!authenticate`)

func accountNames() []string {
	u, err := user.Current()
	if err != nil {
		return nil
	}
	names := []string{u.Username, "#" + u.Uid}
	ids, _ := u.GroupIds()
	for _, id := range ids {
		names = append(names, "#"+id)
		if g, err := user.LookupGroupId(id); err == nil {
			names = append(names, ":"+g.Name)
		}
	}
	return names
}

func doasPasswordless(conf string, names []string) bool {
	raw, err := os.ReadFile(filepath.Clean(conf))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		tokens := strings.Fields(line)
		if len(tokens) == 0 || tokens[0] != "permit" || !slices.Contains(tokens, "nopass") {
			continue
		}
		if i := slices.Index(tokens, "as"); i >= 0 && i+1 < len(tokens) && tokens[i+1] != "root" {
			continue
		}
		if slices.ContainsFunc(names, func(n string) bool { return slices.Contains(tokens[1:], n) }) {
			return true
		}
	}
	return false
}
