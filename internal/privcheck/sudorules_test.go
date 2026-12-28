//go:build unix

package privcheck_test

import (
	"errors"
	"os"
	osuser "os/user"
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

type sudoAnswers struct{ now, withoutCache, listing string }

func sudoThatAnswers(t *testing.T, answers sudoAnswers) (dir string, asked func() []string) {
	t.Helper()
	dir = t.TempDir()
	list, log := filepath.Join(dir, "listing"), filepath.Join(dir, "asked")
	if err := os.WriteFile(list, []byte(answers.listing), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"$*\" >> '" + log + "'\ncase \"$*\" in\n'-n true') " + answers.now + ";;\n'-k -n true') " + answers.withoutCache + ";;\n'-n -l') exec cat '" + list + "';;\nesac\nexit 9\n"
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir, func() []string {
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
}

func TestACachedPasswordIsToldApartFromRulesForEverything(t *testing.T) {
	unlimited := listed("    (ALL) NOPASSWD: ALL\n")
	for name, tc := range map[string]struct {
		answers    sudoAnswers
		wide       bool
		behind     int
		unfinished bool
	}{
		"rules for everything":                {sudoAnswers{"exit 0", "exit 0", unlimited}, true, -1, false},
		"rules a listing does not show":       {sudoAnswers{"exit 0", "exit 0", listed(narrowRule)}, true, -1, false},
		"a sudo that can't leave out a cache": {sudoAnswers{"exit 0", "exit 1", unlimited}, true, -1, false},
		"a cached password":                   {sudoAnswers{"exit 0", "exit 1", listed(narrowRule)}, false, 1, false},
		"a cached password and no rules":      {sudoAnswers{"exit 0", "exit 1", listed("")}, false, 0, false},
		"the second question unanswered":      {sudoAnswers{"exit 0", "exec sleep 20", listed(narrowRule)}, true, -1, true},
	} {
		t.Run(name, func(t *testing.T) {
			dir, asked := sudoThatAnswers(t, tc.answers)
			account := inspecting(dir)
			account.Standard = []string{}
			if tc.unfinished {
				account.Timeout = 300 * time.Millisecond
			}
			got := account.Inspect(t.Context())
			if got.Wide != tc.wide || len(got.Problems) == 0 || len(got.Rules.Listings) != 0 || (got.Unfinished != nil) != tc.unfinished {
				t.Fatalf("%+v", got)
			}
			if behind := got.BehindCache; (behind == nil) != (tc.behind < 0) || behind != nil && len(behind.Passwordless()) != tc.behind {
				t.Fatalf("behind the cached password: %+v", behind)
			}
			for _, args := range asked() {
				if strings.Contains(args, "-k") && args != "-k -n true" {
					t.Fatalf("sudo %s forgets the password the person typed", args)
				}
			}
		})
	}
	dir, asked := sudoThatAnswers(t, sudoAnswers{"exit 0", "exit 1", listed(narrowRule)})
	strict := inspecting(dir)
	strict.Standard = []string{}
	if problems, err := strict.Check(t.Context()); len(problems) != 1 || err != nil || len(asked()) != 1 {
		t.Fatalf("the strict check changed: %q %v %q", problems, err, asked())
	}
}

func TestARememberedDoasPasswordIsToldApartFromItsRules(t *testing.T) {
	me, err := osuser.Current()
	if err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(t.TempDir(), "doas.conf")
	other := conf + ".other"
	privcheck.SetDoasConfsForTest(t, []string{conf, other})
	for name, tc := range map[string]struct {
		conf string
		code int
		wide bool
	}{
		"a remembered password":           {"permit persist " + me.Username + "\n", 0, false},
		"a rule for everything":           {"permit nopass " + me.Username + "\n", 0, true},
		"a rule for one command":          {"permit nopass " + me.Username + " cmd /usr/bin/id\n", 1, true},
		"both kinds of rule":              {"permit persist :wheel\npermit nopass " + me.Username + "\n", 0, true},
		"a rule in a form not read":       {"permit persist :wheel\npermit nopass \"" + me.Username + "\"\n", 0, true},
		"rules that remember no password": {"permit " + me.Username + "\n", 0, true},
		"rules that can't be read":        {"", 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			if err := errors.Join(os.RemoveAll(conf), os.RemoveAll(other)); err != nil {
				t.Fatal(err)
			}
			if tc.conf == "" {
				err = errors.Join(os.Mkdir(conf, 0o700), os.WriteFile(other, []byte("permit persist "+me.Username+"\n"), 0o600))
			} else {
				err = os.WriteFile(conf, []byte(tc.conf), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			account := inspecting(fakeEscalator(t, "doas", tc.code))
			account.Standard = []string{}
			if got := account.Inspect(t.Context()); got.Wide != tc.wide || len(got.Problems) == 0 {
				t.Fatalf("%+v", got)
			}
		})
	}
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

func TestTheDockerGroupAloneNeedsAccepting(t *testing.T) {
	privcheck.SetStandardDirsForTest(t, nil)
	for name, path := range map[string]string{
		"no sudo at all":       t.TempDir(),
		"rules that ask":       sudoThatLists(t, listed(""), "1"),
		"sudo with no listing": fakeSudo(t, "#!/bin/sh\nexit 1\n", 0o755),
	} {
		account := inspecting(path)
		outside, problems, err := seen(t, account)
		if len(problems) != 0 || err != nil || outside.NeedAccepting() {
			t.Fatalf("%s, outside the group: %q %v %+v", name, problems, err, outside)
		}
		account.Docker = func() (bool, error) { return true, nil }
		inside, problems, err := seen(t, account)
		if len(problems) != 0 || err != nil || !inside.NeedAccepting() || inside.Mark() == outside.Mark() {
			t.Fatalf("%s, in the group: %q %v %+v", name, problems, err, inside)
		}
		account.Docker = func() (bool, error) { return false, errors.New("no groups") }
		if _, _, err := seen(t, account); err == nil {
			t.Fatalf("%s: groups that can't be read passed", name)
		}
	}
	cached := inspecting(sudoThatLists(t, listed(""), "0"))
	cached.Docker = func() (bool, error) { return true, nil }
	dir, _ := sudoThatAnswers(t, sudoAnswers{now: "exit 0", withoutCache: "exit 1", listing: listed("")})
	cached.Path = dir
	if found := cached.Inspect(t.Context()); found.BehindCache == nil || !found.BehindCache.Docker {
		t.Fatalf("behind a cached password: %+v", found)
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
