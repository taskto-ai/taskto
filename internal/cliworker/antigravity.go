package cliworker

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/cliowner"
)

const Antigravity CLI = "antigravity"

var errAntigravity = errors.New("unsupported Antigravity request or reply")

type AntigravityAccount struct {
	owner cliowner.Account
	slot  Slot
	home  string
	dirs  Dirs
}

func NewAntigravityAccount(owner cliowner.Account, slot Slot, dirs Dirs) (AntigravityAccount, error) {
	if !owner.Valid() || !slot.Valid() || slot.Shared() || !filepath.IsAbs(dirs.Root) || !filepath.IsAbs(dirs.Work) {
		return AntigravityAccount{}, errAntigravity
	}
	return AntigravityAccount{owner: owner, slot: slot, home: dirs.ConfigOf(Antigravity, slot), dirs: dirs}, nil
}

type AntigravityCommand struct {
	Home  string
	Args  []string
	Stdin []byte
}

func (a AntigravityAccount) Command(operation string) (AntigravityCommand, error) {
	if !a.owner.Valid() {
		return AntigravityCommand{}, errAntigravity
	}
	var args []string
	switch operation {
	case "login":
		args = []string{"acp", "--login"}
	case "status":
		args = []string{"login", "--status"}
	case "logout", "models":
		args = []string{operation}
	case "usage":
		args = []string{"usage", "--json"}
	default:
		return AntigravityCommand{}, errAntigravity
	}
	return AntigravityCommand{Home: a.home, Args: args}, nil
}

var agyCode = regexp.MustCompile(`^[A-Za-z0-9]+$`)

func AntigravityLoginInput(code string) ([]byte, error) {
	value, ok := LoginCode(code)
	if !ok || !agyCode.MatchString(value) {
		return nil, ErrBadCode
	}
	return []byte(value + "\n"), nil
}

func AntigravityLoginStatus(exit int) (AuthStatus, error) {
	switch exit {
	case 0:
		return AuthStatus{LoggedIn: true}, nil
	case 1:
		return AuthStatus{}, nil
	default:
		return AuthStatus{}, errAntigravity
	}
}

var agySlug = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,127}$`)

func AntigravityModels(r io.Reader) ([]string, error) {
	input := &io.LimitedReader{R: r, N: NodeMaxSmallReply + 1}
	lines := bufio.NewScanner(input)
	seen := make(map[string]bool)
	var models []string
	for lines.Scan() {
		row := strings.Fields(lines.Text())
		if len(row) < 2 || !utf8.Valid(lines.Bytes()) || !agySlug.MatchString(row[0]) || seen[row[0]] {
			return nil, errAntigravity
		}
		seen[row[0]] = true
		models = append(models, row[0])
	}
	if lines.Err() != nil || input.N == 0 || len(models) == 0 {
		return nil, errAntigravity
	}
	return models, nil
}

type AntigravityCatalog struct {
	account AntigravityAccount
	models  []string
}

func (a AntigravityAccount) Catalog(r io.Reader) (AntigravityCatalog, error) {
	if !a.owner.Valid() {
		return AntigravityCatalog{}, errAntigravity
	}
	models, err := AntigravityModels(r)
	if err != nil {
		return AntigravityCatalog{}, err
	}
	return AntigravityCatalog{account: a, models: models}, nil
}

func (c AntigravityCatalog) defaultModel(model string) string {
	if model != "" {
		return model
	}
	for _, m := range c.models {
		if agyModelGroup(m) != agyUnknown {
			return m
		}
	}
	return ""
}

type AntigravityTurn struct {
	AntigravityCommand
	directory string
	model     string
	session   string
}

func (a AntigravityAccount) Turn(s TurnSpec, catalog AntigravityCatalog, report AntigravityReport, now time.Time) (AntigravityTurn, error) {
	if catalog.account != a || now.Sub(report.observed) > AntigravityReportMaxAge {
		return AntigravityTurn{}, errAntigravity
	}
	quota := report.ForModel(a, s.Model, now)
	if quota.Unknown || !quota.LimitedUntil.IsZero() {
		return AntigravityTurn{}, errAntigravity
	}
	return a.planTurnModels(s, catalog.models, true)
}

func (a AntigravityAccount) planTurn(s TurnSpec, catalog io.Reader) (AntigravityTurn, error) {
	if catalog == nil {
		return a.planTurnModels(s, nil, false)
	}
	models, err := AntigravityModels(catalog)
	if err != nil {
		return AntigravityTurn{}, errAntigravity
	}
	return a.planTurnModels(s, models, true)
}

func (a AntigravityAccount) planTurnModels(s TurnSpec, models []string, haveCatalog bool) (AntigravityTurn, error) {
	if s.CLI != Antigravity || a.owner != s.Account() || a.slot != s.Slot || s.checkFields(true) != nil ||
		s.Permissions != AllowAll || s.Tools != nil || s.Proxy != nil || s.Effort != "" ||
		!utf8.ValidString(s.Prompt) || strings.HasPrefix(s.Session, "-") {
		return AntigravityTurn{}, errAntigravity
	}
	args := []string{"--input-format", "stream-json", "--output-format", "stream-json", "--disable-slash-commands",
		"--settings", `{"agentMode":"","toolPermission":"request-review","useG1Credits":false}`}
	if s.Model != "" {
		if !haveCatalog || !slices.Contains(models, s.Model) {
			return AntigravityTurn{}, errAntigravity
		}
		args = append(args, "--model", s.Model)
	}
	if s.Resume {
		args = append(args, "--conversation", s.Session)
	}
	input, err := json.Marshal(map[string]any{"event": "user", "message": map[string]string{"content": s.Prompt}})
	if err != nil {
		return AntigravityTurn{}, errAntigravity
	}
	return AntigravityTurn{
		AntigravityCommand: AntigravityCommand{Home: a.home, Args: args, Stdin: append(input, '\n')},
		directory:          a.dirs.WorkDir(s.Conversation, s.NoFiles),
		model:              s.Model, session: s.Session,
	}, nil
}

const (
	agyConfirmEvery     = 3 * time.Second
	agyConfirmWindow    = 2 * time.Minute
	agyCodeStatusExit   = "antigravity_status_exit"
	agyCodeUsageUnknown = "antigravity_usage_unrecognized"
	agyCodeCatalogBad   = "antigravity_models_unrecognized"
)
