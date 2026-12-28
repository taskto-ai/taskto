package cliworker

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	versionWait  = 2 * time.Second
	versionCache = 60 * time.Second
)

type versionState struct {
	mu   sync.Mutex
	at   time.Time
	clis map[CLI]NodeCLI
}

func (w *Worker) NodeHealth() (NodeHealth, error) {
	ns := w.node
	if ns == nil {
		return NodeHealth{}, ErrNotNode
	}
	return NodeHealth{Boot: ns.boot, AllowUnprompted: ns.allow && !ns.refuse.Restricted(), CLIs: w.cliVersions()}, nil
}

func (w *Worker) cliVersions() map[CLI]NodeCLI {
	v := &w.node.versions
	v.mu.Lock()
	defer v.mu.Unlock()
	if w.node.now().Sub(v.at) >= versionCache {
		found := map[CLI]NodeCLI{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, cli := range CLIs {
			bin := w.bin(cli)
			wg.Add(1)
			go func() {
				defer wg.Done()
				var info NodeCLI
				if _, err := os.Stat(bin); bin != "" && err == nil && w.bin(cli) == bin {
					info = NodeCLI{Found: true, Version: w.probeVersion(cli, bin)}
				}
				mu.Lock()
				found[cli] = info
				mu.Unlock()
			}()
		}
		wg.Wait()
		v.clis, v.at = found, w.node.now()
	}
	out := make(map[CLI]NodeCLI, len(v.clis))
	for cli, info := range v.clis {
		out[cli] = info
	}
	return out
}

func (w *Worker) probeVersion(cli CLI, bin string) string {
	header, err := json.Marshal(helperRequest{Op: "version", LayoutRoot: w.cfg.Layout.Root, CLI: cli, Bin: bin, Path: w.cfg.Path, HeldBin: w.heldPrograms()})
	if err != nil {
		return ""
	}
	cmd := w.helperProcess()
	cmd.WaitDelay = 300 * time.Millisecond
	cmd.Stdin = bytes.NewReader(append(header, '\n'))
	out := &tailBuffer{max: 4 << 10}
	cmd.Stdout = out
	if err := cmd.Start(); err != nil {
		return ""
	}
	pgid := cmd.Process.Pid
	timeout := time.AfterFunc(versionWait, func() { _ = signalGroup(pgid, sigKill) })
	defer timeout.Stop()
	err = cmd.Wait()
	_ = signalGroup(cmd.Process.Pid, sigKill)
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return ""
	}
	return versionOf(out.String())
}

func versionOf(output string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
	var b strings.Builder
	for _, r := range line {
		if r >= 0x20 && r < 0x7f {
			b.WriteRune(r)
		}
	}
	text := strings.TrimSpace(b.String())
	if !strings.ContainsAny(text, "0123456789") {
		return ""
	}
	return cut(text, maxVersionText)
}

func runVersion(req helperRequest) error {
	if !req.CLI.OnComputer() || !filepath.IsAbs(req.LayoutRoot) || !filepath.IsAbs(req.Bin) {
		return errors.New("invalid request")
	}
	if err := unprivileged(req); err != nil {
		return err
	}
	home := filepath.Join(req.LayoutRoot, ".probe")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	if err := os.Chdir(home); err != nil {
		return err
	}
	prog, err := chooseProgram(req)
	if err != nil {
		return err
	}
	defer prog.close()
	if err := watchParent(); err != nil {
		return errors.New("watching the parent failed")
	}
	return prog.exec([]string{prog.name, "--version"}, []string{"PATH=" + req.Path, "HOME=" + home})
}
