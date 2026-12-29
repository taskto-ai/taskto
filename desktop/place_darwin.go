package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/nodes/update"
)

const (
	bundleID      = "ai.taskto.desktop"
	bundleProgram = "Contents/MacOS/taskto-desktop"
	bundleNode    = "Contents/MacOS/taskto"
	stagedBundle  = ".taskto-desktop-update"
	toolWait      = 2 * time.Minute
)

func findPlace(self string, _ func(string) string) place {
	bundle, found := strings.CutSuffix(self, "/"+bundleProgram)
	if !found || filepath.Ext(bundle) != ".app" {
		return place{}
	}
	at := place{kind: update.AppDmg, target: bundle}
	var volume unix.Statfs_t
	switch {
	case strings.Contains(bundle, "/AppTranslocation/"):
		at.problem = reasonTranslocated
	case unix.Statfs(bundle, &volume) == nil && volume.Flags&unix.MNT_RDONLY != 0:
		at.problem = reasonDiskImage
	case unix.Access(filepath.Dir(bundle), unix.W_OK|unix.X_OK) != nil || unix.Access(bundle, unix.W_OK) != nil:
		at.problem = reasonNotWritable
	}
	return at
}

type systemPlatform struct{}

func stagingFor(target string) string { return filepath.Join(filepath.Dir(target), stagedBundle) }

func tool(ctx context.Context, program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, toolWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = outputWait
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", filepath.Base(program), errors.Join(err, ctx.Err()), strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func prepareUpdate(ctx context.Context, j journal, folder updateFolder) error {
	defer func() { _ = os.RemoveAll(stagingFor(j.Target)) }()
	return unpack(ctx, j, folder)
}

func unpack(ctx context.Context, j journal, folder updateFolder) error {
	staged := stagingFor(j.Target)
	if err := os.RemoveAll(staged); err != nil {
		return errors.Join(reasonNotWritable, err)
	}
	if err := withImage(ctx, folder.pack(j.Kind), folder.path("mount"), func(mount string) error {
		if _, err := tool(ctx, "/usr/bin/ditto", filepath.Join(mount, "taskto.app"), staged); err != nil {
			return errors.Join(reasonDisk, err)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := checkBundle(ctx, staged, j.Target); err != nil {
		return err
	}
	if found, err := readVersion(staged); err != nil {
		return errors.Join(reasonTool, err)
	} else if found != j.To {
		return reasonPackage
	}
	for _, program := range []string{bundleProgram, bundleNode} {
		if err := saysVersion(ctx, filepath.Join(staged, program), j.To); err != nil {
			return err
		}
	}
	return nil
}

func withImage(ctx context.Context, image, mount string, use func(mount string) error) error {
	if err := os.MkdirAll(mount, 0o700); err != nil {
		return err
	}
	detachImage(mount)
	defer detachImage(mount)
	if _, err := tool(ctx, "/usr/bin/hdiutil", "attach", "-quiet", "-nobrowse", "-readonly", "-mountpoint", mount, image); err != nil {
		return errors.Join(reasonTool, err)
	}
	return use(mount)
}

func mounted(path string) bool {
	var here, above unix.Stat_t
	return unix.Lstat(path, &here) == nil && unix.Lstat(filepath.Dir(path), &above) == nil && here.Dev != above.Dev
}

func detachImage(mount string) {
	for _, how := range []string{"-quiet", "-force"} {
		if !mounted(mount) {
			return
		}
		if _, err := tool(context.Background(), "/usr/bin/hdiutil", "detach", how, mount); err != nil {
			log.Printf("update: %v", err)
		}
	}
}

var signedBy = regexp.MustCompile(`(?m)^(Identifier|TeamIdentifier)=(.*)$`)

func signature(ctx context.Context, bundle string) (identifier, team string, err error) {
	out, err := tool(ctx, "/usr/bin/codesign", "-d", "--verbose=4", bundle)
	if err != nil {
		return "", "", err
	}
	identifier, team = readSignature(out)
	return identifier, team, nil
}

func readSignature(details string) (identifier, team string) {
	for _, found := range signedBy.FindAllStringSubmatch(details, -1) {
		if found[1] == "Identifier" {
			identifier = found[2]
		} else if found[2] != "not set" {
			team = found[2]
		}
	}
	return identifier, team
}

const codesignRefuses = 1

func checkBundle(ctx context.Context, staged, running string) error {
	if _, err := tool(ctx, "/usr/bin/codesign", "--verify", "--strict", "--deep", staged); err != nil {
		if failure, ok := errors.AsType[*exec.ExitError](err); ok && failure.ExitCode() == codesignRefuses {
			return errors.Join(reasonPackage, err)
		}
		return errors.Join(reasonTool, err)
	}
	identifier, team, err := signature(ctx, staged)
	if err != nil {
		return errors.Join(reasonTool, err)
	}
	_, mine, err := signature(ctx, running)
	if err != nil {
		return errors.Join(reasonTool, err)
	}
	if identifier != bundleID || mine != "" && team != mine {
		return errors.Join(reasonPackage, errors.New("the new app is signed by someone else"))
	}
	return nil
}

func readVersion(bundle string) (string, error) {
	out, err := tool(context.Background(), "/usr/bin/plutil", "-extract", "TasktoVersion", "raw", filepath.Join(bundle, "Contents", "Info.plist"))
	return strings.TrimSpace(out), err
}

func bundleVersion(bundle string) string {
	found, _ := readVersion(bundle)
	return found
}

func swapBundles(target string) error {
	return unix.RenameatxNp(unix.AT_FDCWD, stagingFor(target), unix.AT_FDCWD, target, unix.RENAME_SWAP)
}

func (systemPlatform) replace(j journal, folder updateFolder) error {
	if err := unpack(context.Background(), j, folder); err != nil {
		return err
	}
	return swapBundles(j.Target)
}

func (systemPlatform) restore(j journal, _ updateFolder) error {
	if bundleVersion(j.Target) == j.From {
		return nil
	}
	if bundleVersion(stagingFor(j.Target)) != j.From {
		return errors.New("the earlier app is not there")
	}
	return swapBundles(j.Target)
}

func (systemPlatform) launch(j journal, _ io.Writer) (launched, error) {
	output := updateLog(j)
	cmd := exec.CommandContext(context.Background(), "/usr/bin/open", append([]string{"-n", "-W"}, append(output, j.Target)...)...)
	begun, err := launchDetached(cmd)
	begun.end = func() { endBundle(filepath.Join(j.Target, bundleProgram), begun.ended) }
	return begun, err
}

func startCommand(at place, self string) (string, []string) {
	if at.kind == "" {
		return self, nil
	}
	return "/usr/bin/open", []string{"-n", "-a", at.target}
}

func updateLog(journal) []string {
	config, err := os.UserConfigDir()
	if err != nil {
		return nil
	}
	path := updatesIn(filepath.Join(config, "taskto-desktop")).path("app.log")
	return []string{"--stdout", path, "--stderr", path}
}

func endBundle(program string, ended <-chan struct{}) {
	for _, sent := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		for _, pid := range runningAs(program) {
			_ = syscall.Kill(pid, sent)
		}
		select {
		case <-ended:
			return
		case <-time.After(clientStopWait + windowStopWait):
		}
	}
}

func runningAs(program string) []int {
	out, err := tool(context.Background(), "/bin/ps", "-x", "-o", "pid=,comm=")
	if err != nil {
		return nil
	}
	var found []int
	for line := range strings.Lines(out) {
		number, name, _ := strings.Cut(strings.TrimSpace(line), " ")
		pid, err := strconv.Atoi(number)
		if err == nil && strings.TrimSpace(name) == program && pid != os.Getpid() {
			found = append(found, pid)
		}
	}
	return found
}

func (systemPlatform) settled(j journal, folder updateFolder) {
	_ = os.RemoveAll(stagingFor(j.Target))
	detachImage(folder.path("mount"))
	_ = os.Remove(folder.path("mount"))
}

func (systemPlatform) left() {}

func helperProgram(updateFolder) (string, error) { return os.Executable() }

func cleanEnvironment(env []string) []string { return env }
