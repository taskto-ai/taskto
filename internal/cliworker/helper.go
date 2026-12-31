package cliworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/browser"
)

const HelperArg = "cli-helper"

const KillAllArg = "kill-all"

const WatchArg = "watch-parent"

const promptFilePlaceholder = "{prompt-file}"

type helperRequest struct {
	Op           string            `json:"op"`
	LayoutRoot   string            `json:"layout_root"`
	Home         int64             `json:"home"`
	CLI          CLI               `json:"cli"`
	Slot         Slot              `json:"slot,omitempty"`
	Proxy        *Proxy            `json:"proxy,omitempty"`
	Tools        *Tools            `json:"tools,omitempty"`
	Bin          string            `json:"bin,omitempty"`
	Args         []string          `json:"args,omitempty"`
	Path         string            `json:"path,omitempty"`
	Overrides    Overrides         `json:"overrides,omitzero"`
	Conversation int64             `json:"conversation,omitempty"`
	Apart        bool              `json:"apart,omitempty"`
	PromptFile   bool              `json:"prompt_file,omitempty"`
	Sandbox      string            `json:"sandbox,omitempty"`
	After        int64             `json:"after,omitempty"`
	Thread       string            `json:"thread,omitempty"`
	Approve      []string          `json:"approve,omitempty"`
	Permissions  Permissions       `json:"permissions,omitempty"`
	AllowRoot    bool              `json:"allow_root,omitempty"`
	Browser      *browser.ProcSpec `json:"browser,omitempty"`
	HeldDir      bool              `json:"held_dir,omitempty"`
	Record       string            `json:"record,omitempty"`
	Probe        bool              `json:"probe,omitempty"`
	KeepTools    bool              `json:"keep_tools,omitempty"`
	KeepToolsURL string            `json:"keep_tools_url,omitempty"`
	HeldBin      bool              `json:"held_bin,omitempty"`
	ExpiryDir    string            `json:"expiry_dir,omitempty"`
	Expiry       Expiry            `json:"expiry"`
	FileLimits   *FileLimits       `json:"file_limits,omitempty"`
	Command      string            `json:"command,omitempty"`
}

func RunHelper() int {
	runtime.LockOSThread()
	if len(os.Args) > 2 && os.Args[2] == RouteArg {
		return RunRoute()
	}
	if len(os.Args) > 2 && os.Args[2] == KillAllArg {
		if err := runKillAll(); err != nil {
			fmt.Fprintln(os.Stderr, "cli-helper:", err)
			return 2
		}
		return 0
	}
	if len(os.Args) > 2 && os.Args[2] == WatchArg {
		return RunWatch()
	}
	if err := runHelper(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "cli-helper:", err)
		return 2
	}
	return 0
}

func runHelper(stdin *os.File, stdout io.Writer) error {
	line, err := readLine(stdin, 1<<20)
	if err != nil {
		return fmt.Errorf("reading the request: %w", err)
	}
	var req helperRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return fmt.Errorf("reading the request: %w", err)
	}
	if req.Op == "version" {
		return runVersion(req)
	}
	if req.Home < firstHome || req.Home >= maxHome || !filepath.IsAbs(req.LayoutRoot) {
		return errors.New("invalid request")
	}
	layout := Layout{Root: req.LayoutRoot}
	if strings.HasPrefix(req.Op, "browser") {
		return runBrowserOp(req, layout, stdout)
	}
	if req.Op == "precheck" {
		return runPrecheck(req, layout, stdout)
	}
	if strings.HasPrefix(req.Op, "files") {
		return runFilesOp(req, layout, stdin, stdout)
	}
	openCodeTurn := req.CLI == openCode && req.Op == "exec" && len(req.Args) == 1 &&
		req.Args[0] == "acp" && !req.Slot.Shared() && req.Conversation > 0
	openCodeStatus := req.CLI == openCode && req.Op == "exec" && !req.Slot.Shared() &&
		slices.Equal(req.Args, []string{"auth", "list", "--standalone", "--format", "json"})
	openCodeImport := req.CLI == openCode && req.Op == "exec" && !req.Slot.Shared() &&
		slices.Equal(req.Args, []string{"auth", "import", "--standalone"})
	openCodeReset := req.CLI == openCode && req.Op == "reset" && !req.Slot.Shared()
	if (!req.CLI.Valid() && !openCodeTurn && !openCodeStatus && !openCodeImport && !openCodeReset) || !req.Slot.Valid() {
		return errors.New("invalid request")
	}
	switch req.Op {
	case "rollout-size":
		f := openRollout(layout.Home(req.Home).ConfigOf(Codex, req.Slot), req.Thread)
		if f == nil {
			return json.NewEncoder(stdout).Encode(-1)
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(info.Size())
	case "limits":
		dirs := layout.Home(req.Home)
		return json.NewEncoder(stdout).Encode(codexLimitsAfter(dirs.ConfigOf(Codex, req.Slot), req.Thread, req.After))
	case "lastcall":
		dirs := layout.Home(req.Home)
		return json.NewEncoder(stdout).Encode(codexLastCall(dirs.ConfigOf(Codex, req.Slot), req.Thread))
	case "authfile":
		dirs := layout.Home(req.Home)
		info, err := os.Stat(filepath.Join(dirs.ConfigOf(req.CLI, req.Slot), credentials(req.CLI)))
		return json.NewEncoder(stdout).Encode(map[string]bool{"exists": err == nil && info.Mode().IsRegular() && info.Size() > 0})
	case "slot":
		_, err := os.Lstat(layout.Home(req.Home).ConfigOf(req.CLI, req.Slot))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return json.NewEncoder(stdout).Encode(map[string]bool{"exists": err == nil})
	case "reset":
		dir := layout.Home(req.Home).ConfigOf(req.CLI, req.Slot)
		_, statErr := os.Lstat(dir)
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		var err error
		if req.CLI != openCode {
			_, err = layout.Ensure(req.Home)
		}
		if err == nil {
			err = json.NewEncoder(stdout).Encode(map[string]bool{"removed": statErr == nil})
		}
		return err
	case "exec":
	default:
		return fmt.Errorf("unknown op %q", req.Op)
	}

	if err := unprivileged(req); err != nil {
		return err
	}
	dirs := layout.Home(req.Home)
	if !req.Probe {
		if dirs, err = layout.EnsureSlot(req.Home, req.CLI, req.Slot); err != nil {
			return err
		}
		cleanTmp(dirs.Tmp)
	}
	if req.Proxy.check(req.Slot) != nil {
		return errors.New("invalid proxy")
	}
	if req.Tools.check() != nil {
		return errors.New("invalid tools")
	}
	var settings *settingsHold
	if openCodeTurn {
		if settings, err = holdOpenCodeSettings(layout.Root, dirs.ConfigOf(openCode, req.Slot), dirs.Home, resetPauses{}); err != nil {
			return fmt.Errorf("clearing OpenCode's settings: %w", err)
		}
	}
	if !req.Probe {
		if err := prepare(req.CLI, req.Slot, dirs, req.Overrides, req.Sandbox, req.Proxy, req.Tools, keptTools{any: req.KeepTools, url: req.KeepToolsURL}, req.Approve); err != nil {
			return fmt.Errorf("writing the CLI's settings: %w", err)
		}
	}
	dir := dirs.Home
	if req.Conversation > 0 {
		dir = dirs.WorkDir(req.Conversation, req.Apart)
		if err := makeWorkDir(dir); err != nil {
			return err
		}
	}
	args := make([]string, len(req.Args))
	for i, a := range req.Args {
		args[i] = strings.ReplaceAll(a, toolsFilePlaceholder, filepath.Join(dirs.ConfigOf(req.CLI, req.Slot), toolsFile))
	}
	if req.PromptFile {
		tmp, err := os.MkdirTemp(dirs.Tmp, "turn-")
		if err != nil {
			return err
		}
		file := filepath.Join(tmp, "prompt.txt")
		prompt, err := io.ReadAll(io.LimitReader(stdin, maxPrompt+1))
		if err != nil {
			return err
		}
		if len(prompt) > maxPrompt {
			return errors.New("the prompt is over 96 KiB")
		}
		if err := os.WriteFile(file, prompt, 0o600); err != nil {
			return err
		}
		for i, a := range args {
			args[i] = strings.ReplaceAll(a, promptFilePlaceholder, file)
		}
		if err := closeStdin(); err != nil {
			return err
		}
	}
	if req.HeldDir {
		if err := chdirHeld(); err != nil {
			return err
		}
	} else if err := os.Chdir(dir); err != nil {
		return err
	}
	program, err := chooseProgram(req)
	if err != nil {
		return err
	}
	defer program.close()
	start := func() error {
		if err := watchParent(); err != nil {
			return fmt.Errorf("watching the parent: %w", err)
		}
		if err := publishRecord(req); err != nil {
			return fmt.Errorf("recording the process group: %w", err)
		}
		if err := closeInheritedOnExec(); err != nil {
			return err
		}
		return program.exec(append([]string{program.name}, args...), env(req.CLI, req.Slot, dirs, req.Path, req.Overrides, req.Proxy, req.Tools, req.Permissions))
	}
	if settings == nil {
		return start()
	}
	return settings.Exec(start)
}

type program struct {
	name string
	held *heldProgram
}

func chooseProgram(req helperRequest) (program, error) {
	if !req.HeldBin {
		bin, err := exec.LookPath(req.Bin)
		return program{name: bin}, err
	}
	held, err := openHeldProgram(req.Bin)
	if err != nil {
		return program{}, err
	}
	return program{name: req.Bin, held: held}, nil
}

func (p program) close() {
	if p.held != nil {
		p.held.close()
	}
}

func (p program) exec(argv, env []string) error {
	if p.held != nil {
		return p.held.exec(argv, env)
	}
	return execve(p.name, argv, env)
}

func chdirHeld() error {
	f := os.NewFile(uintptr(workFD), "work")
	defer f.Close()
	return f.Chdir()
}

func readLine(f *os.File, limit int) ([]byte, error) {
	var line []byte
	b := make([]byte, 1)
	for len(line) < limit {
		n, err := f.Read(b)
		if n == 1 {
			if b[0] == '\n' {
				return line, nil
			}
			line = append(line, b[0])
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, errors.New("request too long")
}

func cleanTmp(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && strings.HasPrefix(e.Name(), "turn-") && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

func credentials(cli CLI) string {
	if cli == Claude {
		return ".credentials.json"
	}
	return "auth.json"
}

func (w *Worker) helperCommand(acct account, req helperRequest) (*exec.Cmd, []byte, error) {
	w.helperLaunches.Add(1)
	if req.Op != "browser-purge" {
		w.mu.Lock()
		err := w.admissible(acct, "", "")
		w.mu.Unlock()
		if err != nil {
			return nil, nil, err
		}
	}
	w.helpersBuilt.Add(1)
	req.LayoutRoot, req.Home = w.cfg.Layout.Root, acct.home
	if req.Path == "" {
		req.Path = w.cfg.Path
	}
	req.Overrides = w.cfg.Overrides[req.CLI]
	req.Approve = w.approveCommand(req.CLI)
	req.AllowRoot = w.cfg.UnsafePrivileged
	req.HeldBin = w.heldPrograms()
	if w.cfg.Isolation != nil && req.Sandbox == "" {
		req.Sandbox = "danger-full-access"
	}
	header, err := json.Marshal(req)
	if err != nil {
		return nil, nil, err
	}
	cmd := w.helperProcess()
	if err := w.asUser(cmd, acct.home); err != nil {
		return nil, nil, err
	}
	return cmd, append(header, '\n'), nil
}

func (w *Worker) routeHelperCommand() *exec.Cmd {
	cmd := exec.CommandContext(context.Background(), w.cfg.Helper, HelperArg)
	cmd.Args = append(cmd.Args, RouteArg)
	return cmd
}

func (w *Worker) helperProcess() *exec.Cmd {
	cmd := exec.CommandContext(context.Background(), w.cfg.Helper, HelperArg)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=" + w.cfg.Path}
	newGroup(cmd)
	return cmd
}

func unprivileged(req helperRequest) error {
	if (os.Getuid() == 0 || os.Geteuid() == 0) && !req.AllowRoot {
		return errors.New("refusing to run an agent's program as root (docs/agent-safety.md)")
	}
	if err := noNewPrivs(); err != nil {
		return fmt.Errorf("setting no_new_privs: %w", err)
	}
	return nil
}
