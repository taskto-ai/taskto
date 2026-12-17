package cliworker

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winproc"
	"taskto.ai/taskto/internal/winsec"
)

type WindowsNode struct {
	State   string
	Program string
	Relay   ToolRelay
	Record  func(string) error
	Abort   func()
	Grace   time.Duration
}

type windowsWork struct {
	WindowsNode
	policy winsec.Private
}

func (c WindowsNode) Open(a cliowner.Account) (*Worker, http.Handler, error) {
	token := windows.GetCurrentProcessToken()
	if !a.Valid() || c.Record == nil || c.Abort == nil || privcheck.Ordinary(token) != nil {
		return nil, nil, ErrNodeState
	}
	owner, err := winsec.UserSID(token)
	if err != nil {
		return nil, nil, ErrNodeState
	}
	d := windowsWork{c, winsec.Private{Owner: owner}}
	if d.policy.CheckDir(c.State) != nil {
		return nil, nil, ErrNodeState
	}
	key := sha256.Sum256([]byte(strconv.FormatInt(a.User, 10) + "/" + a.Identity))
	if d.State, err = d.directory("work", hex.EncodeToString(key[:])); err != nil {
		return nil, nil, err
	}
	if c.Grace <= 0 {
		c.Grace = defaultGrace
	}
	ns := &nodeState{
		bound: &nodePair{User: a.User, Identity: a.Identity}, now: time.Now, timer: realTimer, grace: c.Grace,
		relay: c.Relay, tombs: map[tombKey]time.Time{}, openWork: d.conversation, denied: c.State,
	}
	w := &Worker{
		cfg: Config{Bins: map[CLI]string{Claude: c.Program}, MaxTurns: nodeMaxTurns, MaxTurnsPerUser: nodeMaxTurns, Keep: 15 * time.Minute, AskTimeout: 20 * time.Minute,
			Node: &NodeMode{Trust: func(bin string) string {
				if winsec.WithProgram(bin, owner, func() error { return nil }) != nil {
					return ""
				}
				return bin
			}}},
		node: ns, accounts: map[string]accountRecord{a.Identity: {User: a.User, Home: firstHome}},
		turns: map[string]*Turn{}, perUser: map[string]int{}, freed: make(chan struct{}),
	}
	ns.run = func(ctx context.Context, t *Turn, bin string) Event { return d.run(ctx, w, t, bin) }
	d.mountFiles(w)
	h, err := NewNodeHandler(w, a)
	return w, h, err
}

func (d windowsWork) directory(parts ...string) (string, error) {
	dir := d.State
	for _, part := range parts {
		dir = filepath.Join(dir, part)
		if d.policy.EnsureDir(dir) != nil {
			return "", errNodeDir
		}
	}
	return dir, nil
}

func (d windowsWork) conversation(id int64) (*os.File, string, error) {
	dir, err := d.directory("c" + strconv.FormatInt(id, 10))
	if err != nil {
		return nil, "", err
	}
	f, err := d.policy.OpenWorkDir(dir)
	if err != nil {
		return nil, "", errNodeDir
	}
	return f, dir, nil
}

func (d windowsWork) command(t *Turn, bin string) (winproc.Command, error) {
	spec := t.spec
	if spec.CLI != Claude || spec.Permissions == AllowAll || strings.HasPrefix(spec.Model, "-") || strings.HasPrefix(spec.Session, "-") {
		return winproc.Command{}, ErrUnavailable
	}
	config, err := d.directory("cli", "claude"+string(spec.Slot))
	if err != nil {
		return winproc.Command{}, err
	}
	temp, err := d.directory("tmp", rand.Text())
	if err != nil {
		return winproc.Command{}, err
	}
	c := winproc.Command{
		Environment: winproc.Environment{Program: bin, ConfigKey: "CLAUDE_CONFIG_DIR", Config: config, Temp: temp},
		Dir:         t.dir, Limits: winproc.Limits{Processes: 64, Memory: 2 << 30},
		Args: append(turnCommand(spec).args, "--input-format", "stream-json", "--permission-prompt-tool", "stdio"),
	}
	if spec.Tools != nil {
		b, err := json.Marshal(map[string]any{"mcpServers": map[string]any{toolsServer: map[string]any{"type": "http", "url": spec.Tools.URL, "headers": map[string]string{"Authorization": toolsHeader}}}})
		if err != nil {
			return winproc.Command{}, err
		}
		for i, arg := range c.Args {
			if arg == toolsFilePlaceholder {
				c.Args[i] = string(b)
			}
		}
		c.LocalRelayToken = spec.Tools.Token
	}
	return c, nil
}

func (d windowsWork) run(ctx context.Context, w *Worker, t *Turn, bin string) Event {
	failed := Event{Status: StatusFailed, Text: "the CLI exchange failed"}
	c, err := d.command(t, bin)
	if err != nil {
		return failed
	}
	defer func() { _ = d.policy.RemoveWork(c.Temp, true) }()
	if ctx.Err() != nil || t.isStopping() || d.Record("turn-start") != nil {
		return failed
	}
	var answer string
	err = c.Exchange(ctx, func(live context.Context, send io.Writer, receive io.Reader) error {
		var streamErr error
		answer, streamErr = w.claudeStream(live, t, send, receive, d.Record)
		return streamErr
	})
	if errors.Is(err, winproc.ErrCleanup) {
		d.Abort()
		w.Revoke()
		return failed
	}
	switch {
	case ctx.Err() != nil:
		_ = d.Record("turn-stopped")
		if errors.Is(ctx.Err(), context.Canceled) {
			return Event{Status: StatusStopped, Text: "stopped"}
		}
	case err != nil:
		_ = d.Record("turn-failed")
	case d.Record("turn-finished") == nil:
		return Event{Status: StatusOK, Text: answer}
	}
	return failed
}
