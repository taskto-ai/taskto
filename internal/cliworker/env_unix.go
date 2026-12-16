//go:build !windows

package cliworker

func baseEnv(dirs Dirs, path string) []string {
	return []string{
		"PATH=" + path,
		"HOME=" + dirs.Home,
		"LANG=C.UTF-8",
		"TMPDIR=" + dirs.Tmp,
	}
}

func envKey(name string) string { return name }

func helperEnv(path string) []string { return []string{"PATH=" + path} }
