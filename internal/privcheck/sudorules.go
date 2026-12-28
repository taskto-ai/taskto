//go:build unix

package privcheck

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type SudoRules struct {
	Listings []SudoListing `json:"listings"`
	Docker   bool          `json:"docker"`
}

func (r SudoRules) Passwordless() []SudoRule {
	rules := []SudoRule{}
	for _, listing := range r.Listings {
		for _, rule := range listing.Rules {
			if rule.Passwordless {
				rules = append(rules, rule)
			}
		}
	}
	return rules
}

func (r SudoRules) Defaults() []string {
	defaults := []string{}
	for _, listing := range r.Listings {
		defaults = append(defaults, listing.Defaults...)
	}
	return defaults
}

func (r SudoRules) Mark() string {
	data, err := json.Marshal(struct {
		Version int `json:"version"`
		SudoRules
	}{1, r})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (r SudoRule) String() string {
	tags := []string{}
	if r.Passwordless {
		tags = append(tags, "NOPASSWD:")
	}
	for _, tag := range r.Tags {
		tags = append(tags, tag+":")
	}
	return strings.Join(append(append([]string{r.RunAs}, tags...), r.Command), " ")
}

type Inspection struct {
	Rules       SudoRules
	Problems    []string
	Unfinished  error
	Wide        bool
	BehindCache *SudoRules
}

func rememberedPassword(name, bin string, ask asker) bool {
	if name == "doas" {
		return doasRemembers()
	}
	_, withoutCache, err := ask(bin, "-k", "-n", "true")
	return err == nil && !withoutCache
}

func doasRemembers() bool {
	persists := false
	for _, conf := range doasConfs {
		raw, err := os.ReadFile(filepath.Clean(conf))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || strings.Contains(string(raw), "nopass") {
			return false
		}
		persists = persists || strings.Contains(string(raw), "persist")
	}
	return persists
}

func (p Process) Inspect(ctx context.Context) Inspection {
	var listings []SudoListing
	problems, wide, unfinished := p.probe(ctx, rememberedPassword, func(bin, text string) string {
		listing, reason := p.judgeListing(bin, text)
		if reason != "" {
			return fmt.Sprintf("the sudo rules (%s) can't be accepted: %s", bin, reason)
		}
		if slices.ContainsFunc(listing.Rules, func(r SudoRule) bool { return r.Passwordless }) {
			listings = append(listings, listing)
		}
		return ""
	})
	seen := Inspection{Problems: problems, Unfinished: unfinished, Wide: wide}
	if wide || unfinished != nil || len(problems) == 0 && len(listings) == 0 {
		return seen
	}
	rules, err := p.listed(listings)
	switch {
	case err != nil:
		seen.Unfinished = err
	case len(problems) > 0:
		seen.BehindCache = &rules
	default:
		seen.Rules = rules
	}
	return seen
}

func (p Process) listed(listings []SudoListing) (SudoRules, error) {
	if len(listings) == 0 {
		return SudoRules{}, nil
	}
	docker, err := p.dockerMember()
	if err != nil {
		return SudoRules{}, fmt.Errorf("the account's groups could not be read: %w", err)
	}
	slices.SortFunc(listings, func(a, b SudoListing) int { return strings.Compare(a.Program, b.Program) })
	return SudoRules{Listings: listings, Docker: docker}, nil
}

func (p Process) dockerMember() (bool, error) {
	if p.Docker != nil {
		return p.Docker()
	}
	group, err := user.LookupGroup("docker")
	if unknown := user.UnknownGroupError(""); errors.As(err, &unknown) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	held, err := os.Getgroups()
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(append(held, os.Getgid()), func(id int) bool { return strconv.Itoa(id) == group.Gid }) {
		return true, nil
	}
	me, err := user.Current()
	if err != nil {
		return false, err
	}
	ids, err := me.GroupIds()
	return slices.Contains(ids, group.Gid), err
}

var (
	defaultsNoPassword = regexp.MustCompile(`(?:^|[\s,])!\s*authenticate(?:$|[\s,])`)
	defaultsExempt     = regexp.MustCompile(`(?:^|[\s,])exempt_group(?:$|[\s,=])`)
	defaultsSetenv     = regexp.MustCompile(`(?:^|[\s,])setenv(?:$|[\s,])`)
	defaultsKeepAll    = regexp.MustCompile(`(?:^|[\s,])!\s*env_reset(?:$|[\s,])`)
	defaultsNoCheck    = regexp.MustCompile(`(?:^|[\s,])!\s*(?:env_delete|env_check|secure_path)(?:$|[\s,=])`)
	defaultsKept       = regexp.MustCompile(`env_(?:keep|check)\s*\+?=\s*(?:"([^"]*)"|(\S+))`)
	defaultsSecurePath = regexp.MustCompile(`(?:^|[\s,])secure_path\s*=\s*(?:"([^"]*)"|([^\s,]+))`)
)

func (p Process) judgeListing(bin, text string) (SudoListing, string) {
	bare := bareDefaults(text)
	switch {
	case defaultsNoPassword.MatchString(bare):
		return SudoListing{}, "a `!authenticate` default lets commands run without a password"
	case defaultsExempt.MatchString(bare):
		return SudoListing{}, "an `exempt_group` default lets a group run commands without a password"
	case !strings.Contains(text, "NOPASSWD"):
		return SudoListing{}, ""
	}
	program, err := filepath.EvalSymlinks(bin)
	if err != nil {
		program = bin
	}
	listing, err := parseSudoListing(program, text)
	if err != nil {
		return SudoListing{}, err.Error()
	}
	if !slices.ContainsFunc(listing.Rules, func(r SudoRule) bool { return r.Passwordless }) {
		if passwordlessSudoListing(text) {
			return SudoListing{}, errUnreadListing.Error()
		}
		return listing, ""
	}
	if reason := p.wideDefaults(listing.Defaults); reason != "" {
		return SudoListing{}, reason
	}
	for _, rule := range listing.Rules {
		if !rule.Passwordless {
			continue
		}
		if reason := p.wideRule(rule); reason != "" {
			return SudoListing{}, fmt.Sprintf("`%s` %s", rule, reason)
		}
	}
	return listing, ""
}

func bareDefaults(text string) string {
	return sudoQuoted.ReplaceAllString(sudoEscaped.ReplaceAllString(text, "_"), "_")
}

func (p Process) wideDefaults(defaults []string) string {
	bare := bareDefaults(strings.Join(defaults, "\n"))
	switch {
	case defaultsSetenv.MatchString(bare):
		return "a `setenv` default lets the caller choose the environment of a command that runs as root"
	case defaultsKeepAll.MatchString(bare), defaultsNoCheck.MatchString(bare):
		return "the defaults keep the caller's environment for a command that runs as root"
	}
	securePath := ""
	for _, line := range defaults {
		unescaped := strings.ReplaceAll(line, `\`, "")
		for _, kept := range defaultsKept.FindAllStringSubmatch(unescaped, -1) {
			for _, name := range strings.Fields(kept[1] + kept[2]) {
				if wideVariable(strings.Trim(name, `",`)) && (steersPrograms(name) || !strings.HasPrefix(line, "Defaults")) {
					return fmt.Sprintf("the defaults keep the caller's `%s` for a command that runs as root", name)
				}
			}
		}
		if strings.HasPrefix(line, "Defaults") {
			if defaultsSecurePath.MatchString(unescaped) {
				return "a `secure_path` default is set for some commands only"
			}
			continue
		}
		for _, found := range defaultsSecurePath.FindAllStringSubmatch(unescaped, -1) {
			securePath = found[1] + found[2]
		}
	}
	if securePath == "" {
		return "no `secure_path` default is set, so the caller chooses which programs a command that runs as root finds"
	}
	for _, dir := range filepath.SplitList(securePath) {
		if err := p.ownedByRoot(dir); err != nil {
			return fmt.Sprintf("its `secure_path` has a directory that others than root can change: %v", err)
		}
	}
	return ""
}

var (
	loaderVariables = []string{"LD_", "DYLD_", "PYTHON", "PERL", "RUBY", "NODE_", "BASH", "GCONV_PATH", "SHELLOPTS", "PS4", "IFS", "ENV", "PATH", "JAVA_", "_JAVA_", "JDK_JAVA_", "LUA_", "GIT_", "GLIBC_"}
	editorVariables = []string{"EDITOR", "VISUAL", "SUDO_EDITOR", "PAGER", "SYSTEMD_", "LESS", "BROWSER"}
)

func steersPrograms(name string) bool { return matchesVariable(name, loaderVariables) }

func wideVariable(name string) bool {
	return steersPrograms(name) || matchesVariable(name, editorVariables)
}

func matchesVariable(name string, known []string) bool {
	prefix, _, _ := strings.Cut(name, "=")
	prefix, _, wild := strings.Cut(prefix, "*")
	for _, variable := range known {
		group := strings.HasSuffix(variable, "_") || variable == "PYTHON" || variable == "PERL" || variable == "RUBY" || variable == "BASH" || variable == "LESS"
		if prefix == variable || group && strings.HasPrefix(prefix, variable) || wild && strings.HasPrefix(variable, prefix) {
			return true
		}
	}
	return false
}

var (
	versionSuffix = regexp.MustCompile(`[-0-9.]+$`)

	alwaysRoot = strings.Fields(`
		sh bash dash zsh fish ksh mksh csh tcsh ash busybox toybox nu pwsh elvish
		su sudo sudoedit doas pkexec run0 runuser setpriv visudo vipw vigr passwd chpasswd usermod useradd gpasswd dscl
		env nice ionice nohup timeout time stdbuf setsid flock watch strace ltrace gdb lldb script expect screen tmux xargs find parallel
		nsenter unshare chroot systemd-run systemd-nspawn bwrap firejail capsh taskset chrt start-stop-daemon at batch crontab logrotate
		python perl ruby node nodejs deno bun lua luajit php tclsh wish awk gawk mawk nawk java jshell Rscript osascript swift go make cmake ninja gcc cc g++ clang ld ld.so ld-linux
		vi vim vim.basic nvim nano emacs ed ex view pico micro helix hx code
		less more most man journalctl git ssh scp sftp rsync ftp telnet nc ncat netcat socat nmap tcpdump openssl
		insmod modprobe kexec dmsetup debugfs`)

	rootWhenOpen = strings.Fields(`
		tee cp mv ln dd install rm cat head tail sort sed cut tac truncate touch mkdir chmod chown chgrp chattr setfacl setcap
		tar bsdtar cpio zip unzip gzip gunzip xz zstd 7z curl wget aria2c
		apt apt-get aptitude dpkg dnf yum rpm zypper pacman yay paru makepkg emerge apk nix nix-env snap flatpak brew port pip pipx npm pnpm yarn gem cargo
		systemctl service launchctl loginctl machinectl mount umount losetup fdisk parted mkfs docker podman nerdctl ctr lxc lxd incus kubectl virsh qemu-system-x86_64
		sysctl update-alternatives ldconfig depmod udevadm dbus-send busctl gdbus defaults installer softwareupdate`)
)

func namesProgram(names []string, program string) bool {
	base := path.Base(program)
	if strings.HasPrefix(base, "ld-") || strings.HasPrefix(base, "ld.so") {
		return true
	}
	return slices.Contains(names, base) || slices.Contains(names, versionSuffix.ReplaceAllString(base, ""))
}

func (p Process) wideRule(rule SudoRule) string {
	command, negated := strings.CutPrefix(rule.Command, "!")
	if negated {
		return ""
	}
	if command == "ALL" {
		return "lets any command run without a password"
	}
	if slices.Contains(rule.Tags, "SETENV") {
		return "lets the caller choose the environment of a command that runs as root"
	}
	program, arguments, given := strings.Cut(command, " ")
	if !sudoPathOnly.MatchString(program) || path.Clean(program) != program {
		return "does not name one program by its exact path"
	}
	if given && (strings.HasPrefix(arguments, "^") != strings.HasSuffix(arguments, "$")) {
		return "has arguments whose form can't be read with certainty"
	}
	names := []string{program}
	if real, err := filepath.EvalSymlinks(program); err == nil {
		names = append(names, real)
	}
	open := !given || strings.HasPrefix(arguments, "^") || strings.ContainsAny(arguments, "*?[")
	for _, name := range names {
		if namesProgram(alwaysRoot, name) {
			return "runs a program that can start any other as root"
		}
		if open && namesProgram(rootWhenOpen, name) {
			return "runs a program that can take over the system, with arguments the caller chooses"
		}
	}
	if err := p.ownedByRoot(program); err != nil {
		return fmt.Sprintf("runs a program that others than root can change: %v", err)
	}
	return ""
}

func (p Process) ownedByRoot(name string) error {
	if p.OwnedByRoot != nil {
		return p.OwnedByRoot(name)
	}
	return ownedByRoot(name)
}
