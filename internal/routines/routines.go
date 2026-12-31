package routines

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/agentpolicy"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/unattended"
)

const (
	MaxPerPerson = 20
	MaxTitle     = 200
	MaxPrompt    = 8000
	MaxRuns      = 50
	MaxPrecheck  = 1000

	maxModelField = 200

	NotifyAlways  = "always"
	NotifyOnError = "on_error"
	NotifyAgent   = "agent"

	timeFormat = "2006-01-02T15:04:05.000Z"
)

var (
	ErrNotFound     = apierr.New(http.StatusNotFound, apierr.CodeRoutineNotFound, "routine not found")
	ErrLimit        = apierr.New(http.StatusConflict, apierr.CodeRoutineLimit, "too many routines", apierr.Params{"max": MaxPerPerson})
	ErrModelCLI     = apierr.New(http.StatusBadRequest, apierr.CodeRoutineModelCLI, "a routine can't use a CLI model")
	ErrModelUnknown = apierr.New(http.StatusBadRequest, apierr.CodeRoutineModelUnknown, "the model isn't available to you")
	ErrEnded        = apierr.New(http.StatusBadRequest, apierr.CodeRoutineEnded, "the schedule has no future run")
	ErrCalendar     = apierr.New(http.StatusBadRequest, apierr.CodeRoutineCalendar, "the calendar isn't valid")
	ErrTitle        = apierr.New(http.StatusBadRequest, apierr.CodeRoutineTitleLength, "the title is 1 to 200 characters", apierr.Params{"max": MaxTitle})
	ErrPrompt       = apierr.New(http.StatusBadRequest, apierr.CodeRoutinePromptLength, "the prompt is 1 to 8000 characters", apierr.Params{"max": MaxPrompt})
	ErrNotify       = apierr.New(http.StatusBadRequest, apierr.CodeRoutineNotifyMode, "notify is always, on_error or agent")
	ErrChanged      = apierr.New(http.StatusConflict, apierr.CodeRoutineChanged, "the routine changed since you saw it")
	ErrBusy         = apierr.New(http.StatusTooManyRequests, apierr.CodeRoutineBusy, "a routine can be run manually once a minute")
	ErrPrecheck     = apierr.New(http.StatusBadRequest, apierr.CodeRoutinePrecheckInvalid, "the check command is 1 to 1000 characters", apierr.Params{"max": MaxPrecheck})
	ErrNoPrecheck   = apierr.New(http.StatusBadRequest, apierr.CodeRoutineNoPrecheck, "the routine has no check command")
	ErrCheckBusy    = apierr.New(http.StatusTooManyRequests, apierr.CodeRoutineCheckBusy, "a check can be run by hand every ten seconds")
	ErrAdminPaused  = apierr.New(http.StatusConflict, apierr.CodeRoutineAdminPaused, "an admin turned this routine off")
	ErrOwnerResumes = apierr.New(http.StatusConflict, apierr.CodeRoutineAcceptance, "only the owner can resume a routine on their own coding account")
	ErrRestored     = apierr.New(http.StatusConflict, apierr.CodeRoutineRestorePaused, "a restore paused this routine: only its owner can turn it on")
	ErrRunTimedOut  = apierr.New(http.StatusConflict, apierr.CodeRoutineTimedOut, "the routine's run used its 30 minutes")
	ErrRunOver      = apierr.New(http.StatusConflict, apierr.CodeRoutineRunOver, "the routine's run is over")
	errNoFields     = apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, "nothing to change")
)

type Model struct {
	Account  string `json:"account,omitempty"`
	Provider string `json:"provider"`
	ModelID  string `json:"model_id"`
}

type Run struct {
	ID             int64   `json:"id"`
	State          string  `json:"state"`
	ConversationID *int64  `json:"conversation_id"`
	ErrorCode      string  `json:"error_code"`
	ErrorReason    string  `json:"error_reason"`
	Note           string  `json:"note"`
	RefusedClass   string  `json:"refused_class"`
	StartedAt      string  `json:"started_at"`
	FinishedAt     *string `json:"finished_at"`
	Waiting        string  `json:"waiting"`
	WaitingUntil   *string `json:"waiting_until"`

	Continued     []Continued `json:"continued" apitypes:"nonnull"`
	ContinueUntil *string     `json:"continue_until"`
	attempt       int
	acceptance    string
}

type Routine struct {
	AcceptedAt    *string `json:"accepted_at,omitempty"`
	acceptedLogin sql.NullInt64
	OnceOn        string            `json:"once_on,omitempty"`
	EndDate       string            `json:"end_date,omitempty"`
	Ended         bool              `json:"ended,omitempty"`
	ID            int64             `json:"id"`
	WorkspaceID   int64             `json:"workspace_id"`
	Title         string            `json:"title"`
	Prompt        string            `json:"prompt"`
	Precheck      string            `json:"precheck"`
	Calendar      schedule.Calendar `json:"calendar"`
	Model         Model             `json:"model"`
	Notify        string            `json:"notify"`
	PausedAt      *string           `json:"paused_at"`
	PausedReason  string            `json:"paused_reason"`
	NextRunAt     *string           `json:"next_run_at"`
	LastRun       *Run              `json:"last_run"`
	LastCheck     *Check            `json:"last_check"`
	Version       int64             `json:"version"`
	CreatedAt     string            `json:"created_at"`
	UpdatedAt     string            `json:"updated_at"`
}

type RoutineList struct {
	Routines []Routine `json:"routines" apitypes:"nonnull"`
}

type RunList struct {
	Runs []Run `json:"runs" apitypes:"nonnull"`
}

type Input struct {
	OnceOn   string
	EndDate  string
	Title    string
	Prompt   string
	Precheck string
	Calendar schedule.Calendar
	Model    Model
	Notify   string
}

type Patch struct {
	OnceOn   *string
	EndDate  *string
	Title    *string
	Prompt   *string
	Precheck *string
	Calendar *schedule.Calendar
	Model    *Model
	Notify   *string
	Paused   *bool

	IfVersion *int64
}

func (p Patch) onlyPauses() bool {
	if p.Paused == nil || !*p.Paused {
		return false
	}
	p.Paused = nil
	return p.empty()
}

func (r Routine) stored() checked {
	return checked{title: r.Title, prompt: r.Prompt, precheck: r.Precheck, notify: r.Notify, calendar: r.Calendar, model: r.Model}
}

func (p Patch) empty() bool {
	return p.OnceOn == nil && p.EndDate == nil && p.Title == nil && p.Prompt == nil && p.Precheck == nil &&
		p.Calendar == nil && p.Model == nil && p.Notify == nil && p.Paused == nil
}

type Service struct {
	login        LoginCheck
	logins       CodingLogins
	codingModels CodingModels
	writeGuard   func(context.Context, *sql.Tx) error
	db           *sql.DB
	clock        func() time.Time
	sch          *schedule.Service
	starter      Starter
	models       Models
	checker      Checker
	policy       agentpolicy.Admitter
	waits        Waits
	limits       LimitCheck
	spaces       SpacesCheck
	waiting      *[16]sync.Mutex
}

func New(db *sql.DB) *Service {
	return &Service{db: db, clock: time.Now, waiting: &[16]sync.Mutex{}}
}

func (s *Service) WithClock(clock func() time.Time) *Service {
	s.clock = clock
	return s
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

const activeOwner = `EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
	WHERE m.workspace_id = routines.workspace_id AND m.user_id = routines.owner_id AND u.disabled_at IS NULL)`

const mine = `routines.workspace_id = ? AND routines.owner_id = ? AND ` + activeOwner

const columns = `routines.id, routines.workspace_id, routines.title, routines.prompt, routines.calendar,
	routines.provider, routines.model_id, routines.notify, routines.paused_at, routines.version, routines.created_at, routines.updated_at,
	routines.precheck, routines.paused_reason, routines.check_state, routines.check_exit, routines.check_log, routines.check_at, routines.cli_account, routines.accepted_at, routines.accepted_login, routines.once_on, routines.end_date`

func (s *Service) stamp() string { return s.clock().UTC().Format(timeFormat) }

type scanner interface{ Scan(dest ...any) error }

func (s *Service) scan(row scanner) (Routine, error) {
	var r Routine
	var calendar string
	var check Check
	var checkAt *string
	if err := row.Scan(&r.ID, &r.WorkspaceID, &r.Title, &r.Prompt, &calendar, &r.Model.Provider, &r.Model.ModelID,
		&r.Notify, &r.PausedAt, &r.Version, &r.CreatedAt, &r.UpdatedAt,
		&r.Precheck, &r.PausedReason, &check.State, &check.Exit, &check.Log, &checkAt, &r.Model.Account, &r.AcceptedAt, &r.acceptedLogin, &r.OnceOn, &r.EndDate); err != nil {
		return Routine{}, err
	}
	if check.State != "" && checkAt != nil {
		check.At = *checkAt
		check.ErrorCode = checkErrorCode(check.State)
		r.LastCheck = &check
	}
	if err := json.Unmarshal([]byte(calendar), &r.Calendar); err != nil {
		return Routine{}, err
	}
	if r.PausedAt == nil || r.bounded() {
		next, err := r.next(s.clock())
		r.Ended = r.PausedAt != nil && errors.Is(err, ErrEnded)
		if r.PausedAt == nil && err == nil {
			at := next.UTC().Format(timeFormat)
			r.NextRunAt = &at
		}
	}
	return r, nil
}

func (s *Service) lastRun(ctx context.Context, q querier, r Routine) (*Run, error) {
	runs, err := s.runsOf(ctx, q, r, 1)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	return &runs[0], nil
}

func lastRun(ctx context.Context, q querier, routine int64) (*Run, error) {
	runs, err := listRuns(ctx, q, routine, 1)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	return &runs[0], nil
}

var waitShown = `(wait_reason <> 'limit' OR ` + unattended.WaitsSQL(`routine_runs.conversation_id`) + `)`

func (s *Service) runsOf(ctx context.Context, q querier, r Routine, limit int) ([]Run, error) {
	runs, err := listRuns(ctx, q, r.ID, limit)
	if err != nil || len(runs) == 0 {
		return runs, err
	}
	return runs, s.offer(r, &runs[0])
}

func listRuns(ctx context.Context, q querier, routine int64, limit int) ([]Run, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, state, CASE WHEN EXISTS (SELECT 1 FROM conversations c WHERE c.id = routine_runs.conversation_id AND c.trashed_at IS NOT NULL)
			THEN NULL ELSE conversation_id END, error_code, error_reason, coalesce(note, ''), refused_class, started_at, finished_at,
			CASE WHEN `+waitShown+` THEN wait_reason ELSE '' END, CASE WHEN `+waitShown+` THEN wait_until END, continued, attempt, acceptance
		FROM routine_runs WHERE routine_id = ? ORDER BY id DESC LIMIT ?`, routine, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []Run{}
	for rows.Next() {
		var r Run
		var continued string
		if err := rows.Scan(&r.ID, &r.State, &r.ConversationID, &r.ErrorCode, &r.ErrorReason, &r.Note, &r.RefusedClass, &r.StartedAt, &r.FinishedAt, &r.Waiting, &r.WaitingUntil, &continued, &r.attempt, &r.acceptance); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(continued), &r.Continued); err != nil {
			return nil, err
		}
		if r.State == RunStarting || r.State == RunRunning {
			r.FinishedAt = nil
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

func (s *Service) ownedRoutine(ctx context.Context, q querier, workspace, user, id int64) (Routine, error) {
	r, err := s.scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM routines WHERE routines.id = ? AND `+mine, id, workspace, user))
	if errors.Is(err, sql.ErrNoRows) {
		return Routine{}, ErrNotFound
	}
	return r, err
}

func (s *Service) find(ctx context.Context, q querier, workspace, user, id int64) (Routine, error) {
	r, err := s.ownedRoutine(ctx, q, workspace, user, id)
	if err != nil {
		return Routine{}, err
	}
	r.LastRun, err = s.lastRun(ctx, q, r)
	return r, err
}

func (s *Service) Get(ctx context.Context, workspace, user, id int64) (Routine, error) {
	return s.find(ctx, s.db, workspace, user, id)
}

func (s *Service) List(ctx context.Context, workspace, user int64) ([]Routine, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT `+columns+` FROM routines WHERE `+mine+` ORDER BY routines.id`, workspace, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []Routine{}
	for rows.Next() {
		r, err := s.scan(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].LastRun, err = s.lastRun(ctx, tx, all[i]); err != nil {
			return nil, err
		}
	}
	return all, nil
}

func (s *Service) Owns(ctx context.Context, workspace, user, id int64) error {
	return ownsIn(ctx, s.db, workspace, user, id)
}

func ownsIn(ctx context.Context, q querier, workspace, user, id int64) error {
	var found bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM routines WHERE routines.id = ? AND `+mine+`)`, id, workspace, user).Scan(&found); err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	return nil
}

func (s *Service) Runs(ctx context.Context, workspace, user, id int64) ([]Run, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	r, err := s.ownedRoutine(ctx, tx, workspace, user, id)
	if err != nil {
		return nil, err
	}
	return s.runsOf(ctx, tx, r, MaxRuns)
}

func hasControl(text string, allowed string) bool {
	return strings.IndexFunc(text, func(r rune) bool { return unicode.IsControl(r) && !strings.ContainsRune(allowed, r) }) >= 0
}

func cleanTitle(title string) (string, error) {
	if hasControl(title, "") {
		return "", ErrTitle
	}
	title = strings.TrimSpace(title)
	if n := utf8.RuneCountInString(title); n == 0 || n > MaxTitle || !utf8.ValidString(title) || hasControl(title, "") {
		return "", ErrTitle
	}
	return title, nil
}

func cleanPrompt(prompt string) (string, error) {
	if strings.TrimSpace(prompt) == "" || utf8.RuneCountInString(prompt) > MaxPrompt || !utf8.ValidString(prompt) || hasControl(prompt, "\n\r\t") {
		return "", ErrPrompt
	}
	return prompt, nil
}

func CheckModel(m Model, workspace, user int64) error {
	_, err := cleanModel(m, workspace, user)
	return err
}

func (s *Service) cleanCalendar(in Input) (schedule.Calendar, error) {
	normal, err := in.Calendar.Normal()
	if err != nil {
		return schedule.Calendar{}, ErrCalendar
	}
	r := Routine{Calendar: normal, OnceOn: in.OnceOn, EndDate: in.EndDate}
	if _, err := r.next(s.clock()); err != nil && !errors.Is(err, ErrEnded) {
		return schedule.Calendar{}, err
	}
	return normal, nil
}

func (r Routine) bounded() bool {
	return r.OnceOn != "" || r.EndDate != ""
}

func (r Routine) pastEnd(at time.Time) bool {
	if r.EndDate == "" {
		return false
	}
	loc, err := time.LoadLocation(r.Calendar.Zone)
	return err != nil || at.In(loc).Format(time.DateOnly) > r.EndDate
}

func (r Routine) next(after time.Time) (time.Time, error) {
	if r.OnceOn != "" {
		if len(r.OnceOn) != len(time.DateOnly) || r.EndDate != "" || len(r.Calendar.Days) != 0 || r.Calendar.At == "" {
			return time.Time{}, ErrCalendar
		}
		wall, err := time.Parse("2006-01-02 15:04", r.OnceOn+" "+r.Calendar.At)
		if err != nil {
			return time.Time{}, ErrCalendar
		}
		loc, err := time.LoadLocation(r.Calendar.Zone)
		if err != nil {
			return time.Time{}, ErrCalendar
		}
		at := schedule.LocalTime(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), loc).UTC()
		if at.Before(schedule.MinRunAt) || at.After(schedule.MaxRunAt) {
			return time.Time{}, ErrCalendar
		}
		if !at.After(after) {
			return time.Time{}, ErrEnded
		}
		return at, nil
	}
	if r.EndDate != "" {
		date, err := time.Parse(time.DateOnly, r.EndDate)
		if err != nil || date.Before(schedule.MinRunAt) || date.After(schedule.MaxRunAt) {
			return time.Time{}, ErrCalendar
		}
	}
	at, err := r.Calendar.Next(after)
	if err != nil {
		return time.Time{}, ErrCalendar
	}
	if r.pastEnd(at) {
		return time.Time{}, ErrEnded
	}
	return at, nil
}

func cleanModel(m Model, workspace, user int64) (Model, error) {
	if (m.Provider == "") != (m.ModelID == "") || len(m.Provider) > maxModelField || len(m.ModelID) > maxModelField {
		return Model{}, ErrModelUnknown
	}
	if m.Account != "" {
		if (m.Provider != "cli-claude" && m.Provider != "cli-codex") || len(m.Account) > 64 {
			return Model{}, ErrModelCLI
		}
		return m, nil
	}
	if strings.HasPrefix(m.Provider, providers.CLIProviderPrefix) {
		return Model{}, ErrModelCLI
	}
	if m.Provider != "" && !providers.Usable(m.Provider, user, workspace) {
		return Model{}, ErrModelUnknown
	}
	return m, nil
}

func cleanPrecheck(command string) (string, error) {
	if command == "" {
		return "", nil
	}
	if strings.TrimSpace(command) == "" || len(command) > MaxPrecheck || !utf8.ValidString(command) || hasControl(command, "\n\t") {
		return "", ErrPrecheck
	}
	return command, nil
}

func cleanNotify(mode string) (string, error) {
	switch mode {
	case NotifyAlways, NotifyOnError, NotifyAgent:
		return mode, nil
	}
	return "", ErrNotify
}

type checked struct {
	title, prompt, precheck, notify string
	calendar                        schedule.Calendar
	model                           Model
	refused                         agentpolicy.Reason
}

func (s *Service) check(ctx context.Context, tx *sql.Tx, in Input, workspace, user int64, askPolicy bool) (checked, error) {
	var c checked
	var err error
	if c.title, err = cleanTitle(in.Title); err != nil {
		return c, err
	}
	if c.prompt, err = cleanPrompt(in.Prompt); err != nil {
		return c, err
	}
	if c.precheck, err = cleanPrecheck(in.Precheck); err != nil {
		return c, err
	}
	if c.calendar, err = s.cleanCalendar(in); err != nil {
		return c, err
	}
	if c.model, err = cleanModel(in.Model, workspace, user); err != nil {
		return c, err
	}
	if !askPolicy || c.model.Account != "" {
		c.notify, err = cleanNotify(in.Notify)
		return c, err
	}
	if err = s.admitModel(ctx, tx, user, workspace, c.model.Provider, c.model.ModelID); err != nil {
		if denied, ok := agentpolicy.AsDenied(err); ok {
			c.refused = denied.Reason
			return c, denied.API()
		}
		if errors.Is(err, agentpolicy.ErrInvalidRequest) {
			return c, ErrModelUnknown
		}
		return c, err
	}
	c.notify, err = cleanNotify(in.Notify)
	return c, err
}

func (s *Service) Create(ctx context.Context, workspace, user int64, in Input) (Routine, error) {
	return s.create(ctx, workspace, user, in, false, nil)
}

func (s *Service) CreatePaused(ctx context.Context, workspace, user int64, in Input) (Routine, error) {
	return s.create(ctx, workspace, user, in, true, nil)
}

func (s *Service) create(ctx context.Context, workspace, user int64, in Input, paused bool, proposed *Model) (Routine, error) {
	c, err := s.check(ctx, nil, in, workspace, user, true)
	if err != nil {
		if c.refused != "" {
			agentpolicy.Refused(ctx, s.policy, workspace, user, c.refused)
		}
		return Routine{}, err
	}
	calendar, err := json.Marshal(c.calendar)
	if err != nil {
		return Routine{}, err
	}
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return Routine{}, err
	}
	defer func() { _ = tx.Rollback() }()
	at := s.stamp()
	var pausedAt *string
	if proposed != nil {
		if c.model, err = s.proposedModel(ctx, tx, workspace, user, *proposed); err != nil {
			return Routine{}, err
		}
	}
	if c.model.Account != "" {
		if _, err = s.currentLogin(ctx, tx, workspace, user, c.model); err != nil {
			return Routine{}, err
		}
		paused = true
	}
	if paused {
		pausedAt = &at
	}
	var id int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, provider, model_id, notify, created_at, updated_at, paused_at, precheck, cli_account, once_on, end_date)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
				WHERE m.workspace_id = ? AND m.user_id = ? AND u.disabled_at IS NULL)
			AND (SELECT count(*) FROM routines WHERE workspace_id = ? AND owner_id = ?) < ?
		RETURNING id`,
		workspace, user, c.title, c.prompt, string(calendar), c.model.Provider, c.model.ModelID, c.notify, at, at, pausedAt, c.precheck, c.model.Account, in.OnceOn, in.EndDate,
		workspace, user, workspace, user, MaxPerPerson).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		var member bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
			WHERE m.workspace_id = ? AND m.user_id = ? AND u.disabled_at IS NULL)`, workspace, user).Scan(&member); err != nil {
			return Routine{}, err
		}
		if !member {
			return Routine{}, ErrNotFound
		}
		return Routine{}, ErrLimit
	}
	if err != nil {
		return Routine{}, err
	}
	r, err := s.find(ctx, tx, workspace, user, id)
	if err != nil {
		return Routine{}, err
	}
	if err := s.arm(ctx, tx, user, r, true); err != nil {
		return Routine{}, err
	}
	if err := noteRoutine(ctx, tx, audit.RoutineCreated, workspace, user, id, r.CreatedAt, nil); err != nil {
		return Routine{}, err
	}
	return r, tx.Commit()
}

func (s *Service) Update(ctx context.Context, workspace, user, id int64, p Patch) (Routine, error) {
	var refused agentpolicy.Reason
	r, err := s.update(ctx, workspace, user, id, p, &refused)
	if refused != "" {
		agentpolicy.Refused(ctx, s.policy, workspace, user, refused)
	}
	return r, err
}

func (s *Service) update(ctx context.Context, workspace, user, id int64, p Patch, refused *agentpolicy.Reason) (Routine, error) {
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return Routine{}, err
	}
	defer func() { _ = tx.Rollback() }()
	current, err := s.find(ctx, tx, workspace, user, id)
	if err != nil {
		return Routine{}, err
	}
	if p.IfVersion != nil && *p.IfVersion != current.Version {
		return Routine{}, ErrChanged
	}
	if p.empty() {
		return Routine{}, errNoFields
	}
	if p.onlyPauses() && current.PausedAt != nil {
		return current, nil
	}
	currentCalendar, err := json.Marshal(current.Calendar)
	if err != nil {
		return Routine{}, err
	}
	in := Input{
		Title: current.Title, Prompt: current.Prompt, Precheck: current.Precheck, Model: current.Model, Notify: current.Notify,
		Calendar: current.Calendar, OnceOn: current.OnceOn, EndDate: current.EndDate,
	}
	if p.OnceOn != nil {
		in.OnceOn = *p.OnceOn
	}
	if p.EndDate != nil {
		in.EndDate = *p.EndDate
	}
	if p.Title != nil {
		in.Title = *p.Title
	}
	if p.Prompt != nil {
		in.Prompt = *p.Prompt
	}
	if p.Precheck != nil {
		in.Precheck = *p.Precheck
	}
	if p.Calendar != nil {
		in.Calendar = *p.Calendar
	}
	if p.Model != nil {
		in.Model = *p.Model
	}
	if p.Notify != nil {
		in.Notify = *p.Notify
	}
	proposed := current.proposed() && in.Model == current.Model
	if proposed {
		in.Model = Model{}
	}
	c := current.stored()
	if !p.onlyPauses() {
		if c, err = s.check(ctx, tx, in, workspace, user, p.Model != nil && *p.Model != current.Model); err != nil {
			*refused = c.refused
			return Routine{}, err
		}
	}
	if proposed {
		c.model = current.Model
	}
	calendar, err := json.Marshal(c.calendar)
	if err != nil {
		return Routine{}, err
	}
	at := s.stamp()
	paused, reason := current.PausedAt, current.PausedReason
	resumed := false
	switch {
	case p.Paused == nil:
	case *p.Paused && paused == nil:
		paused, reason = &at, ""
	case !*p.Paused && paused != nil:
		if reason == PauseAdmin {
			return Routine{}, ErrAdminPaused
		}
		paused, reason, resumed = nil, "", true
	}
	moved := string(calendar) != string(currentCalendar) || in.OnceOn != current.OnceOn || in.EndDate != current.EndDate
	if c.model.Account != "" || proposed {
		if c.model != current.Model {
			if _, err = s.currentLogin(ctx, tx, workspace, user, c.model); err != nil {
				return Routine{}, err
			}
		}
		reviewed := current.AcceptedAt != nil && c.model == current.Model && !moved &&
			c.title == current.Title && c.prompt == current.Prompt && c.precheck == current.Precheck
		if p.Paused != nil && !*p.Paused {
			if !reviewed {
				return Routine{}, ErrAcceptance
			}
			if err = s.canStart(ctx, tx, user, current); err != nil {
				return Routine{}, err
			}
		}
		if paused == nil && !reviewed {
			paused = &at
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE routines SET title = ?, prompt = ?, calendar = ?, provider = ?, model_id = ?, notify = ?,
		precheck = ?, cli_account = ?, paused_at = ?, paused_reason = ?, updated_at = ?, version = version + 1,
		once_on = ?, end_date = ?, final_run_id = CASE WHEN ? THEN NULL ELSE final_run_id END,
		check_state = CASE WHEN precheck = ? THEN check_state ELSE '' END,
		failures_in_row = CASE WHEN ? THEN 0 ELSE failures_in_row END
		WHERE routines.id = ? AND `+mine,
		c.title, c.prompt, string(calendar), c.model.Provider, c.model.ModelID, c.notify,
		c.precheck, c.model.Account, paused, reason, at, in.OnceOn, in.EndDate, moved || paused != nil, c.precheck, resumed, id, workspace, user)
	if err != nil {
		return Routine{}, err
	}
	if err := affectedOne(res); err != nil {
		return Routine{}, err
	}
	if resumed {
		if _, err := tx.ExecContext(ctx, `DELETE FROM routine_agent_calls WHERE routine_id = ?`, id); err != nil {
			return Routine{}, err
		}
	}
	r, err := s.find(ctx, tx, workspace, user, id)
	if err != nil {
		return Routine{}, err
	}
	if err := s.arm(ctx, tx, user, r, moved || resumed); err != nil {
		return Routine{}, err
	}
	if moved || r.PausedAt != nil {
		if err := s.cancelStarting(ctx, tx, user, r.ID); err != nil {
			return Routine{}, err
		}
	}
	if err := s.oweStops(ctx, tx, r); err != nil {
		return Routine{}, err
	}
	if d := changesOf(current, r); d != nil {
		if err := noteRoutine(ctx, tx, audit.RoutineUpdated, workspace, user, id, r.CreatedAt, d); err != nil {
			return Routine{}, err
		}
	}
	return r, tx.Commit()
}

func changesOf(before, after Routine) audit.Details {
	fields := audit.Changed(map[string]bool{
		"title":    before.Title != after.Title,
		"prompt":   before.Prompt != after.Prompt,
		"precheck": before.Precheck != after.Precheck,
		"schedule": !reflect.DeepEqual(before.Calendar, after.Calendar) || before.OnceOn != after.OnceOn || before.EndDate != after.EndDate,
		"model":    before.Model != after.Model,
		"notify":   before.Notify != after.Notify,
		"paused":   (before.PausedAt == nil) != (after.PausedAt == nil),
	})
	if len(fields) == 0 {
		return nil
	}
	return audit.Details{"fields": fields, "paused": after.PausedAt != nil}
}

func noteRoutine(ctx context.Context, tx *sql.Tx, action string, workspace, user, id int64, created string, details audit.Details) error {
	return audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: user, Action: action,
		TargetType: audit.TargetRoutine, Target: id, TargetCreated: created, Details: details})
}

func (s *Service) Delete(ctx context.Context, workspace, user, id int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := ownsIn(ctx, tx, workspace, user, id); err != nil {
			return err
		}
		if err := s.disarm(ctx, tx, user, id); err != nil {
			return err
		}
		if err := s.oweStopsOfDeleted(ctx, tx, id); err != nil {
			return err
		}
		var created string
		err := tx.QueryRowContext(ctx, `DELETE FROM routines WHERE routines.id = ? AND `+mine+` RETURNING created_at`, id, workspace, user).Scan(&created)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return noteRoutine(ctx, tx, audit.RoutineRemoved, workspace, user, id, created, nil)
	})
}

func affectedOne(res sql.Result) error {
	n, err := res.RowsAffected()
	switch {
	case err != nil:
		return err
	case n != 1:
		return ErrNotFound
	}
	return nil
}
