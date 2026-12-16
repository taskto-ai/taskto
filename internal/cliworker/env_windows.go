package cliworker

import (
	"os"
	"path/filepath"
	"strings"

	"taskto.ai/taskto/internal/winproc"
)

func baseEnv(dirs Dirs, path string) []string {
	dirsOnPath := append(winproc.FixedPath(os.Getenv), filepath.SplitList(path)...)
	return winproc.BuildEnv(os.Getenv, winproc.EnvSpec{Temp: dirs.Tmp, Path: dirsOnPath})
}

func envKey(name string) string { return strings.ToUpper(name) }

func helperEnv(path string) []string {
	return winproc.BuildEnv(os.Getenv, winproc.EnvSpec{Path: append(winproc.FixedPath(os.Getenv), filepath.SplitList(path)...)})
}
