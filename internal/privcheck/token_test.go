package privcheck_test

import (
	"strings"
	"testing"

	"taskto.ai/taskto/internal/privcheck"
)

func everyday() []privcheck.Group {
	return []privcheck.Group{
		{SID: "S-1-1-0", Enabled: true},
		{SID: "S-1-5-11", Enabled: true},
		{SID: "S-1-5-32-545", Enabled: true},
		{SID: "S-1-5-4", Enabled: true},
		{SID: "S-1-2-0", Enabled: true},
		{SID: "S-1-5-5-0-123456", Enabled: true},
	}
}

func with(extra ...privcheck.Group) []privcheck.Group { return append(everyday(), extra...) }

func TestTokenProblems(t *testing.T) {
	cases := []struct {
		name  string
		facts privcheck.TokenFacts
		want  []string
	}{
		{"a standard user", privcheck.TokenFacts{Groups: everyday(), Integrity: privcheck.MediumIntegrity}, nil},
		{"a limited administrator token", privcheck.TokenFacts{
			Groups:    with(privcheck.Group{SID: "S-1-5-32-544", DenyOnly: true}),
			Integrity: privcheck.MediumIntegrity,
		}, nil},
		{"an elevated token", privcheck.TokenFacts{Elevated: true, Groups: everyday(), Integrity: privcheck.MediumIntegrity}, []string{"elevated"}},
		{"a full elevation type", privcheck.TokenFacts{ElevationFull: true, Groups: everyday(), Integrity: privcheck.MediumIntegrity}, []string{"elevated"}},
		{"a high integrity level", privcheck.TokenFacts{Groups: everyday(), Integrity: 0x3000}, []string{"integrity level"}},
		{"a low integrity level", privcheck.TokenFacts{Groups: everyday(), Integrity: 0x1000}, nil},
		{"an enabled Administrators group", privcheck.TokenFacts{
			Groups: with(privcheck.Group{SID: "S-1-5-32-544", Enabled: true}), Integrity: privcheck.MediumIntegrity,
		}, []string{"Administrators group enabled"}},
		{"a disabled Administrators group", privcheck.TokenFacts{
			Groups: with(privcheck.Group{SID: "S-1-5-32-544"}), Integrity: privcheck.MediumIntegrity,
		}, nil},
		{"Backup Operators", privcheck.TokenFacts{Groups: with(privcheck.Group{SID: "S-1-5-32-551", Enabled: true}), Integrity: privcheck.MediumIntegrity}, []string{"Backup Operators"}},
		{"Server Operators", privcheck.TokenFacts{Groups: with(privcheck.Group{SID: "S-1-5-32-549", Enabled: true}), Integrity: privcheck.MediumIntegrity}, []string{"Server Operators"}},
		{"Account Operators", privcheck.TokenFacts{Groups: with(privcheck.Group{SID: "S-1-5-32-548", Enabled: true}), Integrity: privcheck.MediumIntegrity}, []string{"Account Operators"}},
		{"Print Operators", privcheck.TokenFacts{Groups: with(privcheck.Group{SID: "S-1-5-32-550", Enabled: true}), Integrity: privcheck.MediumIntegrity}, []string{"Print Operators"}},
		{"Network Configuration Operators", privcheck.TokenFacts{Groups: with(privcheck.Group{SID: "S-1-5-32-556", Enabled: true}), Integrity: privcheck.MediumIntegrity}, []string{"Network Configuration Operators"}},
		{"Hyper-V Administrators", privcheck.TokenFacts{Groups: with(privcheck.Group{SID: "S-1-5-32-578", Enabled: true}), Integrity: privcheck.MediumIntegrity}, []string{"Hyper-V Administrators"}},
		{"Remote Management Users", privcheck.TokenFacts{Groups: with(privcheck.Group{SID: "S-1-5-32-580", Enabled: true}), Integrity: privcheck.MediumIntegrity}, []string{"Remote Management Users"}},
		{"Domain Admins", privcheck.TokenFacts{Groups: with(privcheck.Group{SID: "S-1-5-21-1-2-3-512", Enabled: true}), Integrity: privcheck.MediumIntegrity}, []string{"Domain Admins"}},
		{"Enterprise Admins", privcheck.TokenFacts{Groups: with(privcheck.Group{SID: "S-1-5-21-1-2-3-519", Enabled: true}), Integrity: privcheck.MediumIntegrity}, []string{"Enterprise Admins"}},
		{"Schema Admins", privcheck.TokenFacts{Groups: with(privcheck.Group{SID: "S-1-5-21-1-2-3-518", Enabled: true}), Integrity: privcheck.MediumIntegrity}, []string{"Schema Admins"}},
		{"a domain user group", privcheck.TokenFacts{Groups: with(privcheck.Group{SID: "S-1-5-21-1-2-3-513", Enabled: true}), Integrity: privcheck.MediumIntegrity}, nil},
		{"SeDebug", privcheck.TokenFacts{Groups: everyday(), Privileges: []string{"SeDebugPrivilege"}, Integrity: privcheck.MediumIntegrity}, []string{"SeDebugPrivilege"}},
		{"SeTcb and SeImpersonate", privcheck.TokenFacts{Groups: everyday(), Privileges: []string{"SeTcbPrivilege", "SeImpersonatePrivilege"}, Integrity: privcheck.MediumIntegrity}, []string{"SeTcbPrivilege", "SeImpersonatePrivilege"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := privcheck.TokenProblems(c.facts)
			if len(got) != len(c.want) {
				t.Fatalf("problems = %q, want %d matching %q", got, len(c.want), c.want)
			}
			for i, want := range c.want {
				if !strings.Contains(got[i], want) {
					t.Errorf("problem %d = %q, want it to mention %q", i, got[i], want)
				}
			}
		})
	}
}

func TestWatchedPrivilegesAreTheClosedList(t *testing.T) {
	want := []string{"SeTcbPrivilege", "SeDebugPrivilege", "SeLoadDriverPrivilege", "SeImpersonatePrivilege"}
	got := privcheck.WatchedPrivileges()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("watched privileges = %q", got)
	}
}

func TestAdministratorIsAnyStateOfTheGroup(t *testing.T) {
	denyOnly := privcheck.TokenFacts{Groups: with(privcheck.Group{SID: "S-1-5-32-544", DenyOnly: true})}
	if !denyOnly.Administrator() || (privcheck.TokenFacts{Groups: everyday()}).Administrator() {
		t.Fatal("Administrator() must be true for a deny-only entry and false without the group")
	}
}
