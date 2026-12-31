package cliworker

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

type CLI string

const (
	Claude   CLI = "claude"
	Codex    CLI = "codex"
	Grok     CLI = "grok"
	openCode CLI = "opencode"
)

const OpenCode = openCode

var CLIs = []CLI{Claude, Codex, Grok}

var Binaries = []CLI{Claude, Codex, Grok, openCode, Antigravity}

func (c CLI) Valid() bool {
	switch c {
	case Claude, Codex, Grok, Antigravity:
		return true
	}
	return false
}

func (c CLI) OnComputer() bool { return c.Valid() && c != Antigravity }

func (c CLI) takesLoginCode() bool { return c == Claude || c == Antigravity }

func (c CLI) NeedsContainer() bool { return c == Antigravity }

func (c CLI) AsksFirst() bool { return c == Claude || c == Codex || c == Grok }

func (c CLI) Runs() bool { return c.Valid() || c == openCode }

func (c CLI) namesItsSession() bool { return c == Codex || c == openCode || c == Antigravity }

func (c CLI) Name() string {
	switch c {
	case Claude:
		return "Claude Code"
	case Codex:
		return "Codex"
	case Grok:
		return "Grok Build"
	case openCode:
		return "OpenCode"
	case Antigravity:
		return "Antigravity"
	}
	return string(c)
}

type Slot string

var slotPattern = regexp.MustCompile(`^([2-9]|s[1-9][0-9]{0,11})?$`)

func (s Slot) Valid() bool { return slotPattern.MatchString(string(s)) }

func (s Slot) Shared() bool { return strings.HasPrefix(string(s), "s") }

type EventType string

const (
	EventSession       EventType = "session"
	EventText          EventType = "text"
	EventThinking      EventType = "thinking"
	EventTool          EventType = "tool"
	EventUsage         EventType = "usage"
	EventNotice        EventType = "notice"
	EventPermission    EventType = "permission"
	EventLoginRequired EventType = "login_required"
	EventInterrupted   EventType = "interrupted"
	EventFiles         EventType = "files"
	EventReady         EventType = "ready"
	EventDone          EventType = "done"
)

type NoticeCode string

const (
	NoticeNodeReconnecting       NoticeCode = "node_reconnecting"
	NoticeAgentAntigravityDenied NoticeCode = "agent_antigravity_denied"
	NoticeAgentToolDenied        NoticeCode = "agent_tool_denied"
	NoticeBudgetExceeded         NoticeCode = "budget_exceeded"
	StoppedOnComputerCode        NoticeCode = "stopped_on_computer"
)

type Status string

const (
	StatusOK            Status = "ok"
	StatusFailed        Status = "failed"
	StatusLoginRequired Status = "login_required"
	StatusStopped       Status = "stopped"
)

type Event struct {
	ApprovalExpired bool          `json:"approval_expired,omitempty"`
	EffectsUnknown  bool          `json:"effects_unknown,omitempty"`
	Seq             int           `json:"seq"`
	Launch          int           `json:"launch,omitempty"`
	Type            EventType     `json:"type"`
	Text            string        `json:"text,omitempty"`
	Code            NoticeCode    `json:"code,omitempty"`
	Session         string        `json:"session,omitempty"`
	Tool            *Tool         `json:"tool,omitempty"`
	Permission      *Permission   `json:"permission,omitempty"`
	Tokens          *Tokens       `json:"tokens,omitempty"`
	Last            *Tokens       `json:"last,omitempty"`
	Model           string        `json:"model,omitempty"`
	Limits          []Limit       `json:"limits,omitempty"`
	Status          Status        `json:"status,omitempty"`
	Exit            *int          `json:"exit,omitempty"`
	Limited         bool          `json:"limited,omitempty"`
	Continue        bool          `json:"continue,omitempty"`
	Note            string        `json:"note,omitempty"`
	Files           *FilesSummary `json:"files,omitempty"`
}

type Tool struct {
	ID      string    `json:"id,omitempty"`
	Name    string    `json:"name"`
	Input   string    `json:"input,omitempty"`
	Status  string    `json:"status"`
	Output  string    `json:"output,omitempty"`
	Saved   *SavedApp `json:"saved,omitempty"`
	Changed *Changed  `json:"changed,omitempty"`
}

type SavedApp struct {
	Space     int64  `json:"space"`
	App       int64  `json:"app"`
	CreatedAt string `json:"created_at,omitempty"`
}

type Tokens struct {
	Input      int64  `json:"input"`
	Output     int64  `json:"output"`
	CacheRead  *int64 `json:"cache_read,omitempty"`
	CacheWrite *int64 `json:"cache_write,omitempty"`
}

func Count(n int64) *int64 { return &n }

func (t Tokens) Plus(o Tokens) Tokens {
	return Tokens{Input: saturatingAdd(t.Input, o.Input), Output: saturatingAdd(t.Output, o.Output), CacheRead: plusCount(t.CacheRead, o.CacheRead), CacheWrite: plusCount(t.CacheWrite, o.CacheWrite)}
}

func (t Tokens) Empty() bool {
	return t.Input == 0 && t.Output == 0 && zeroCount(t.CacheRead) && zeroCount(t.CacheWrite)
}

func zeroCount(n *int64) bool { return n == nil || *n == 0 }

func plusCount(a, b *int64) *int64 {
	if a == nil && b == nil {
		return nil
	}
	var x, y int64
	if a != nil {
		x = *a
	}
	if b != nil {
		y = *b
	}
	return Count(saturatingAdd(x, y))
}

func saturatingAdd(a, b int64) int64 {
	if a < 0 {
		a = 0
	}
	if b < 0 {
		b = 0
	}
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

type Limit struct {
	ObservedAt    string     `json:"observed_at,omitempty"`
	Plan          string     `json:"plan,omitempty"`
	Window        string     `json:"window"`
	UsedPercent   *float64   `json:"used_percent,omitempty"`
	WindowMinutes int        `json:"window_minutes,omitempty"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
	Status        string     `json:"status,omitempty"`
	Detail        string     `json:"detail,omitempty"`
}

func (l Limit) ReachedFor(cli CLI, model string) bool {
	if l.Status != "rejected" && (l.UsedPercent == nil || *l.UsedPercent < 100) {
		return false
	}
	if cli == Claude {
		switch l.Window {
		case "seven_day_opus":
			return model == "opus"
		case "seven_day_sonnet":
			return model == "sonnet"
		}
	}
	return true
}

type TurnSpec struct {
	ID           string      `json:"id"`
	User         int64       `json:"user"`
	Identity     string      `json:"identity"`
	Boot         string      `json:"boot,omitempty"`
	Installation string      `json:"installation,omitempty"`
	CLI          CLI         `json:"cli"`
	Slot         Slot        `json:"slot,omitempty"`
	Proxy        *Proxy      `json:"proxy,omitempty"`
	Tools        *Tools      `json:"tools,omitempty"`
	Model        string      `json:"model,omitempty"`
	Conversation int64       `json:"conversation"`
	Session      string      `json:"session,omitempty"`
	Resume       bool        `json:"resume,omitempty"`
	Prompt       string      `json:"prompt"`
	Permissions  Permissions `json:"permissions,omitempty"`
	Effort       Effort      `json:"effort,omitempty"`
	FreshPrompt  string      `json:"fresh_prompt,omitempty"`
	KeepToolsURL string      `json:"keep_tools_url,omitempty"`
	AwaitsStart  bool        `json:"awaits_start,omitempty"`
	NoFiles      bool        `json:"no_files,omitempty"`
	Unattended   bool        `json:"unattended,omitempty"`
}

type Proxy struct {
	URL   string `json:"url"`
	Token string `json:"token"`
	Model string `json:"model,omitempty"`
}

var proxyTokenPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{16,}$`)

type Tools struct {
	URL      string   `json:"url"`
	Token    string   `json:"token"`
	ReadOnly []string `json:"read_only,omitempty"`

	ServerAsks []string `json:"server_asks,omitempty"`
}

var toolNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func (t *Tools) check() error {
	if t == nil {
		return nil
	}
	u, err := url.Parse(t.URL)
	switch {
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return fmt.Errorf("invalid tools URL")
	case len(t.Token) > 1024 || !proxyTokenPattern.MatchString(t.Token):
		return fmt.Errorf("invalid tools token")
	case len(t.ReadOnly) > 200:
		return fmt.Errorf("too many read-only tools")
	case len(t.ServerAsks) > 200:
		return fmt.Errorf("too many tools the server asks about")
	}
	for _, name := range append(slices.Clone(t.ReadOnly), t.ServerAsks...) {
		if !toolNamePattern.MatchString(name) {
			return fmt.Errorf("invalid tool name")
		}
	}
	return nil
}

func (p *Proxy) check(slot Slot) error {
	if p == nil {
		if slot.Shared() {
			return fmt.Errorf("a shared account's turn needs the proxy")
		}
		return nil
	}
	u, err := url.Parse(p.URL)
	switch {
	case !slot.Shared():
		return fmt.Errorf("only a shared account's turn goes through the proxy")
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "":
		return fmt.Errorf("invalid proxy URL")
	case len(p.Token) > 1024 || !proxyTokenPattern.MatchString(p.Token):
		return fmt.Errorf("invalid proxy token")
	case p.Model != "" && !modelPattern.MatchString(p.Model):
		return fmt.Errorf("invalid proxy model")
	}
	return nil
}

func (p *Proxy) base() string { return strings.TrimRight(p.URL, "/") }

var (
	turnIDPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	sessionPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	modelPattern   = regexp.MustCompile(`^[A-Za-z0-9._:/\[\]-]{1,128}$`)
)

var errUnsupported = errors.New("CLI workers need a Unix system")

const maxPrompt = 96 << 10

func (s TurnSpec) Account() cliowner.Account {
	return cliowner.Account{User: s.User, Identity: s.Identity, Boot: s.Boot, Installation: s.Installation}
}

func (s TurnSpec) check() error {
	if !s.CLI.Runs() {
		return fmt.Errorf("unknown CLI %q", s.CLI)
	}
	return s.checkFields(s.CLI.namesItsSession())
}

func (s TurnSpec) checkFields(namesSession bool) error {
	toolsErr := s.Tools.check()
	switch {
	case !turnIDPattern.MatchString(s.ID):
		return fmt.Errorf("turn ID must be 1-64 of A-Z a-z 0-9 _ -")
	case !s.Account().Valid():
		return fmt.Errorf("a turn needs an account")
	case s.CLI == openCode && s.Slot.Shared():
		return fmt.Errorf("OpenCode has no shared accounts")
	case !s.Slot.Valid():
		return fmt.Errorf("invalid account slot")
	case s.Proxy.check(s.Slot) != nil:
		return s.Proxy.check(s.Slot)
	case toolsErr != nil:
		return fmt.Errorf("taskto's tools: %w", toolsErr)
	case s.Conversation <= 0:
		return fmt.Errorf("a turn needs a conversation")
	case s.Model != "" && !modelPattern.MatchString(s.Model):
		return fmt.Errorf("invalid model name")
	case s.Session != "" && !sessionPattern.MatchString(s.Session):
		return fmt.Errorf("invalid session ID")
	case s.Resume && s.Session == "":
		return fmt.Errorf("resuming needs a session ID")
	case !namesSession && s.Session == "":
		return fmt.Errorf("%s needs a session ID to start", s.CLI.Name())
	case namesSession && !s.Resume && s.Session != "":
		return fmt.Errorf("%s names a new session itself: start it without one", s.CLI.Name())
	case !s.Permissions.Valid():
		return fmt.Errorf("permissions must be ask or allow_all")
	case !s.Effort.Valid():
		return fmt.Errorf("effort must be low, medium or high")
	case s.Prompt == "" || len(s.Prompt) > maxPrompt || len(s.FreshPrompt) > maxPrompt:
		return fmt.Errorf("the prompt must be 1 byte to 96 KiB")
	}
	return nil
}
