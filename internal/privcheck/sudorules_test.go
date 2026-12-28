//go:build unix

package privcheck_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/privcheck"
)

const (
	sudoPrelude = "Matching Defaults entries for me on host:\n    secure_path=/usr/sbin\\:/usr/bin, passwd_tries=10\n\n" +
		"Runas and Command-specific defaults for me:\n    Defaults!/usr/sbin/visudo env_keep+=\"SUDO_EDITOR EDITOR VISUAL\"\n\n"
	sudoRulesFollow = "User me may run the following commands on host:\n    (ALL) ALL\n"
	narrowRule      = "    (root) NOPASSWD: /usr/bin/set-dns Cloudflare\n"
)

func listed(rules string) string { return sudoPrelude + sudoRulesFollow + rules }

func inspecting(path string) privcheck.Process {
	return privcheck.Process{
		UID: user(1000), EUID: user(1000), Path: path, Timeout: 5 * time.Second,
		Docker:      func() (bool, error) { return false, nil },
		OwnedByRoot: func(string) error { return nil },
	}
}

func sudoThatLists(t *testing.T, listing string, trueCode string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "listing"), []byte(listing), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n[ \"$2\" = -l ] && exec cat '" + filepath.Join(dir, "listing") + "'\nexit " + trueCode + "\n"
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func seen(t *testing.T, p privcheck.Process) (privcheck.SudoRules, []string, error) {
	t.Helper()
	got := p.Inspect(t.Context())
	return got.Rules, got.Problems, got.Unfinished
}

func inspect(t *testing.T, listing string) (privcheck.SudoRules, string, error) {
	t.Helper()
	rules, problems, unfinished := seen(t, inspecting(sudoThatLists(t, listing, "1")))
	return rules, strings.Join(problems, "\n"), unfinished
}

func TestNarrowRulesAreReadExactlyAsSudoListsThem(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	regex := `/usr/bin/radio ^dev [A-Za-z0-9_][A-Za-z0-9_.-]* scan abort$`
	twice := `/usr/bin/lamp ^--on (/dev/(usb/)?hiddev[0-9]+)( [0-9]{1,3})*$`
	rules, problems, err := inspect(t, listed(
		"    (ALL) !/usr/bin/lamp\n"+
			"    (root) NOPASSWD: "+twice+", "+regex+", PASSWD: /usr/bin/id, NOPASSWD: NOEXEC: /usr/bin/set-dns Google\n"+
			"    (root, postgres : wheel) NOPASSWD: /usr/bin/set-dns a\\, /usr/bin/b, /usr/bin/set-theme \"\"\n"))
	if problems != "" || err != nil {
		t.Fatalf("%q %v", problems, err)
	}
	var got []string
	for _, rule := range rules.Passwordless() {
		got = append(got, rule.String())
	}
	want := []string{
		"(root) NOPASSWD: " + twice,
		"(root) NOPASSWD: " + regex,
		"(root) NOPASSWD: NOEXEC: /usr/bin/set-dns Google",
		"(root, postgres : wheel) NOPASSWD: /usr/bin/set-dns a\\, /usr/bin/b",
		"(root, postgres : wheel) NOPASSWD: /usr/bin/set-theme \"\"",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if rules.Docker || len(rules.Listings) != 1 || len(rules.Listings[0].Rules) != 8 || len(rules.Defaults()) != 2 {
		t.Fatalf("%+v", rules)
	}
}

func TestAnythingAsGoodAsRootIsRefusedNotShown(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	for name, listing := range map[string]string{
		"every command":                 listed("    (ALL) NOPASSWD: ALL\n"),
		"every command as another user": listed("    (postgres) NOPASSWD: ALL\n"),
		"every command but one":         listed("    (ALL) NOPASSWD: ALL, !/usr/bin/id\n"),
		"a chosen environment":          listed("    (root) NOPASSWD: SETENV: /usr/bin/set-dns Google\n"),
		"a chosen environment before":   listed("    (root) SETENV: NOPASSWD: /usr/bin/set-dns Google\n"),
		"a shell":                       listed("    (root) NOPASSWD: /usr/bin/bash -c true\n"),
		"an interpreter with a version": listed("    (root) NOPASSWD: /usr/bin/python3.12 /usr/bin/x\n"),
		"an editor":                     listed("    (root) NOPASSWD: /usr/bin/vim /etc/hosts\n"),
		"a pager":                       listed("    (root) NOPASSWD: /usr/bin/less /var/log/syslog\n"),
		"open arguments":                listed("    (root) NOPASSWD: /usr/bin/tee\n"),
		"a glob":                        listed("    (root) NOPASSWD: /usr/bin/systemctl restart *\n"),
		"a regular expression":          listed("    (root) NOPASSWD: /usr/bin/pacman ^-S [a-z]+$\n"),
		"a glob for the program":        listed("    (root) NOPASSWD: /usr/bin/set-*\n"),
		"a regular expression program":  listed("    (root) NOPASSWD: ^/usr/bin/set-[a-z]+$\n"),
		"a whole directory":             listed("    (root) NOPASSWD: /usr/bin/\n"),
		"a path that climbs":            listed("    (root) NOPASSWD: /usr/bin/../sbin/x\n"),
		"sudoedit":                      listed("    (root) NOPASSWD: sudoedit /etc/hosts\n"),
		"no authentication":             "Matching Defaults entries for me on host:\n    secure_path=/usr/bin, !authenticate\n\n" + sudoRulesFollow,
		"no authentication for one":     strings.Replace(listed(""), "env_keep+=", "!authenticate, env_keep+=", 1),
		"an exempt group":               strings.Replace(listed(""), "passwd_tries=10", "exempt_group=wheel", 1),
		"setenv for all":                strings.Replace(listed(narrowRule), "passwd_tries=10", "setenv", 1),
		"no clean environment":          strings.Replace(listed(narrowRule), "passwd_tries=10", "!env_reset", 1),
		"a kept loader variable":        strings.Replace(listed(narrowRule), "passwd_tries=10", "env_keep+=\"LANG LD_PRELOAD\"", 1),
		"a kept family of variables":    strings.Replace(listed(narrowRule), "passwd_tries=10", "env_keep+=*", 1),
		"no secure path":                strings.Replace(listed(narrowRule), "secure_path=/usr/sbin\\:/usr/bin, ", "", 1),
	} {
		t.Run(name, func(t *testing.T) {
			rules, problems, err := inspect(t, listing)
			if problems == "" || err != nil || len(rules.Passwordless()) != 0 {
				t.Fatalf("problems %q, %v, rules %+v", problems, err, rules)
			}
		})
	}
	if rules, problems, err := inspect(t, listed(narrowRule+"    (root) NOPASSWD: /usr/bin/systemctl restart cups\n")); problems != "" || err != nil || len(rules.Passwordless()) != 2 {
		t.Fatalf("exact arguments: %q %v", problems, err)
	}
}

func TestAListingThatIsNotReadWithCertaintyIsRefused(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	for name, listing := range map[string]string{
		"no headers":             narrowRule,
		"another line":           listed(narrowRule) + "Something new\n",
		"another indent":         listed(narrowRule + "        /usr/bin/more\n"),
		"an unknown tag":         listed("    (root) NOPASSWD: WHOLE: /usr/bin/x y\n"),
		"an option":              listed("    (root) CWD=/tmp NOPASSWD: /usr/bin/x y\n"),
		"a digest":               listed("    (root) NOPASSWD: sha256:abc /usr/bin/x y\n"),
		"no run-as user":         listed("    NOPASSWD: /usr/bin/x y\n"),
		"a comma with no rule":   listed("    (root) NOPASSWD: /usr/bin/x a, b\n"),
		"half an expression":     listed("    (root) NOPASSWD: /usr/bin/x ^a, /usr/bin/y$\n"),
		"a control character":    listed("    (root) NOPASSWD: /usr/bin/x \x1b[2K\n"),
		"a hidden direction":     listed("    (root) NOPASSWD: /usr/bin/x \u202e\n"),
		"not text":               listed("    (root) NOPASSWD: /usr/bin/x \xff\n"),
		"two people's rules":     listed(narrowRule) + sudoRulesFollow,
		"more than can be read":  listed(strings.Repeat(narrowRule, 300)),
		"more than can be kept":  listed("    (root) NOPASSWD: /usr/bin/x " + strings.Repeat("a", 70<<10) + "\n"),
		"no header of the rules": sudoPrelude + narrowRule,
	} {
		t.Run(name, func(t *testing.T) {
			rules, problems, err := inspect(t, listing)
			if problems == "" || err != nil || len(rules.Listings) != 0 {
				t.Fatalf("problems %q, %v, rules %+v", problems, err, rules)
			}
		})
	}
}

func TestAProgramOthersCanChangeIsAsGoodAsRoot(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	mine := filepath.Join(t.TempDir(), "helper")
	if err := os.WriteFile(mine, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	p := inspecting(sudoThatLists(t, strings.ReplaceAll(listed("    (root) NOPASSWD: "+mine+" on\n"), "/usr/sbin\\:", ""), "1"))
	p.OwnedByRoot = nil
	if os.Geteuid() == 0 {
		t.Skip("root owns the directories of its own tests")
	}
	if _, problems, err := seen(t, p); len(problems) != 1 || !strings.Contains(problems[0], "others than root can change") || err != nil {
		t.Fatalf("%q %v", problems, err)
	}
}

func TestACachedPasswordIsNeverReadAsNarrowRules(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	rules, problems, err := seen(t, inspecting(sudoThatLists(t, listed(narrowRule), "0")))
	if len(problems) != 1 || !strings.Contains(problems[0], "sudo -k") || err != nil || len(rules.Listings) != 0 {
		t.Fatalf("%q %v %+v", problems, err, rules)
	}
	rules, problems, err = seen(t, inspecting(sudoThatLists(t, listed(""), "1")))
	if len(problems) != 0 || err != nil || len(rules.Passwordless()) != 0 {
		t.Fatalf("rules that all ask for the password: %q %v %+v", problems, err, rules)
	}
}

func TestRootAndUnfinishedChecksAreNeverNarrow(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	root := inspecting(sudoThatLists(t, listed(narrowRule), "1"))
	root.EUID = user(0)
	if rules, problems, _ := seen(t, root); len(problems) != 1 || len(rules.Listings) != 0 {
		t.Fatalf("root: %q %+v", problems, rules)
	}
	slow := inspecting(fakeSudo(t, "#!/bin/sh\n[ \"$2\" = -l ] && exec sleep 20\nexit 1\n", 0o755))
	slow.Timeout = 300 * time.Millisecond
	if rules, _, err := seen(t, slow); err == nil || len(rules.Listings) != 0 {
		t.Fatalf("unfinished: %v %+v", err, rules)
	}
	groups := inspecting(sudoThatLists(t, listed(narrowRule), "1"))
	groups.Docker = func() (bool, error) { return false, errors.New("no groups") }
	if rules, _, err := seen(t, groups); err == nil || len(rules.Listings) != 0 {
		t.Fatalf("unknown groups: %v %+v", err, rules)
	}
}

func TestAPasswordlessDoasRuleIsNeverNarrow(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	if _, problems, err := seen(t, inspecting(fakeEscalator(t, "doas", 0))); len(problems) != 1 || err != nil {
		t.Fatalf("%q %v", problems, err)
	}
}

func TestAnyChangeOfTheListChangesItsMark(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	marks := map[string]string{}
	for name, listing := range map[string]string{
		"as accepted":           listed(narrowRule),
		"another argument":      listed(strings.Replace(narrowRule, "Cloudflare", "Google", 1)),
		"another run-as user":   listed(strings.Replace(narrowRule, "(root)", "(ALL)", 1)),
		"another tag":           listed(strings.Replace(narrowRule, "NOPASSWD:", "NOPASSWD: NOEXEC:", 1)),
		"a wildcard":            listed(strings.Replace(narrowRule, "Cloudflare", "Cloud*", 1)),
		"one more":              listed(narrowRule + "    (root) NOPASSWD: /usr/bin/set-theme\n"),
		"a denied one more":     listed(narrowRule + "    (root) !/usr/bin/set-theme\n"),
		"one that asks":         listed(narrowRule + "    (root) /usr/bin/set-theme\n"),
		"the other order":       sudoPrelude + "User me may run the following commands on host:\n" + narrowRule + "    (ALL) ALL\n",
		"another default":       strings.Replace(listed(narrowRule), "passwd_tries=10", "passwd_tries=9", 1),
		"another place default": strings.Replace(listed(narrowRule), "Defaults!/usr/sbin/visudo", "Defaults!/usr/sbin/vifoo", 1),
	} {
		dir := sudoThatLists(t, listing, "1")
		shared := filepath.Join(t.TempDir(), "sudo")
		if err := os.Rename(filepath.Join(dir, "sudo"), shared); err != nil {
			t.Fatal(err)
		}
		rules, problems, err := seen(t, inspecting(filepath.Dir(shared)))
		if len(problems) != 0 || err != nil {
			t.Fatalf("%s: %q %v", name, problems, err)
		}
		for i := range rules.Listings {
			rules.Listings[i].Program = "/usr/bin/sudo"
		}
		if other, found := marks[rules.Mark()]; found {
			t.Errorf("%s has the mark of %s", name, other)
		}
		marks[rules.Mark()] = name
		rules.Docker = true
		if other, found := marks[rules.Mark()]; found {
			t.Errorf("%s with docker has the mark of %s", name, other)
		}
		marks[rules.Mark()] = name + " with docker"
	}
}

func TestTheStrictCheckKeepsRefusingNarrowRules(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	problems, unfinished := inspecting(sudoThatLists(t, listed(narrowRule), "1")).Check(t.Context())
	if len(problems) != 1 || !strings.Contains(problems[0], "NOPASSWD") || unfinished != nil {
		t.Fatalf("%q %v", problems, unfinished)
	}
}

func TestTheDockerGroupIsPartOfTheList(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	account := inspecting(sudoThatLists(t, listed(narrowRule), "1"))
	outside, _, err := seen(t, account)
	if err != nil || outside.Docker {
		t.Fatalf("%+v %v", outside, err)
	}
	account.Docker = func() (bool, error) { return true, nil }
	inside, _, err := seen(t, account)
	if err != nil || !inside.Docker || inside.Mark() == outside.Mark() {
		t.Fatalf("%+v %v", inside, err)
	}
}
