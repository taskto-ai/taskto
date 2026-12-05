package config

import (
	"os"
	"path/filepath"
)

func ResolveSocketPath(path string) string {
	if !filepath.IsAbs(path) {
		wd, err := os.Getwd()
		if err != nil {
			return filepath.Clean(path)
		}
		path = wd + string(filepath.Separator) + path
	}
	dir, file := filepath.Split(path)
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.Join(resolved, file)
}

func HomeSocketBeside(proxy string) string {
	dir, _ := filepath.Split(proxy)
	return dir + HomeSocketName
}
