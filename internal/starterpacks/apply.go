package starterpacks

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/secretscan"
)

const timeFormat = "2006-01-02T15:04:05.000Z"

type Boards interface {
	CreateBoardTx(ctx context.Context, tx *sql.Tx, a boards.Actor, spaceID int64, name string) (boards.Board, error)
}

type ItemResult struct {
	Key    string      `json:"key"`
	Kind   Kind        `json:"kind"`
	State  State       `json:"state"`
	Reason Reason      `json:"reason,omitempty"`
	Code   apierr.Code `json:"code,omitempty"`

	SecretFindings []secretscan.Finding `json:"secret_findings,omitempty"`
}

type Result struct {
	PackID        string       `json:"pack_id"`
	PackVersion   int          `json:"pack_version"`
	Locale        string       `json:"locale"`
	Created       int          `json:"created"`
	AppliedBefore int          `json:"applied_before"`
	Skipped       int          `json:"skipped"`
	Refused       int          `json:"refused"`
	Items         []ItemResult `json:"items" apitypes:"nonnull"`
}

func (s *Service) supportedNow(k Kind) bool {
	return k == KindSpace || k == KindBoard || k == KindGlossary || (k == KindSkill && s.skills != nil) || (k == KindApp && s.apps != nil)
}

func (s *Service) Apply(ctx context.Context, caller, workspace int64, packID, locale string, selected []string, digest string) (Result, error) {
	var result Result
	err := s.withGlossaries(ctx, workspace, func(files glossaryFiles) (err error) {
		result, err = s.applyWith(ctx, files, caller, workspace, packID, locale, selected, digest)
		return err
	})
	return result, err
}

func (s *Service) applyWith(ctx context.Context, files glossaryFiles, caller, workspace int64, packID, locale string, selected []string, digest string) (Result, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = tx.Rollback() }()
	plan, p, err := s.plan(ctx, tx, files, caller, workspace, packID, locale, selected)
	if err != nil {
		return Result{}, err
	}
	if plan.Digest != digest && !settled(plan, selected) {
		return Result{}, apierr.New(http.StatusConflict, apierr.CodeStarterPackChanged, "the pack's plan changed since it was previewed")
	}
	result := Result{PackID: plan.PackID, PackVersion: plan.PackVersion, Locale: plan.Locale, Items: make([]ItemResult, 0, len(plan.Items))}
	making := 0
	for _, it := range plan.Items {
		if it.State == StateCreate && s.supportedNow(it.Kind) {
			making++
		}
	}
	if making == 0 {
		for _, it := range plan.Items {
			result.add(s.unsupported(it))
		}
		result.tally()
		if err := s.endOrphans(ctx, tx, workspace, p.orphans); err != nil {
			return Result{}, err
		}
		return result, tx.Commit()
	}
	started := s.now().UTC().Format(timeFormat)
	var application int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO starter_pack_applications (workspace_id, pack_id, pack_version, locale, applied_by, state, started_at)
		VALUES (?, ?, ?, ?, ?, 'running', ?) RETURNING id`, workspace, plan.PackID, plan.PackVersion, plan.Locale, caller, started).Scan(&application); err != nil {
		return Result{}, err
	}
	if err := s.endOrphans(ctx, tx, workspace, p.orphans); err != nil {
		return Result{}, err
	}
	var writes []itemWrite
	var installs []appInstall
	for _, it := range plan.Items {
		if it.State != StateCreate || !s.supportedNow(it.Kind) {
			result.add(s.unsupported(it))
			continue
		}
		if it.Kind == KindGlossary || it.Kind == KindSkill {
			writes = append(writes, itemWrite{at: len(result.Items), item: it, space: p.ledger[it.Parent]})
			result.add(it)
			continue
		}
		if it.Kind == KindApp {
			installs = append(installs, s.appInstall(len(result.Items), it, p.ledger))
			result.add(it)
			continue
		}
		entry, err := p.create(ctx, it, caller)
		if err != nil {
			return Result{}, err
		}
		if s.afterObject != nil {
			if err := s.afterObject(it); err != nil {
				return Result{}, err
			}
		}
		if err := insertItem(ctx, tx, workspace, plan.PackID, it.Key, application, entry, s.now()); err != nil {
			return Result{}, err
		}
		p.ledger[it.Key] = entry
		it.State = StateCreated
		result.add(it)
	}
	if len(writes)+len(installs) == 0 {
		if err := s.finish(ctx, tx, application, caller, workspace, &result); err != nil {
			return Result{}, err
		}
		return result, tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE starter_pack_applications SET spaces = ?, boards = ? WHERE id = ?`,
		result.made(KindSpace), result.made(KindBoard), application); err != nil {
		return Result{}, err
	}
	s.hold(application, true)
	defer s.hold(application, false)
	if err := tx.Commit(); err != nil {
		return Result{}, err
	}
	if s.afterCommit != nil {
		if err := s.afterCommit(); err != nil {
			return Result{}, err
		}
	}
	for _, w := range writes {
		if w.item.Kind == KindSkill {
			result.Items[w.at] = s.writeSkill(ctx, caller, workspace, application, result.PackID, result.PackVersion, w)
		} else {
			result.Items[w.at] = s.writeGlossary(ctx, caller, workspace, w, p.adopt)
		}
		if s.afterWrite != nil {
			if err := s.afterWrite(w.item); err != nil {
				return Result{}, err
			}
		}
	}
	for _, w := range installs {
		result.Items[w.at] = s.installApp(ctx, caller, workspace, application, plan.PackID, plan.Locale, w)
		if s.afterWrite != nil {
			if err := s.afterWrite(w.item); err != nil {
				return Result{}, err
			}
		}
	}
	return result, s.settle(ctx, caller, workspace, application, writes, &result)
}

func (s *Service) finish(ctx context.Context, tx *sql.Tx, application, caller, workspace int64, result *Result) error {
	result.tally()
	if _, err := tx.ExecContext(ctx, `UPDATE starter_pack_applications SET state = 'finished', finished_at = ?, spaces = ?, boards = ?, glossaries = ?, skills = ?, apps = ? WHERE id = ?`,
		s.now().UTC().Format(timeFormat), result.made(KindSpace), result.made(KindBoard), result.made(KindGlossary), result.made(KindSkill), result.made(KindApp), application); err != nil {
		return err
	}
	if result.made(KindSpace)+result.made(KindBoard)+result.made(KindGlossary)+result.made(KindSkill)+result.made(KindApp) == 0 {
		return nil
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: caller, Action: audit.StarterPackApplied,
		TargetType: audit.TargetWorkspace, Target: workspace, Details: audit.Details{
			"pack": result.PackID, "pack_version": result.PackVersion, "locale": result.Locale,
			"created": result.Created, "applied_before": result.AppliedBefore, "skipped": result.Skipped, "refused": result.Refused,
		}})
}

func insertItem(ctx context.Context, tx *sql.Tx, workspace int64, pack, key string, application int64, e ledgerEntry, at time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO starter_pack_items (workspace_id, pack_id, item_key, kind, object_id, object_generation, application_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, workspace, pack, key, string(e.kind), e.object, e.generation, application, at.UTC().Format(timeFormat))
	return err
}

func settled(plan Plan, selected []string) bool {
	chosen := map[string]bool{}
	for _, k := range selected {
		chosen[k] = true
	}
	for _, it := range plan.Items {
		if it.State == StateCreate {
			return false
		}
		if chosen[it.Key] && it.State != StateApplied && it.State != StateRemoved {
			return false
		}
	}
	return true
}

func (s *Service) unsupported(it Item) Item {
	if it.State == StateCreate && !s.supportedNow(it.Kind) {
		it.State, it.Reason = StateRefused, ReasonNotSupportedYet
	}
	return it
}

func (r *Result) add(it Item) {
	r.Items = append(r.Items, ItemResult{Key: it.Key, Kind: it.Kind, State: it.State, Reason: it.Reason})
}

func (r *Result) tally() {
	r.Created, r.AppliedBefore, r.Skipped, r.Refused = 0, 0, 0, 0
	for _, it := range r.Items {
		switch it.State {
		case StateCreated:
			r.Created++
		case StateApplied, StateRemoved, StateAdopted:
			r.AppliedBefore++
		case StateRefused:
			r.Refused++
		default:
			r.Skipped++
		}
	}
}

func (r Result) made(kind Kind) int {
	n := 0
	for _, it := range r.Items {
		if it.Kind == kind && (it.State == StateCreated || it.State == StateAdopted) {
			n++
		}
	}
	return n
}

func (p *preview) create(ctx context.Context, it Item, caller int64) (ledgerEntry, error) {
	if it.Kind == KindSpace {
		id, generation, err := p.access.CreateSharedTx(ctx, p.tx, p.workspace, caller, it.Name)
		return ledgerEntry{kind: KindSpace, object: id, generation: sql.NullInt64{Int64: generation, Valid: true}}, err
	}
	parent, ok := p.ledger[it.Parent]
	if !ok || parent.kind != KindSpace {
		return ledgerEntry{}, errors.New("a board's space is not in the ledger")
	}
	b, err := p.boards.CreateBoardTx(ctx, p.tx, boards.Actor{UserID: caller}, parent.object, it.Name)
	return ledgerEntry{kind: KindBoard, object: b.ID, generation: parent.generation}, err
}
