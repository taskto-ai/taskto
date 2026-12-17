//go:build linux || darwin

package nodes

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/nodejobs"
)

func (c NodeCLIConfig) newJobs(dirs []string) (*nodejobs.Engine, error) {
	exe := c.JobsExe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return nil, err
		}
	}
	scope := c.JobsScope
	if scope == "" {
		scope = scopeProgram()
	}
	return nodejobs.New(nodejobs.Config{
		Root:      filepath.Join(c.State, "jobs"),
		Exe:       exe,
		Env:       jobEnvironment(dirs),
		KeepAwake: c.Awake.Enabled(),
		Scope:     scope,
		NeedScope: scopeRequired,
	})
}

func jobEnvironment(dirs []string) []string {
	env := nodejobs.DefaultEnv()
	for i, kv := range env {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			parts := strings.Split(path, string(os.PathListSeparator))
			for _, dir := range dirs {
				if !slices.Contains(parts, dir) {
					parts = append(parts, dir)
				}
			}
			env[i] = "PATH=" + strings.Join(parts, string(os.PathListSeparator))
			return env
		}
	}
	return append(env, "PATH="+strings.Join(dirs, string(os.PathListSeparator)))
}
