package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

type Funding string

const (
	FundingWorkspaceKey        Funding = "workspace_key"
	FundingWorkspaceCLIAccount Funding = "workspace_cli_account"
	FundingPersonalProvider    Funding = "personal_provider"
	FundingPersonalCLILogin    Funding = "personal_cli_login"
	FundingPairedComputer      Funding = "paired_computer"
)

const (
	SourceCLI        = "cli"
	SourceAgent      = "agent"
	SourceEmbeddings = "embeddings"
	SourceDictation  = "dictation"
	SourceSpeech     = "speech"
)

const MaxModelUnits = 256

func ValidModel(model string) bool {
	return utf8.ValidString(model) && len(utf16.Encode([]rune(model))) <= MaxModelUnits
}

type Entry struct {
	User              int64
	NoPerson          bool
	Workspace         int64
	Source            string
	Engine            string
	Model             string
	Funding           Funding
	Input             int64
	Output            int64
	InputUnreported   bool
	OutputUnreported  bool
	CacheRead         *int64
	CacheWrite        *int64
	InputPartial      bool
	OutputPartial     bool
	CacheReadPartial  bool
	CacheWritePartial bool
	At                time.Time
	Turn              string
	Turns             int64
}

type Day struct {
	Day          string `json:"day"`
	Source       string `json:"source"`
	Engine       string `json:"engine"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	Turns        int64  `json:"turns"`
}

type Row struct {
	Day               string   `json:"day"`
	Source            string   `json:"source"`
	Engine            string   `json:"engine"`
	Model             *string  `json:"model"`
	Funding           *Funding `json:"funding"`
	InputTokens       *int64   `json:"input_tokens"`
	OutputTokens      *int64   `json:"output_tokens"`
	CacheReadTokens   *int64   `json:"cache_read_tokens"`
	CacheWriteTokens  *int64   `json:"cache_write_tokens"`
	InputPartial      bool     `json:"input_partial"`
	OutputPartial     bool     `json:"output_partial"`
	CacheReadPartial  bool     `json:"cache_read_partial"`
	CacheWritePartial bool     `json:"cache_write_partial"`
	Turns             int64    `json:"turns"`
}

func CacheReadInInput(source, engine string) bool {
	return source == SourceCLI && (engine == "codex" || engine == "antigravity")
}

const RetentionDays = 400

func Record(ctx context.Context, db *sql.DB, e Entry) error {
	return recordAt(ctx, db, e, time.Now())
}

func recordAt(ctx context.Context, db *sql.DB, e Entry, now time.Time) error {
	if err := e.validate(); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := recordTxAt(ctx, tx, e, now); err != nil {
		return err
	}
	return tx.Commit()
}

func validSource(source string) bool {
	switch source {
	case SourceCLI, SourceAgent, SourceEmbeddings, SourceDictation, SourceSpeech:
		return true
	}
	return false
}

func validFunding(f Funding) bool {
	switch f {
	case "", FundingWorkspaceKey, FundingWorkspaceCLIAccount, FundingPersonalProvider, FundingPersonalCLILogin, FundingPairedComputer:
		return true
	}
	return false
}

func (e Entry) validate() error {
	if !e.personValid() || e.Workspace < 1 || !validSource(e.Source) || len(e.Engine) < 1 || len(e.Engine) > 64 || !ValidModel(e.Model) || !validFunding(e.Funding) ||
		len(e.Turn) > 128 || e.Turns < 0 || e.Input < 0 || e.Output < 0 || e.At.IsZero() || negative(e.CacheRead) || negative(e.CacheWrite) {
		return errors.New("invalid usage entry")
	}
	if (e.InputUnreported && e.Input != 0) || (e.OutputUnreported && e.Output != 0) {
		return errors.New("invalid usage entry")
	}
	return nil
}

func (e Entry) personValid() bool {
	if e.NoPerson {
		return e.User == 0 && e.Source == SourceEmbeddings && e.Turn == ""
	}
	return e.User >= 1
}

func (e Entry) person() any {
	if e.NoPerson {
		return nil
	}
	return e.User
}

func negative(n *int64) bool { return n != nil && *n < 0 }

func known(n int64, unreported bool) any {
	if unreported {
		return nil
	}
	return n
}

func flag(partial bool) int {
	if partial {
		return 1
	}
	return 0
}

func optional(n *int64) any {
	if n == nil {
		return nil
	}
	return *n
}

func Sum(a, b *int64) *int64 {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	total := *a + *b
	return &total
}

const upsertDaily = `INSERT INTO agent_usage_daily
	(user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
	 input_partial, output_partial, cache_read_partial, cache_write_partial, turns)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT (ifnull(user_id, 0), workspace_id, day, source, engine, model, funding) DO UPDATE SET
		input_tokens = CASE WHEN input_tokens IS NULL AND excluded.input_tokens IS NULL THEN NULL
			WHEN ifnull(input_tokens, 0) > 9223372036854775807 - ifnull(excluded.input_tokens, 0) THEN 9223372036854775807
			ELSE ifnull(input_tokens, 0) + ifnull(excluded.input_tokens, 0) END,
		output_tokens = CASE WHEN output_tokens IS NULL AND excluded.output_tokens IS NULL THEN NULL
			WHEN ifnull(output_tokens, 0) > 9223372036854775807 - ifnull(excluded.output_tokens, 0) THEN 9223372036854775807
			ELSE ifnull(output_tokens, 0) + ifnull(excluded.output_tokens, 0) END,
		cache_read_tokens = CASE WHEN cache_read_tokens IS NULL AND excluded.cache_read_tokens IS NULL THEN NULL
			WHEN ifnull(cache_read_tokens, 0) > 9223372036854775807 - ifnull(excluded.cache_read_tokens, 0) THEN 9223372036854775807
			ELSE ifnull(cache_read_tokens, 0) + ifnull(excluded.cache_read_tokens, 0) END,
		cache_write_tokens = CASE WHEN cache_write_tokens IS NULL AND excluded.cache_write_tokens IS NULL THEN NULL
			WHEN ifnull(cache_write_tokens, 0) > 9223372036854775807 - ifnull(excluded.cache_write_tokens, 0) THEN 9223372036854775807
			ELSE ifnull(cache_write_tokens, 0) + ifnull(excluded.cache_write_tokens, 0) END,
		input_partial = max(input_partial, excluded.input_partial),
		output_partial = max(output_partial, excluded.output_partial),
		cache_read_partial = max(cache_read_partial, excluded.cache_read_partial),
		cache_write_partial = max(cache_write_partial, excluded.cache_write_partial),
		turns = CASE WHEN turns > 9223372036854775807 - excluded.turns THEN 9223372036854775807 ELSE turns + excluded.turns END`

func RecordTx(ctx context.Context, tx *sql.Tx, e Entry) error {
	return recordTxAt(ctx, tx, e, time.Now())
}

func recordTxAt(ctx context.Context, tx *sql.Tx, e Entry, now time.Time) error {
	if err := e.validate(); err != nil {
		return err
	}
	cutoff := now.UTC().AddDate(0, 0, -RetentionDays).Format("2006-01-02")
	day := e.At.UTC().Format("2006-01-02")
	if e.Turn != "" {
		res, err := tx.ExecContext(ctx, `INSERT INTO agent_usage_turns (user_id, turn, day) VALUES (?, ?, ?)
			ON CONFLICT (user_id, turn) DO NOTHING`, e.User, e.Turn, day)
		if err != nil {
			return fmt.Errorf("claim agent usage turn: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return nil
		}
	}
	if _, err := tx.ExecContext(ctx, upsertDaily,
		e.person(), e.Workspace, day, e.Source, e.Engine, e.Model, string(e.Funding),
		known(e.Input, e.InputUnreported), known(e.Output, e.OutputUnreported), optional(e.CacheRead), optional(e.CacheWrite),
		flag(e.InputUnreported || e.InputPartial), flag(e.OutputUnreported || e.OutputPartial),
		flag(e.CacheRead == nil || e.CacheReadPartial), flag(e.CacheWrite == nil || e.CacheWritePartial), e.Turns); err != nil {
		return fmt.Errorf("record daily agent usage: %w", err)
	}
	if e.NoPerson {
		if _, err := tx.ExecContext(ctx, `DELETE FROM agent_usage_daily WHERE user_id IS NULL AND workspace_id = ? AND day < ?`, e.Workspace, cutoff); err != nil {
			return fmt.Errorf("prune daily workspace usage: %w", err)
		}
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_usage_daily WHERE user_id = ? AND day < ?`, e.User, cutoff); err != nil {
		return fmt.Errorf("prune daily agent usage: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_usage_turns WHERE user_id = ? AND day < ?`, e.User, cutoff); err != nil {
		return fmt.Errorf("prune counted agent turns: %w", err)
	}
	return nil
}

func Daily(ctx context.Context, db *sql.DB, user, workspace int64, from, to time.Time) ([]Day, error) {
	if user < 1 || workspace < 1 || from.IsZero() || to.IsZero() || from.After(to) {
		return nil, errors.New("invalid daily usage range")
	}
	rows, err := db.QueryContext(ctx, `SELECT day, source, engine, ifnull(sum(input_tokens), 0), ifnull(sum(output_tokens), 0), sum(turns)
		FROM agent_usage_daily WHERE user_id = ? AND workspace_id = ? AND day >= ? AND day <= ?
		GROUP BY day, source, engine ORDER BY day, source, engine`, user, workspace, from.UTC().Format("2006-01-02"), to.UTC().Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var days []Day
	for rows.Next() {
		var d Day
		if err := rows.Scan(&d.Day, &d.Source, &d.Engine, &d.InputTokens, &d.OutputTokens, &d.Turns); err != nil {
			return nil, err
		}
		days = append(days, d)
	}
	return days, rows.Err()
}

func Detail(ctx context.Context, db *sql.DB, user, workspace int64, from, to time.Time) ([]Row, error) {
	if user < 1 || workspace < 1 || from.IsZero() || to.IsZero() || from.After(to) {
		return nil, errors.New("invalid daily usage range")
	}
	rows, err := db.QueryContext(ctx, `SELECT `+rowColumns+`
		FROM agent_usage_daily WHERE user_id = ? AND workspace_id = ? AND day >= ? AND day <= ?
		ORDER BY day, source, engine, model, funding`, user, workspace, from.UTC().Format("2006-01-02"), to.UTC().Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

const rowColumns = `day, source, engine, model, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
	input_partial, output_partial, cache_read_partial, cache_write_partial, turns`

type Queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func EachInWorkspace(ctx context.Context, q Queryer, workspace int64, from, to time.Time, each func(user *int64, r Row) error) error {
	if workspace < 1 || from.IsZero() || to.IsZero() || from.After(to) {
		return errors.New("invalid daily usage range")
	}
	rows, err := q.QueryContext(ctx, `SELECT user_id, `+rowColumns+`
		FROM agent_usage_daily WHERE workspace_id = ? AND day >= ? AND day <= ?
		ORDER BY day, user_id, source, engine, model, funding`, workspace, from.UTC().Format("2006-01-02"), to.UTC().Format("2006-01-02"))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var user sql.NullInt64
		r, err := scanRow(rows, &user)
		if err != nil {
			return err
		}
		var who *int64
		if user.Valid {
			who = &user.Int64
		}
		if err := each(who, r); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (f Funding) WorkspacePaid() bool {
	return f == FundingWorkspaceKey || f == FundingWorkspaceCLIAccount
}

func EachWorkspacePaid(ctx context.Context, q Queryer, workspace, user int64, from, to time.Time, each func(r Row) error) error {
	if workspace < 1 || user < 1 || from.IsZero() || to.IsZero() || from.After(to) {
		return errors.New("invalid daily usage range")
	}
	rows, err := q.QueryContext(ctx, `SELECT `+rowColumns+`
		FROM agent_usage_daily WHERE workspace_id = ? AND user_id = ? AND day >= ? AND day <= ? AND funding IN (?, ?)
		ORDER BY day, source, engine, model, funding`, workspace, user, from.UTC().Format("2006-01-02"), to.UTC().Format("2006-01-02"),
		string(FundingWorkspaceKey), string(FundingWorkspaceCLIAccount))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return err
		}
		if err := each(r); err != nil {
			return err
		}
	}
	return rows.Err()
}

func scanRow(rows *sql.Rows, lead ...any) (Row, error) {
	var r Row
	var model, funding string
	dest := append(lead, &r.Day, &r.Source, &r.Engine, &model, &funding, &r.InputTokens, &r.OutputTokens, &r.CacheReadTokens, &r.CacheWriteTokens,
		&r.InputPartial, &r.OutputPartial, &r.CacheReadPartial, &r.CacheWritePartial, &r.Turns)
	if err := rows.Scan(dest...); err != nil {
		return Row{}, err
	}
	if model != "" {
		r.Model = &model
	}
	if funding != "" {
		f := Funding(funding)
		r.Funding = &f
	}
	return r, nil
}
