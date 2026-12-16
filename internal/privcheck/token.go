package privcheck

import (
	"fmt"
	"strings"
)

const MediumIntegrity = 0x2000

type Group struct {
	SID      string
	Enabled  bool
	DenyOnly bool
}

type TokenFacts struct {
	Elevated      bool
	ElevationFull bool
	Privileges    []string
	Groups        []Group
	Integrity     uint32
}

const administratorsSID = "S-1-5-32-544"

var privilegedGroups = map[string]string{
	administratorsSID: "Administrators",
	"S-1-5-32-551":    "Backup Operators",
	"S-1-5-32-549":    "Server Operators",
	"S-1-5-32-548":    "Account Operators",
	"S-1-5-32-550":    "Print Operators",
	"S-1-5-32-556":    "Network Configuration Operators",
	"S-1-5-32-578":    "Hyper-V Administrators",
	"S-1-5-32-580":    "Remote Management Users",
}

var domainGroups = map[string]string{
	"512": "Domain Admins",
	"518": "Schema Admins",
	"519": "Enterprise Admins",
}

var watchedPrivileges = []string{"SeTcbPrivilege", "SeDebugPrivilege", "SeLoadDriverPrivilege", "SeImpersonatePrivilege"}

func privilegedGroup(sid string) (string, bool) {
	if name, ok := privilegedGroups[sid]; ok {
		return name, true
	}
	if rest, ok := strings.CutPrefix(sid, "S-1-5-21-"); ok {
		if i := strings.LastIndexByte(rest, '-'); i > 0 {
			name, ok := domainGroups[rest[i+1:]]
			return name, ok
		}
	}
	return "", false
}

func (f TokenFacts) Administrator() bool {
	for _, g := range f.Groups {
		if g.SID == administratorsSID {
			return true
		}
	}
	return false
}

func TokenProblems(f TokenFacts) []string {
	var problems []string
	if f.ElevationFull || f.Elevated {
		problems = append(problems, "it runs with an elevated token (run it from a normal, not an administrator, window)")
	}
	for _, name := range f.Privileges {
		problems = append(problems, fmt.Sprintf("its token holds %s", name))
	}
	for _, g := range f.Groups {
		if name, ok := privilegedGroup(g.SID); ok && g.Enabled && !g.DenyOnly {
			problems = append(problems, fmt.Sprintf("its token has the %s group enabled", name))
		}
	}
	if f.Integrity > MediumIntegrity {
		problems = append(problems, "its integrity level is above medium")
	}
	return problems
}

func WatchedPrivileges() []string { return append([]string(nil), watchedPrivileges...) }
