package nodereport

import (
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/nodeactivity"
)

const (
	Flag     = "--json"
	MaxReply = 1 << 20
	maxItems = 256

	maxAccount = 320
)

var (
	ErrReply = errors.New("the node's reply is not one this version reads")

	codeShape   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	keyShape    = regexp.MustCompile(`^[a-z][a-z_.]{0,63}$`)
	markShape   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	phraseShape = regexp.MustCompile(`^[a-z]{1,32}([ -][a-z]{1,32}){1,11}$`)
)

type Pairing struct {
	Phrase string `json:"phrase"`
}

type PairingAccount struct {
	State   string `json:"state"`
	Account string `json:"account"`
}

type Doctor struct {
	OK     bool    `json:"ok"`
	Checks []Check `json:"checks"`
	Status Status  `json:"status"`
}

type Check struct {
	Code   string `json:"code"`
	Result string `json:"result"`
	What   string `json:"what"`
	Note   string `json:"note"`
	Fix    string `json:"fix"`
}

type Status struct {
	State   string `json:"state"`
	Tunnel  string `json:"tunnel,omitempty"`
	Written string `json:"written,omitempty"`
}

type Folders struct {
	Folders []Folder `json:"folders"`
}

type Folder struct {
	ID    string `json:"id"`
	Mode  string `json:"mode"`
	Label string `json:"label"`
	Path  string `json:"path"`
}

type Terminal struct {
	On    bool   `json:"on"`
	Shell string `json:"shell"`
}

type Model struct {
	On      bool   `json:"on"`
	Program string `json:"program"`
	Address string `json:"address"`
	Key     bool   `json:"key"`
	Context int64  `json:"context,omitempty"`
	Tools   bool   `json:"tools,omitempty"`
	Images  bool   `json:"images,omitempty"`
}

type ModelCheck struct {
	State  string `json:"state"`
	Models int    `json:"models"`
}

type Settings struct {
	Settings []Setting `json:"settings"`
}

type Setting struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type SudoRules struct {
	State    string   `json:"state"`
	List     string   `json:"list"`
	Rules    []string `json:"rules"`
	Defaults []string `json:"defaults"`
	Docker   bool     `json:"docker"`
	Reasons  []string `json:"reasons"`
}

type SignIns struct {
	CLIs []SignIn `json:"clis"`
}

type SignIn struct {
	CLI       string `json:"cli"`
	Installed bool   `json:"installed"`
	State     string `json:"state"`
}

type Work struct {
	Running []nodeactivity.Item `json:"running"`
}

type Service struct {
	State   string              `json:"state"`
	Active  bool                `json:"active"`
	Running []nodeactivity.Item `json:"running"`
}

const (
	ReadOnly  = "read-only"
	ReadWrite = "read-write"

	CodeValid       = "valid"
	CodeRefused     = "refused"
	CodeUnsupported = "unsupported"

	SignedIn  = "signed_in"
	SignedOut = "signed_out"
	Unknown   = "unknown"

	SudoNone      = "none"
	SudoNew       = "new"
	SudoChanged   = "changed"
	SudoAccepted  = "accepted"
	SudoRefused   = "refused"
	SudoUnchecked = "unchecked"

	ModelAnswers = "answers"
	ModelOff     = "off"
	ModelSilent  = "unreachable"
	ModelKey     = "key"
	ModelSlow    = "slow"
	ModelFailed  = "failed"

	ServiceNone      = "none"
	ServiceUser      = "user"
	ServiceProtected = "protected"
)

var results = []string{"ok", "failed", "not-checked", "needs-admin", "needs-root"}

type Reply interface{ valid() bool }

func (p Pairing) valid() bool { return phraseShape.MatchString(p.Phrase) }

func (p PairingAccount) valid() bool {
	switch p.State {
	case CodeValid:
		return ValidAccount(p.Account)
	case CodeRefused, CodeUnsupported:
		return p.Account == ""
	}
	return false
}

func ValidAccount(account string) bool {
	return account != "" && len(account) <= maxAccount && utf8.ValidString(account) && !strings.ContainsFunc(account, func(r rune) bool { return r == utf8.RuneError || r == ' ' || !unicode.IsPrint(r) })
}

func (d Doctor) valid() bool {
	return some(d.Checks) && codeShape.MatchString(d.Status.State) && oneEach(d.Checks, func(c Check) (string, bool) {
		return c.Code, codeShape.MatchString(c.Code) && slices.Contains(results, c.Result) && c.What != "" && oneLine(c.What, c.Note, c.Fix)
	})
}

func (f Folders) valid() bool {
	return oneEach(f.Folders, func(f Folder) (string, bool) {
		return f.ID, f.ID != "" && f.Path != "" && (f.Mode == ReadOnly || f.Mode == ReadWrite)
	})
}

func (t Terminal) valid() bool { return t.Shell == "" || t.On && codeShape.MatchString(t.Shell) }

func (m Model) valid() bool {
	if !m.On {
		return m == Model{}
	}
	return codeShape.MatchString(m.Program) && m.Address != "" && oneLine(m.Address) && m.Context >= 0
}

func (c ModelCheck) valid() bool {
	return c.State == ModelAnswers && c.Models >= 0 || c.Models == 0 && slices.Contains([]string{ModelOff, ModelSilent, ModelKey, ModelSlow, ModelFailed}, c.State)
}

func (s Settings) valid() bool {
	return some(s.Settings) && oneEach(s.Settings, func(s Setting) (string, bool) { return s.Key, keyShape.MatchString(s.Key) })
}

func (r SudoRules) valid() bool {
	if r.Rules == nil || r.Defaults == nil || r.Reasons == nil || !oneLine(r.Rules...) || !oneLine(r.Defaults...) || !oneLine(r.Reasons...) {
		return false
	}
	bare := r.List == "" && len(r.Rules) == 0 && len(r.Defaults) == 0 && !r.Docker
	switch r.State {
	case SudoNone:
		return bare && len(r.Reasons) == 0
	case SudoRefused, SudoUnchecked:
		return bare && some(r.Reasons)
	case SudoNew, SudoAccepted:
		return markShape.MatchString(r.List) && (r.Docker || some(r.Rules)) && len(r.Reasons) == 0
	case SudoChanged:
		return markShape.MatchString(r.List) && len(r.Reasons) == 0
	}
	return false
}

func (s SignIns) valid() bool {
	return some(s.CLIs) && oneEach(s.CLIs, func(s SignIn) (string, bool) {
		return s.CLI, codeShape.MatchString(s.CLI) && slices.Contains([]string{SignedIn, SignedOut, Unknown}, s.State)
	})
}

func (w Work) valid() bool { return w.Running != nil && nodeactivity.Valid(w.Running) }

func (s Service) valid() bool {
	switch s.State {
	case ServiceUser:
		return s.Running != nil && nodeactivity.Valid(s.Running)
	case ServiceNone, ServiceProtected:
		return !s.Active && s.Running != nil && len(s.Running) == 0
	}
	return false
}

func some[T any](items []T) bool { return len(items) > 0 }

func oneEach[T any](items []T, check func(T) (string, bool)) bool {
	seen := map[string]bool{}
	for _, item := range items {
		name, ok := check(item)
		if !ok || seen[name] {
			return false
		}
		seen[name] = true
	}
	return items != nil && len(items) <= maxItems
}

func oneLine(texts ...string) bool {
	return !slices.ContainsFunc(texts, func(text string) bool { return strings.ContainsFunc(text, unicode.IsControl) })
}

func Write(out io.Writer, reply Reply) error {
	if !reply.valid() {
		return ErrReply
	}
	data, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	_, err = out.Write(append(data, '\n'))
	return err
}

func Read[T Reply](text string) (T, error) {
	var none, reply T
	if len(text) > MaxReply {
		return none, ErrReply
	}
	if json.Unmarshal([]byte(text), &reply) != nil || !reply.valid() {
		return none, ErrReply
	}
	if again, err := json.Marshal(reply); err != nil || string(again) != strings.TrimRight(text, "\r\n") {
		return none, ErrReply
	}
	return reply, nil
}
