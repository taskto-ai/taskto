package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/nodes/update"
)

const debPrograms = "/usr/lib/taskto-desktop"

var imageVariables = []string{"APPIMAGE", "APPDIR", "ARGV0", "OWD"}

func findPlace(self string, env func(string) string) place {
	if filepath.Dir(self) == debPrograms {
		return place{kind: update.AppDeb, target: self}
	}
	image, mounted := env("APPIMAGE"), env("APPDIR")
	if !filepath.IsAbs(image) || !filepath.IsAbs(mounted) || !strings.HasPrefix(self, filepath.Clean(mounted)+"/") {
		return place{}
	}
	target, err := filepath.EvalSymlinks(image)
	if err != nil {
		return place{kind: update.AppImage, target: image, problem: reasonNotWritable}
	}
	found := place{kind: update.AppImage, target: target}
	if unix.Access(filepath.Dir(target), unix.W_OK|unix.X_OK) != nil {
		found.problem = reasonNotWritable
	}
	return found
}

type systemPlatform struct{}

func prepareUpdate(ctx context.Context, j journal, folder updateFolder) error {
	if err := saysVersion(ctx, folder.pack(j.Kind), j.To); err != nil {
		return err
	}
	if err := copyFile(j.Target, folder.previous(), 0o700); err != nil {
		return errors.Join(reasonDisk, err)
	}
	return nil
}

func (systemPlatform) replace(j journal, folder updateFolder) error {
	info, err := os.Stat(j.Target)
	if err != nil {
		return err
	}
	return putInPlace(folder.pack(j.Kind), j.Target, info.Mode().Perm()|0o100)
}

func (systemPlatform) restore(j journal, folder updateFolder) error {
	if j.Phase == phasePrepared {
		return nil
	}
	mode := os.FileMode(0o755)
	if info, err := os.Stat(j.Target); err == nil {
		mode = info.Mode().Perm() | 0o100
	}
	if same, err := sameFile(j.Target, folder.previous()); err == nil && same {
		return nil
	}
	return putInPlace(folder.previous(), j.Target, mode)
}

func cleanEnvironment(env []string) []string {
	extracted := false
	clean := slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		name, value, _ := strings.Cut(entry, "=")
		extracted = extracted || name == "APPDIR" && strings.HasPrefix(filepath.Base(value), "appimage_extracted_")
		return slices.Contains(imageVariables, name)
	})
	if extracted {
		clean = append(clean, "APPIMAGE_EXTRACT_AND_RUN=1")
	}
	return clean
}

func (systemPlatform) launch(j journal, output io.Writer) (launched, error) {
	cmd := exec.CommandContext(context.Background(), j.Target)
	cmd.Env, cmd.Stdout, cmd.Stderr = cleanEnvironment(os.Environ()), output, output
	cmd.Dir = filepath.Dir(j.Target)
	return launchDetached(cmd)
}

func startCommand(at place, self string) (string, []string) {
	if at.kind == update.AppImage {
		return at.target, nil
	}
	return self, nil
}

func (systemPlatform) settled(journal, updateFolder) {}

func (systemPlatform) left() {}

func helperProgram(folder updateFolder) (string, error) { return copyOfSelf(folder) }
