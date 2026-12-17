package nodes

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/nodejobs"
	"taskto.ai/taskto/internal/winsec"
)

func newWindowsJobs(state string) (*nodejobs.Engine, error) {
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		return nil, err
	}
	root := filepath.Join(state, "jobs")
	if err := (winsec.Private{Owner: owner}).EnsureDir(root); err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	awake := NewAwake(true, func(string) {})
	return nodejobs.New(nodejobs.Config{Root: root, Exe: exe, Env: nodejobs.DefaultEnv(), Hold: awake.Hold})
}
