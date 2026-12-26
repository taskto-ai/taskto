package cliworker

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodejobs"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winproc"
	"taskto.ai/taskto/internal/winsec"
)

type WindowsNode struct {
	State   string
	Program string
	Codex   string
	Grok    string
	Helper  string
	Relay   ToolRelay
	Record  func(string) error
	Abort   func()
	Grace   time.Duration
	Jobs    *nodejobs.Engine
	Refuse  nodeactivity.Holding
	Hold    func() func()
}

type windowsWork struct {
	WindowsNode
	policy  winsec.Private
	root    string
	approve []string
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
	d := &windowsWork{WindowsNode: c, policy: winsec.Private{Owner: owner}, root: c.State}
	if d.policy.CheckDir(c.State) != nil {
		return nil, nil, ErrNodeState
	}
	if d.State, err = d.directory("work", windowsWorkName(a)); err != nil {
		return nil, nil, err
	}
	if c.Grace <= 0 {
		c.Grace = defaultGrace
	}
	ns := &nodeState{
		bound: &nodePair{User: a.User, Identity: a.Identity}, now: time.Now, timer: realTimer, grace: c.Grace,
		relay: c.Relay, tombs: map[tombKey]time.Time{}, openWork: d.conversation, denied: c.State, jobs: c.Jobs, refuse: c.Refuse, hold: c.Hold, record: c.Record,
	}
	ns.loadEnded(endedStore{
		read:  func() ([]byte, error) { return d.readState(endedTurnsName, maxEndedBytes) },
		write: func(data []byte) error { return d.policy.Replace(c.State, endedTurnsName, data) },
	})
	w := &Worker{
		cfg: Config{Bins: map[CLI]string{Claude: c.Program}, MaxTurns: nodeMaxTurns, MaxTurnsPerUser: nodeMaxTurns, Keep: 15 * time.Minute, AskTimeout: 20 * time.Minute,
			Node: &NodeMode{Trust: func(bin string) string {
				if winsec.WithProgram(bin, owner, func() error { return nil }) != nil {
					return ""
				}
				return bin
			}}},
		node: ns, accounts: map[string]accountRecord{a.Identity: {User: a.User, Home: firstHome}},
		turns: map[string]*Turn{}, perUser: map[string]int{}, freed: make(chan struct{}), named: make(chan struct{}),
		logins: map[loginKey]*Login{}, loginRuns: map[*Login]struct{}{}, helpers: map[*helperRun]struct{}{},
		groups: map[int]groupRec{}, groupWait: defaultGroupWait,
	}
	ns.run = func(ctx context.Context, t *Turn, bin string) Event { return d.run(ctx, w, t, bin) }
	ns.login = func(ctx context.Context, l *Login, bin string) { d.login(ctx, w, l, bin) }
	ns.helper = func(ctx context.Context, req helperRequest, streams helperStreams) error {
		return d.helper(ctx, w, req, streams)
	}
	d.mountFiles(w)
	d.offerLineCLIs(w)
	h, err := NewNodeHandler(w, a)
	if err != nil {
		w.Close()
	}
	return w, h, err
}

func (d *windowsWork) readState(name string, limit int64) ([]byte, error) {
	f, err := d.policy.Open(d.root, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, limit+1))
}

func (d *windowsWork) directory(parts ...string) (string, error) {
	dir := d.State
	for _, part := range parts {
		dir = filepath.Join(dir, part)
		if d.policy.EnsureDir(dir) != nil {
			return "", errNodeDir
		}
	}
	return dir, nil
}

func (d *windowsWork) conversation(id int64) (*os.File, string, error) {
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

func (d *windowsWork) command(t *Turn, spec TurnSpec, bin string) (winproc.Command, error) {
	if !spec.CLI.OnComputer() || spec.Permissions == AllowAll || strings.HasPrefix(spec.Model, "-") || strings.HasPrefix(spec.Session, "-") {
		return winproc.Command{}, ErrUnavailable
	}
	if spec.CLI != Claude {
		return d.lineCommand(t, spec, bin)
	}
	c, err := d.slotCommand(spec.CLI, spec.Slot, bin, t.dir, append(turnCommand(spec).args, "--input-format", "stream-json", "--permission-prompt-tool", "stdio"))
	if err != nil {
		return winproc.Command{}, err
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

func (d *windowsWork) lineCommand(t *Turn, spec TurnSpec, bin string) (c winproc.Command, err error) {
	if len(d.approve) == 0 {
		return winproc.Command{}, ErrUnavailable
	}
	turn := turnCommand(spec)
	c, err = d.slotCommand(spec.CLI, spec.Slot, bin, t.dir, slices.Clone(turn.args))
	if err != nil {
		return winproc.Command{}, err
	}
	temp := c.Temp
	defer func() {
		if err != nil {
			_ = d.removeTemp(temp)
		}
	}()
	approve := append(slices.Clone(d.approve), string(spec.CLI))
	files, err := configFiles(spec.CLI, Overrides{}, "", nil, spec.Tools, approve, windowsHookLine)
	if err != nil {
		return winproc.Command{}, err
	}
	for _, f := range files {
		if d.policy.Replace(c.Config, f.name, f.data) != nil {
			return winproc.Command{}, errNodeDir
		}
	}
	if turn.promptFile {
		if d.policy.Replace(c.Temp, promptFileName, []byte(spec.Prompt)) != nil {
			return winproc.Command{}, errNodeDir
		}
		for i, arg := range c.Args {
			if arg == promptFilePlaceholder {
				c.Args[i] = filepath.Join(c.Temp, promptFileName)
			}
		}
	}
	if spec.Tools != nil {
		c.LocalRelayToken = spec.Tools.Token
	}
	return c, nil
}

func (d *windowsWork) slotCommand(cli CLI, slot Slot, bin, dir string, args []string) (winproc.Command, error) {
	key := configKeys[cli]
	if key == "" {
		return winproc.Command{}, ErrUnavailable
	}
	config, err := d.directory("cli", string(cli)+string(slot))
	if err != nil {
		return winproc.Command{}, err
	}
	temp, err := d.directory("tmp", rand.Text())
	if err != nil {
		return winproc.Command{}, err
	}
	return winproc.Command{
		Environment: winproc.Environment{Program: bin, ConfigKey: key, Config: config, Temp: temp},
		Dir:         dir, Limits: winproc.Limits{Processes: 64, Memory: 2 << 30}, Args: args,
	}, nil
}

const promptFileName = "prompt.txt"

var configKeys = map[CLI]string{Claude: "CLAUDE_CONFIG_DIR", Codex: "CODEX_HOME", Grok: "GROK_HOME"}

func (d *windowsWork) run(ctx context.Context, w *Worker, t *Turn, bin string) Event {
	if t.spec.CLI != Claude {
		return d.runLines(ctx, w, t, bin)
	}
	failed := Event{Status: StatusFailed, Text: "the CLI exchange failed"}
	c, err := d.command(t, t.spec, bin)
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
