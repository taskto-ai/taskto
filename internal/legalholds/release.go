package legalholds

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/recordstore"
	"taskto.ai/taskto/internal/retention"
	"taskto.ai/taskto/internal/serverkey"
)

const (
	releaseReceiptPurpose = "taskto legal_hold_release receipt v1"
	day                   = 24 * time.Hour
)

type Counts struct {
	AuditEvents       int64 `json:"audit_events"`
	DeletedRecords    int64 `json:"deleted_records"`
	HistoryRows       int64 `json:"history_rows"`
	PublicationCopies int64 `json:"publication_copies"`
}

func (c Counts) Any() bool {
	return c.AuditEvents > 0 || c.DeletedRecords > 0 || c.HistoryRows > 0 || c.PublicationCopies > 0
}

func (c Counts) Within(limit Counts) bool {
	return c.AuditEvents <= limit.AuditEvents && c.DeletedRecords <= limit.DeletedRecords && c.HistoryRows <= limit.HistoryRows &&
		c.PublicationCopies <= limit.PublicationCopies
}

func (c Counts) valid() bool {
	return c.AuditEvents >= 0 && c.DeletedRecords >= 0 && c.HistoryRows >= 0 && c.PublicationCopies >= 0
}

type Receipt struct {
	Counts  Counts `json:"counts"`
	Receipt string `json:"receipt"`
	shown   *Counts
}

func (r Receipt) Shown(c Counts) *Receipt {
	r.shown = &c
	return &r
}

type ReleasePreview struct {
	HoldID  int64   `json:"hold_id"`
	Receipt Receipt `json:"receipt"`
}

type Sweeps struct {
	Key   *serverkey.Key
	Audit retention.Policy
	Apps  retention.Policy
}

func (s *Service) Preview(ctx context.Context, workspace, actor, id int64) (ReleasePreview, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ReleasePreview{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := mustAdmin(ctx, tx, workspace, actor); err != nil {
		return ReleasePreview{}, err
	}
	held, err := load(ctx, tx, workspace, id)
	if err != nil {
		return ReleasePreview{}, err
	}
	if held.ReleasedAt != nil {
		return ReleasePreview{}, apierr.New(http.StatusConflict, apierr.CodeLegalHoldReleased, "this legal hold was released already")
	}
	if s.sweeps.Key == nil {
		return ReleasePreview{}, apierr.New(http.StatusServiceUnavailable, apierr.CodeLegalHoldReleaseUnavailable, "a legal hold release can't be previewed on this server")
	}
	counts, _, err := s.counts(ctx, tx, workspace, held, s.now())
	if err != nil {
		return ReleasePreview{}, err
	}
	return ReleasePreview{HoldID: id, Receipt: s.issue(actor, workspace, held, counts)}, nil
}

func (s *Service) auditEvents(ctx context.Context, q retention.Querier, workspace int64, h Hold, now time.Time) (int64, time.Time, error) {
	cutoffs, err := s.auditCutoffs(ctx, q, workspace, now)
	if err != nil {
		return 0, time.Time{}, err
	}
	cutoff, ok := cutoffs.ForWorkspace(workspace)
	if !ok {
		return 0, time.Time{}, nil
	}
	var exempt, from any
	if server, on := cutoffs.ServerCutoff(); on {
		exempt = retention.Stamp(server)
	}
	if h.Kind == KindAuditRange {
		from = *h.From
	}
	var n int64
	err = q.QueryRowContext(ctx, `SELECT count(*) FROM audit_events e
		WHERE e.workspace_id = ? AND e.at < ? AND (NOT `+retention.AuditEventExempt+` OR e.at < ?)
		AND ((? IS NOT NULL AND e.at >= ? AND (? IS NULL OR e.at < ?)) OR `+retention.AuditEventOfHold+`)
		AND NOT `+retention.AuditEventInForceExcept,
		workspace, retention.Stamp(cutoff), exempt, from, from, h.To, h.To, h.ID, h.ID).Scan(&n)
	return n, cutoff, err
}

const keptPublicationCopies = `SELECT n.publication_id FROM publication_snapshots n JOIN publications p ON p.id = n.publication_id
	WHERE p.workspace_id = ? AND p.space_id = ? AND p.space_generation = ? AND p.revoked_at IS NOT NULL`

const dropKeptPublicationCopies = `DELETE FROM publication_snapshots WHERE publication_id IN (` + keptPublicationCopies + `
	AND NOT ` + retention.PublicationCopyHeld + `)`

func (s *Service) counts(ctx context.Context, q retention.Querier, workspace int64, h Hold, now time.Time) (Counts, time.Time, error) {
	events, auditCutoff, err := s.auditEvents(ctx, q, workspace, h, now)
	if err != nil {
		return Counts{}, time.Time{}, err
	}
	switch h.Kind {
	case KindAuditRange:
		return Counts{AuditEvents: events}, auditCutoff, nil
	case KindSpace:
		out := Counts{AuditEvents: events}
		err := q.QueryRowContext(ctx, `SELECT count(*) FROM (`+keptPublicationCopies+`
			AND NOT EXISTS (SELECT 1 FROM legal_holds lh WHERE lh.kind = 'space' AND lh.released_at IS NULL AND lh.id <> ?
				AND lh.workspace_id = p.workspace_id AND lh.space_id = p.space_id AND lh.space_generation = p.space_generation))`,
			workspace, *h.SpaceID, *h.SpaceGeneration, h.ID).Scan(&out.PublicationCopies)
		if err != nil {
			return Counts{}, time.Time{}, err
		}
		err = q.QueryRowContext(ctx, `SELECT count(*) FROM record_history hh
			JOIN records r ON r.id = hh.record_id JOIN record_collections c ON c.id = hh.collection_id
			WHERE c.space_id = ? AND c.space_generation = ? AND r.version > ? AND hh.version <= r.version - ?
			AND NOT `+retention.SpaceRecordInForceExcept,
			*h.SpaceID, *h.SpaceGeneration, recordstore.MaxRevisions, recordstore.MaxRevisions, h.ID).Scan(&out.HistoryRows)
		if err != nil {
			return Counts{}, time.Time{}, err
		}
		cutoff, ok, err := s.cutoff(ctx, q, workspace, h, now)
		if err != nil || !ok {
			return out, time.Time{}, err
		}
		err = q.QueryRowContext(ctx, `SELECT count(*) FROM records r JOIN record_collections c ON c.id = r.collection_id
			WHERE c.space_id = ? AND c.space_generation = ? AND r.deleted_at IS NOT NULL AND r.deleted_at < ?
			AND NOT `+retention.SpaceRecordInForceExcept,
			*h.SpaceID, *h.SpaceGeneration, retention.Stamp(cutoff), h.ID).Scan(&out.DeletedRecords)
		return out, cutoff, err
	}
	return Counts{}, time.Time{}, nil
}

func (s *Service) auditCutoffs(ctx context.Context, q retention.Querier, workspace int64, now time.Time) (retention.WorkspaceCutoffs, error) {
	if s.sweeps.Audit == nil {
		return retention.WorkspaceCutoffs{}, errors.New("legal holds: the retention of what a hold covers is not wired")
	}
	decision, err := s.sweeps.Audit(ctx, q)
	if err != nil {
		return retention.WorkspaceCutoffs{}, err
	}
	windows, err := retention.WorkspaceWindows(ctx, q)
	if err != nil {
		return retention.WorkspaceCutoffs{}, err
	}
	return retention.ResolveWorkspaces(decision, windows, now), nil
}

func (s *Service) cutoff(ctx context.Context, q retention.Querier, workspace int64, h Hold, now time.Time) (time.Time, bool, error) {
	if h.Kind != KindSpace {
		cutoffs, err := s.auditCutoffs(ctx, q, workspace, now)
		if err != nil {
			return time.Time{}, false, err
		}
		at, ok := cutoffs.ForWorkspace(workspace)
		return at, ok, nil
	}
	policy := s.sweeps.Apps
	if policy == nil {
		return time.Time{}, false, errors.New("legal holds: the retention of what a hold covers is not wired")
	}
	decision, err := policy(ctx, q)
	if err != nil {
		return time.Time{}, false, err
	}
	windows, err := retention.SpaceWindows(ctx, q)
	if err != nil {
		return time.Time{}, false, err
	}
	at, ok := retention.Resolve(decision, windows, now).ForSpace(*h.SpaceID, *h.SpaceGeneration)
	return at, ok, nil
}

func dropPublicationCopies(ctx context.Context, tx *sql.Tx, workspace int64, h Hold) error {
	if h.Kind != KindSpace {
		return nil
	}
	_, err := tx.ExecContext(ctx, dropKeptPublicationCopies, workspace, *h.SpaceID, *h.SpaceGeneration)
	return err
}

func (s *Service) recordRelease(ctx context.Context, tx *sql.Tx, workspace, id int64, asOf string, cutoff time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO legal_hold_releases (hold_id, workspace_id, as_of, deleted_before) VALUES (?, ?, ?, ?)`,
		id, workspace, asOf, retention.Stamp(cutoff))
	return err
}

func (s *Service) mac(actor, workspace int64, h Hold, c Counts) []byte {
	generation := ""
	if h.SpaceGeneration != nil {
		generation = strconv.FormatInt(*h.SpaceGeneration, 10)
	}
	var msg []byte
	for _, field := range []string{
		strconv.FormatInt(actor, 10), strconv.FormatInt(workspace, 10), strconv.FormatInt(h.ID, 10), h.Kind, h.PlacedAt, generation, "in_force",
		strconv.FormatInt(c.AuditEvents, 10), strconv.FormatInt(c.DeletedRecords, 10), strconv.FormatInt(c.HistoryRows, 10),
		strconv.FormatInt(c.PublicationCopies, 10),
	} {
		msg = binary.AppendUvarint(msg, uint64(len(field)))
		msg = append(msg, field...)
	}
	return s.sweeps.Key.MAC(releaseReceiptPurpose, msg)
}

func (s *Service) issue(actor, workspace int64, h Hold, c Counts) Receipt {
	return Receipt{Counts: c, Receipt: hex.EncodeToString(s.mac(actor, workspace, h, c))}
}

func (s *Service) receiptHolds(actor, workspace int64, h Hold, r *Receipt, current Counts) bool {
	if r == nil || r.shown == nil || *r.shown != r.Counts || s.sweeps.Key == nil || !r.Counts.valid() || !current.Within(r.Counts) {
		return false
	}
	got, err := hex.DecodeString(r.Receipt)
	if err != nil {
		return false
	}
	return hmac.Equal(got, s.mac(actor, workspace, h, r.Counts))
}

func confirmationRequired(c Counts) error {
	return apierr.New(http.StatusConflict, apierr.CodeLegalHoldReleaseConfirmationRequired,
		"releasing this legal hold lets the next sweeps remove records, so it needs the preview first",
		apierr.Params{"audit_events": c.AuditEvents, "deleted_records": c.DeletedRecords, "history_rows": c.HistoryRows, "publication_copies": c.PublicationCopies})
}
