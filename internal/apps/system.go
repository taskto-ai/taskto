package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var ErrSystemField = errors.New("a system write may only set the fields its contract declares")

type systemFieldError struct{ field, why string }

func (e *systemFieldError) Error() string {
	return ErrSystemField.Error() + ": " + e.field + " " + e.why
}
func (e *systemFieldError) Is(target error) bool { return target == ErrSystemField }

const (
	SystemKindIntegration = "integration"
	SystemKindAgent       = "agent"
	SystemKindPublication = "publication"
)

type SystemActor struct {
	Kind string
	ID   int64
}

func (a SystemActor) column() string { return a.Kind + ":" + strconv.FormatInt(a.ID, 10) }

var systemActionPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

type SystemWrite struct {
	Actor                    SystemActor
	SpaceID, AppID, RecordID int64
	Action                   string
	Declared                 []string
	Set                      map[string]any
	Expected                 *int64
	Guard                    func(ctx context.Context, tx *sql.Tx) error
}

type SystemResult struct {
	Revision int64
	Changed  bool
	Skipped  bool
}

func (s *Service) SystemWrite(ctx context.Context, w SystemWrite) (SystemResult, error) {
	if (w.Actor.Kind != SystemKindIntegration && w.Actor.Kind != SystemKindAgent) || w.Actor.ID < 1 {
		return SystemResult{}, invalidf("a system write needs its actor: an integration or agent and its id")
	}
	if !systemActionPattern.MatchString(w.Action) {
		return SystemResult{}, invalidf("a system write needs the action that caused it, such as payment.succeeded")
	}
	if len(w.Set) == 0 {
		return SystemResult{}, invalidf("a system write sets at least one field")
	}
	if w.Expected != nil && *w.Expected < 1 {
		return SystemResult{}, invalidf("expected revision is a revision, from 1")
	}
	var res SystemResult
	err := s.write(ctx, func(tx *sql.Tx) error {
		var err error
		res, err = s.systemWriteTx(ctx, tx, w, nil)
		return err
	})
	return res, err
}

type systemDecision struct {
	set      map[string]any
	declared []string
	skip     bool
}

func (s *Service) systemWriteTx(ctx context.Context, tx *sql.Tx, w SystemWrite, decide func(def Definition, fields map[string]any) (systemDecision, error)) (SystemResult, error) {
	if w.Guard != nil {
		if err := w.Guard(ctx, tx); err != nil {
			return SystemResult{}, err
		}
	}
	ap, err := launchable(ctx, tx, w.SpaceID, w.AppID)
	if err != nil {
		return SystemResult{}, err
	}
	var archived sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT archived_at FROM spaces WHERE id = ?`, w.SpaceID).Scan(&archived); err != nil {
		return SystemResult{}, err
	}
	if archived.Valid {
		return SystemResult{}, errSpaceArchived
	}
	if ap.liveDef == nil {
		return SystemResult{}, ErrNotPublished
	}
	def := *ap.liveDef
	checkSet := func(set map[string]any, declared []string) error {
		for name := range set {
			if !slices.Contains(declared, name) {
				return &systemFieldError{field: name, why: "isn't declared"}
			}
			f, ok := def.Collection.field(name)
			if !ok {
				return &systemFieldError{field: name, why: "isn't in the app any more"}
			}
			switch f.Type {
			case TypeAttachment, TypeSignature, TypeLocation:
				return &systemFieldError{field: name, why: "is captured by a person"}
			}
		}
		return nil
	}
	if decide == nil {
		if err := checkSet(w.Set, w.Declared); err != nil {
			return SystemResult{}, err
		}
	}

	var data string
	var revision int64
	var creator sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT data, revision, created_by FROM app_rows WHERE id = ? AND app_id = ? AND deleted_at IS NULL`, w.RecordID, w.AppID).
		Scan(&data, &revision, &creator)
	if errors.Is(err, sql.ErrNoRows) {
		return SystemResult{}, ErrNotFound
	}
	if err != nil {
		return SystemResult{}, err
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(data), &fields); err != nil {
		return SystemResult{}, fmt.Errorf("app %d row %d: %w", w.AppID, w.RecordID, err)
	}
	set := w.Set
	if decide != nil {
		d, err := decide(def, fields)
		if err != nil {
			return SystemResult{}, err
		}
		if d.skip {
			return SystemResult{Revision: revision, Skipped: true}, nil
		}
		if len(d.set) == 0 {
			return SystemResult{}, invalidf("a system write sets at least one field")
		}
		if err := checkSet(d.set, d.declared); err != nil {
			return SystemResult{}, err
		}
		set = d.set
	}
	current, err := json.Marshal(fields)
	if err != nil {
		return SystemResult{}, err
	}
	if w.Expected != nil && *w.Expected != revision {
		return SystemResult{}, conflict(w.RecordID, liveRecord{revision: revision, fields: fields}, creator, everything, def)
	}
	next := merged(fields, set)
	if err := paymentMoneyLocked(ctx, tx, s.platform.Payments, w.AppID, w.RecordID, def, fields, next); err != nil {
		return SystemResult{}, err
	}
	if err := def.Collection.Fits(next); err != nil {
		return SystemResult{}, err
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return SystemResult{}, err
	}
	if string(raw) == string(current) {
		return SystemResult{Revision: revision}, nil
	}
	var size int
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(length(CAST(data AS BLOB))), 0) FROM app_rows WHERE app_id = ? AND deleted_at IS NULL`, w.AppID).
		Scan(&size); err != nil {
		return SystemResult{}, err
	}
	if size-len(data)+len(raw) > MaxDataSize {
		return SystemResult{}, appFull(fmt.Sprintf("an app holds at most %d MiB", MaxDataSize>>20))
	}
	at := now()
	var actor any = w.Actor.column()
	var agentEffect any
	if w.Actor.Kind == SystemKindAgent {
		actor, agentEffect = nil, w.Actor.ID
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE app_rows SET data = ?, revision = ?, updated_at = ?, updated_by = NULL, updated_by_agent = 0, updated_via = NULL,
			updated_action = ?, updated_system = ?, updated_agent_effect = ?
		WHERE id = ? AND app_id = ?`,
		string(raw), revision+1, at, w.Action, actor, agentEffect, w.RecordID, w.AppID); err != nil {
		return SystemResult{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO app_row_history (app_id, row_id, revision, operation, data, at, actor, actor_agent, actor_via, actor_system, actor_agent_effect, action)
		VALUES (?, ?, ?, ?, ?, ?, NULL, 0, NULL, ?, ?, ?)`,
		w.AppID, w.RecordID, revision+1, opUpdate, string(raw), at, actor, agentEffect, w.Action); err != nil {
		return SystemResult{}, err
	}
	if err := s.syncRecordReminders(ctx, tx, w.AppID, w.RecordID); err != nil {
		return SystemResult{}, err
	}
	return SystemResult{Revision: revision + 1, Changed: true}, nil
}

type SystemInsertWrite struct {
	Actor             SystemActor
	SpaceID, AppID    int64
	Action            string
	Guard             func(ctx context.Context, tx *sql.Tx) error
	publicationScreen string
}

func (s *Service) systemInsertTx(ctx context.Context, tx *sql.Tx, w SystemInsertWrite, decide func(def Definition) (map[string]any, []string, error)) (int64, error) {
	if (w.Actor.Kind != SystemKindIntegration && w.Actor.Kind != SystemKindPublication) || w.Actor.ID < 1 {
		return 0, invalidf("a system insert needs an integration or publication actor and its id")
	}
	if !systemActionPattern.MatchString(w.Action) {
		return 0, invalidf("a system write needs the action that caused it, such as payment.succeeded")
	}
	if w.Guard != nil {
		if err := w.Guard(ctx, tx); err != nil {
			return 0, err
		}
	}
	ap, err := launchable(ctx, tx, w.SpaceID, w.AppID)
	if err != nil {
		return 0, err
	}
	var archived sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT archived_at FROM spaces WHERE id = ?`, w.SpaceID).Scan(&archived); err != nil {
		return 0, err
	}
	if archived.Valid {
		return 0, errSpaceArchived
	}
	if ap.liveDef == nil {
		return 0, ErrNotPublished
	}
	def := *ap.liveDef
	if decide == nil {
		return 0, invalidf("a system insert sets at least one field")
	}
	set, declared, err := decide(def)
	if err != nil {
		return 0, err
	}
	if w.Actor.Kind == SystemKindPublication {
		var found int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM publications p JOIN spaces s ON s.id = p.space_id AND s.generation = p.space_generation AND s.workspace_id = p.workspace_id WHERE p.id = ? AND p.space_id = ? AND p.kind = 'app_form' AND p.subject = ? AND p.revoked_at IS NULL`, w.Actor.ID, w.SpaceID, fmt.Sprintf("%d:%s", w.AppID, w.publicationScreen)).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrNotFound
		}
		if err != nil {
			return 0, err
		}
		form, err := PublicForm(def, w.publicationScreen)
		if err != nil {
			return 0, err
		}
		declared = declared[:0]
		for _, field := range form.Fields {
			declared = append(declared, field.Name)
		}
	}
	if len(set) == 0 {
		return 0, invalidf("a system insert sets at least one field")
	}
	for name := range set {
		if !slices.Contains(declared, name) {
			return 0, &systemFieldError{field: name, why: "isn't declared"}
		}
		f, ok := def.Collection.field(name)
		if !ok {
			return 0, &systemFieldError{field: name, why: "isn't in the app any more"}
		}
		if !writable(f) {
			return 0, &systemFieldError{field: name, why: "is captured by a person"}
		}
	}
	row := set
	if w.Actor.Kind == SystemKindPublication {
		if row, err = def.Collection.readAnswers(set); err != nil {
			return 0, err
		}
	}
	if err := def.Collection.Fits(row); err != nil {
		return 0, err
	}
	raw, err := json.Marshal(row)
	if err != nil {
		return 0, err
	}
	var count, size int
	if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(length(CAST(data AS BLOB))), 0) FROM app_rows WHERE app_id = ? AND deleted_at IS NULL`, w.AppID).
		Scan(&count, &size); err != nil {
		return 0, err
	}
	if count >= MaxRows || size+len(raw) > MaxDataSize {
		return 0, appFull(fmt.Sprintf("an app holds at most %d rows and %d MiB", MaxRows, MaxDataSize>>20))
	}
	at := now()
	var actor, publication any = w.Actor.column(), nil
	if w.Actor.Kind == SystemKindPublication {
		actor, publication = nil, w.Actor.ID
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO app_rows (id, app_id, data, revision,
			created_at, created_by, created_by_agent, created_via, created_action, created_system, created_publication,
			updated_at, updated_by, updated_by_agent, updated_via, updated_action, updated_system)
		VALUES (max(coalesce((SELECT max(id) FROM app_rows), 0), (SELECT high FROM app_row_ids)) + 1,
			?, ?, 1, ?, NULL, 0, NULL, ?, ?, ?, ?, NULL, 0, NULL, ?, ?) RETURNING id`,
		w.AppID, string(raw), at, w.Action, actor, publication, at, w.Action, actor).Scan(&id); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO app_row_history (app_id, row_id, revision, operation, data, at, actor, actor_agent, actor_via, actor_system, actor_publication, action)
		VALUES (?, ?, 1, ?, ?, ?, NULL, 0, NULL, ?, ?, ?)`,
		w.AppID, id, opInsert, string(raw), at, actor, publication, w.Action); err != nil {
		return 0, err
	}
	if err := s.syncRecordReminders(ctx, tx, w.AppID, id); err != nil {
		return 0, err
	}
	return id, nil
}

func authorOrSystem(id sql.NullInt64, name string, agent bool, via, system sql.NullString, agentEffect sql.NullInt64) *Author {
	if agentEffect.Valid {
		return &Author{System: &SystemAuthor{Kind: SystemKindAgent, ID: agentEffect.Int64}}
	}
	if system.Valid {
		if kind, rest, ok := strings.Cut(system.String, ":"); ok {
			if n, err := strconv.ParseInt(rest, 10, 64); err == nil {
				return &Author{System: &SystemAuthor{Kind: kind, ID: n}}
			}
		}
	}
	return author(id, name, agent, via)
}

func publicationAuthor(id int64, title string) *Author {
	return &Author{System: &SystemAuthor{Kind: SystemKindPublication, ID: id, Name: title}}
}

func (c Collection) readAnswers(set map[string]any) (map[string]any, error) {
	row := make(map[string]any, len(set))
	for name, v := range set {
		f, _ := c.field(name)
		value, present, err := f.parse(v)
		if err != nil {
			return nil, err
		}
		if present {
			row[name] = value
		}
	}
	if len(row) == 0 {
		return nil, invalidf("a system insert sets at least one field")
	}
	return row, nil
}
