package legalholds

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/retention"
)

const (
	KindSpace      = "space"
	KindAuditRange = "audit_range"

	MaxLabel     = 80
	MaxInForce   = 200
	MaxListed    = 1000
	StateInForce = "in_force"
)

type Person struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type Hold struct {
	ID              int64   `json:"id"`
	Kind            string  `json:"kind"`
	SpaceID         *int64  `json:"space_id"`
	SpaceGeneration *int64  `json:"space_generation"`
	From            *string `json:"from"`
	To              *string `json:"to"`
	Label           string  `json:"label"`
	PlacedAt        string  `json:"placed_at"`
	PlacedBy        *Person `json:"placed_by"`
	ReleasedAt      *string `json:"released_at"`
	ReleasedBy      *Person `json:"released_by"`
}

type List struct {
	Holds []Hold `json:"holds" apitypes:"nonnull"`
}

type Input struct {
	Kind            string  `json:"kind"`
	SpaceID         *int64  `json:"space_id"`
	SpaceGeneration *int64  `json:"space_generation"`
	From            *string `json:"from"`
	To              *string `json:"to"`
	Label           string  `json:"label"`
}

type Service struct {
	db     *sql.DB
	sweeps Sweeps
	now    func() time.Time
}

func New(db *sql.DB, sweeps Sweeps) *Service { return &Service{db: db, sweeps: sweeps, now: time.Now} }

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Service) List(ctx context.Context, workspace int64, state string) (List, error) {
	where := ""
	if state == StateInForce {
		where = ` AND h.released_at IS NULL`
	} else if state != "" {
		return List{}, apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, "the state is in_force or left out")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return List{}, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, selectHold+` WHERE h.workspace_id = ?`+where+` ORDER BY h.id DESC LIMIT ?`, workspace, MaxListed)
	if err != nil {
		return List{}, err
	}
	defer func() { _ = rows.Close() }()
	out := List{Holds: []Hold{}}
	for rows.Next() {
		h, err := scanHold(rows)
		if err != nil {
			return List{}, err
		}
		out.Holds = append(out.Holds, h)
	}
	return out, rows.Err()
}

func (s *Service) PlaceTx(ctx context.Context, tx *sql.Tx, workspace, actor int64, in Input) (Hold, error) {
	in, err := Check(in)
	if err != nil {
		return Hold{}, err
	}
	if err := mustAdmin(ctx, tx, workspace, actor); err != nil {
		return Hold{}, err
	}
	if in.Kind == KindSpace {
		if err := checkSpace(ctx, tx, workspace, *in.SpaceID, *in.SpaceGeneration); err != nil {
			return Hold{}, err
		}
	}
	var inForce int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM legal_holds WHERE workspace_id = ? AND released_at IS NULL`, workspace).Scan(&inForce); err != nil {
		return Hold{}, err
	}
	if inForce >= MaxInForce {
		return Hold{}, apierr.New(http.StatusConflict, apierr.CodeLegalHoldLimit, "a workspace keeps at most 200 legal holds in force")
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation, range_from, range_to, label, created_at, placed_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		workspace, in.Kind, in.SpaceID, in.SpaceGeneration, in.From, in.To, in.Label, retention.Stamp(s.now()), actor).Scan(&id)
	if err != nil {
		return Hold{}, err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.LegalHoldPlaced, TargetType: audit.TargetLegalHold, Target: id,
		Details: audit.Details{"kind": in.Kind},
	}); err != nil {
		return Hold{}, err
	}
	return load(ctx, tx, workspace, id)
}

func (s *Service) ReleaseTx(ctx context.Context, tx *sql.Tx, workspace, actor, id int64, receipt *Receipt) (Hold, error) {
	if err := mustAdmin(ctx, tx, workspace, actor); err != nil {
		return Hold{}, err
	}
	held, err := load(ctx, tx, workspace, id)
	if err != nil {
		return Hold{}, err
	}
	if held.ReleasedAt != nil {
		return Hold{}, apierr.New(http.StatusConflict, apierr.CodeLegalHoldReleased, "this legal hold was released already")
	}
	now := s.now()
	counts, cutoff, err := s.counts(ctx, tx, workspace, held, now)
	if err != nil {
		return Hold{}, err
	}
	if counts.Any() && !s.receiptHolds(actor, workspace, held, receipt, counts) {
		return Hold{}, confirmationRequired(counts)
	}
	releasedAt := retention.Stamp(now)
	if _, err := tx.ExecContext(ctx, `UPDATE legal_holds SET released_at = ?, released_by = ? WHERE id = ? AND workspace_id = ? AND released_at IS NULL`,
		releasedAt, actor, id, workspace); err != nil {
		return Hold{}, err
	}
	if !cutoff.IsZero() {
		if err := s.recordRelease(ctx, tx, workspace, id, releasedAt, cutoff); err != nil {
			return Hold{}, err
		}
	}
	if err := dropPublicationCopies(ctx, tx, workspace, held); err != nil {
		return Hold{}, err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.LegalHoldReleased, TargetType: audit.TargetLegalHold, Target: id,
		Details: audit.Details{"kind": held.Kind, "audit_events": counts.AuditEvents, "deleted_records": counts.DeletedRecords, "history_rows": counts.HistoryRows,
			"publication_copies": counts.PublicationCopies},
	}); err != nil {
		return Hold{}, err
	}
	return load(ctx, tx, workspace, id)
}

func Check(in Input) (Input, error) {
	switch in.Kind {
	case KindSpace:
		if in.SpaceID == nil || *in.SpaceID <= 0 || in.SpaceGeneration == nil || *in.SpaceGeneration <= 0 || in.From != nil || in.To != nil {
			return Input{}, apierr.New(http.StatusBadRequest, apierr.CodeLegalHoldKind, "a hold on a space names the space and its generation and no range")
		}
	case KindAuditRange:
		if in.SpaceID != nil || in.SpaceGeneration != nil || in.From == nil {
			return Input{}, apierr.New(http.StatusBadRequest, apierr.CodeLegalHoldKind, "a hold on the audit log names where the range starts and no space")
		}
		from, err := stamp(*in.From)
		if err != nil {
			return Input{}, err
		}
		in.From = &from
		if in.To != nil {
			to, err := stamp(*in.To)
			if err != nil {
				return Input{}, err
			}
			if to <= from {
				return Input{}, rangeError()
			}
			in.To = &to
		}
	default:
		return Input{}, apierr.New(http.StatusBadRequest, apierr.CodeLegalHoldKind, "a hold is on a space or on a range of the audit log")
	}
	label := strings.TrimSpace(in.Label)
	if utf8.RuneCountInString(label) > MaxLabel || strings.IndexFunc(label, hiddenRune) >= 0 {
		return Input{}, apierr.New(http.StatusBadRequest, apierr.CodeLegalHoldLabel, "a label is at most 80 characters on one line")
	}
	in.Label = label
	return in, nil
}

func hiddenRune(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

func rangeError() error {
	return apierr.New(http.StatusBadRequest, apierr.CodeLegalHoldRange, "a range starts and ends at times like 2026-01-31T00:00:00.000Z, the end after the start")
}

func stamp(v string) (string, error) {
	t, err := time.Parse(retention.StampFormat, v)
	if err != nil {
		return "", rangeError()
	}
	return retention.Stamp(t), nil
}

func mustAdmin(ctx context.Context, q querier, workspace, actor int64) error {
	role, member, err := auth.MemberRole(ctx, q, workspace, actor)
	if err != nil {
		return err
	}
	if !member || role != auth.RoleAdmin {
		return apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	}
	return nil
}

func checkSpace(ctx context.Context, q querier, workspace, space, generation int64) error {
	var current int64
	err := q.QueryRowContext(ctx, `SELECT generation FROM spaces WHERE id = ? AND workspace_id = ? AND kind = 'shared'`, space, workspace).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.New(http.StatusNotFound, apierr.CodeLegalHoldSpaceNotFound, "this shared space doesn't exist in this workspace")
	}
	if err != nil {
		return err
	}
	if current != generation {
		return apierr.New(http.StatusConflict, apierr.CodeLegalHoldSpaceChanged, "this is not the shared space that was meant: it was removed and its number used again")
	}
	return nil
}

const selectHold = `SELECT h.id, h.kind, h.space_id, h.space_generation, h.range_from, h.range_to, h.label, h.created_at,
		h.placed_by, pu.name, h.released_at, h.released_by, ru.name
	FROM legal_holds h
	LEFT JOIN users pu ON pu.id = h.placed_by
	LEFT JOIN users ru ON ru.id = h.released_by`

type scanner interface{ Scan(dest ...any) error }

func scanHold(r scanner) (Hold, error) {
	var h Hold
	var placedBy, releasedBy sql.NullInt64
	var placedName, releasedName sql.NullString
	if err := r.Scan(&h.ID, &h.Kind, &h.SpaceID, &h.SpaceGeneration, &h.From, &h.To, &h.Label, &h.PlacedAt,
		&placedBy, &placedName, &h.ReleasedAt, &releasedBy, &releasedName); err != nil {
		return Hold{}, err
	}
	if placedBy.Valid {
		h.PlacedBy = &Person{ID: placedBy.Int64, Name: placedName.String}
	}
	if releasedBy.Valid {
		h.ReleasedBy = &Person{ID: releasedBy.Int64, Name: releasedName.String}
	}
	return h, nil
}

func load(ctx context.Context, q querier, workspace, id int64) (Hold, error) {
	h, err := scanHold(q.QueryRowContext(ctx, selectHold+` WHERE h.id = ? AND h.workspace_id = ?`, id, workspace))
	if errors.Is(err, sql.ErrNoRows) {
		return Hold{}, apierr.New(http.StatusNotFound, apierr.CodeLegalHoldNotFound, "this legal hold doesn't exist in this workspace")
	}
	return h, err
}

func (s *Service) SpaceInForce(ctx context.Context, space, generation int64) (bool, error) {
	var held int
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM legal_holds h
		JOIN spaces sp ON sp.id = h.space_id AND sp.generation = h.space_generation
		WHERE h.kind = 'space' AND h.released_at IS NULL AND h.space_id = ?
			AND (? = 0 OR h.space_generation = ?))`, space, generation, generation).Scan(&held)
	return held == 1, err
}
