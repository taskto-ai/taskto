package nodes

import "os"

const systemdRun = "/usr/bin/systemd-run"

func scopeProgram() string {
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		return ""
	}
	if info, err := os.Stat(systemdRun); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return systemdRun
}

const scopeRequired = true
