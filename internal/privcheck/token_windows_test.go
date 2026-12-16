package privcheck_test

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winproc"
)

func TestTheRunnersElevatedTokenIsRefused(t *testing.T) {
	elevated := windows.GetCurrentProcessToken().IsElevated()
	if os.Getenv("GITHUB_ACTIONS") == "true" && !elevated {
		t.Fatal("the hosted runner is expected to be elevated")
	}
	if !elevated {
		t.Skip("this account is not elevated")
	}
	facts, err := privcheck.CurrentTokenFacts()
	if err != nil {
		t.Fatal(err)
	}
	problems := privcheck.TokenProblems(facts)
	if len(problems) == 0 || !strings.Contains(problems[0], "elevated") {
		t.Fatalf("problems = %q", problems)
	}
}

func TestAFilteredTokenPasses(t *testing.T) {
	token, err := winproc.LimitedToken()
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	facts, err := privcheck.FactsOf(token)
	if err != nil {
		t.Fatal(err)
	}
	if problems := privcheck.TokenProblems(facts); len(problems) != 0 {
		t.Fatalf("problems = %q (facts %+v)", problems, facts)
	}
}

func TestARestrictedTokenKeepsNoPrivilegeOfTheWatchedList(t *testing.T) {
	token, err := winproc.RestrictedToken()
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	facts, err := privcheck.FactsOf(token)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Privileges) != 0 {
		t.Fatalf("privileges = %q", facts.Privileges)
	}
	for _, g := range facts.Groups {
		if g.SID == "S-1-5-32-544" && g.Enabled && !g.DenyOnly {
			t.Fatal("the Administrators group is still enabled")
		}
	}
}
