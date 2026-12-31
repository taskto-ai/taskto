package conversations

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/providers"
)

const (
	childCapacity = 3
	childLimit    = 32
	childOpen     = "state IN ('queued','starting','running','stopping')"
)

var (
	ErrChildRequest    = errors.New("invalid child conversation request")
	ErrChildFolder     = errors.New("another child has reserved this folder")
	ErrChildDependency = errors.New("child dependency is unavailable")
	ErrChildLimit      = errors.New("child conversation queue full")
)

type ChildRequest struct {
	Key, Title, Prompt string
	delegation         int64
	Space              int64
	Folder             string
	Model              agentrt.ModelRef
	DependsOn          []int64
}

func privatePrincipal(ctx context.Context, q Querier, p Principal) error {
	current, err := PrincipalOf(ctx, q, p.Conversation)
	if err != nil {
		return err
	}
	if current != p {
		return ErrInactive
	}
	var shared bool
	if err := q.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?)", p.Conversation).Scan(&shared); err != nil {
		return err
	}
	if shared {
		return ErrShared
	}
	return nil
}

func (s *Service) childSpace(ctx context.Context, tx *sql.Tx, p Principal, id int64) (int64, error) {
	if err := privatePrincipal(ctx, tx, p); err != nil {
		return 0, err
	}
	sp, err := s.childAccess.CheckTx(ctx, tx, p.User, id)
	if err != nil {
		return 0, err
	}
	if sp.WorkspaceID != p.Workspace || sp.ArchivedAt != nil || !sp.Access.Allows(access.Write) {
		return 0, access.ErrNotFound
	}
	return sp.Generation, nil
}

func (s *Service) QueueChild(ctx context.Context, p Principal, r ChildRequest) (int64, error) {
	release, err := s.gate.Use(ctx, p.Conversation)
	if err != nil {
		return 0, err
	}
	defer release()
	unlock, err := s.lockChildQueue(ctx, p.Conversation)
	if err != nil {
		return 0, err
	}
	defer unlock()
	return s.queueChild(ctx, p, r)
}

func (s *Service) queueChild(ctx context.Context, p Principal, r ChildRequest) (int64, error) {
	title, ok := cleanTitle(r.Title)
	if s.childAccess == nil || !ok || strings.TrimSpace(r.Key) == "" || len(r.Key) > 200 || !utf8.ValidString(r.Key) ||
		strings.TrimSpace(r.Prompt) == "" || len(r.Prompt) > maxBody || !utf8.ValidString(r.Prompt) ||
		len(r.Folder) > 1024 || !utf8.ValidString(r.Folder) || r.Folder != "" && access.CheckName(r.Folder) != nil ||
		len(r.Model.Provider) > 256 || len(r.Model.ModelID) > 512 || !utf8.ValidString(r.Model.Provider+r.Model.ModelID) ||
		len(r.DependsOn) > childLimit {
		return 0, ErrChildRequest
	}
	body, err := json.Marshal(r)
	if err != nil {
		return 0, err
	}
	hash := sha256.Sum256(body)
	r.Title = title
	if r.Model != (agentrt.ModelRef{}) {
		return s.insertChild(ctx, p, r, hash, 0)
	}
	gen, id, err := s.childModelSource(ctx, p, r, hash)
	if err != nil || id != 0 {
		return id, err
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return 0, err
	}
	m, err := rt.Model(ctx, p.AgentConversation)
	if err != nil {
		return 0, runtimeError(ctx, err)
	}
	r.Model = m.ModelRef
	return s.insertChild(ctx, p, r, hash, gen)
}

func (s *Service) childModelSource(ctx context.Context, p Principal, r ChildRequest, hash [32]byte) (int64, int64, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	gen, err := s.childSpace(ctx, tx, p, r.Space)
	if err != nil {
		return 0, 0, err
	}
	id, err := priorChild(ctx, tx, p.Conversation, r.Key, hash, gen)
	return gen, id, err
}

func priorChild(ctx context.Context, tx *sql.Tx, parent int64, key string, hash [32]byte, gen int64) (int64, error) {
	var id, generation int64
	var prior []byte
	err := tx.QueryRowContext(ctx, `SELECT id, fingerprint, generation FROM conversation_children WHERE parent_id = ? AND request_key = ?`, parent, key).Scan(&id, &prior, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !bytes.Equal(hash[:], prior) || gen != generation {
		return 0, ErrChildRequest
	}
	return id, nil
}

func (s *Service) insertChild(ctx context.Context, p Principal, r ChildRequest, hash [32]byte, expected int64) (int64, error) {
	if r.Model.Provider == "" || r.Model.ModelID == "" || providers.IsComputer(r.Model.Provider) {
		return 0, ErrModelUnknown
	}
	coding := isCLIProvider(r.Model.Provider)
	if !coding {
		if err := s.usableModel(ctx, p.User, p.Workspace, r.Model.Provider, r.Model.ModelID); err != nil {
			return 0, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	gen, err := s.childSpace(ctx, tx, p, r.Space)
	if err != nil {
		return 0, err
	}
	if expected != 0 && gen != expected {
		return 0, access.ErrNotFound
	}
	id, err := priorChild(ctx, tx, p.Conversation, r.Key, hash, gen)
	if err != nil || id != 0 {
		return id, err
	}
	if r.delegation != 0 {
		var permitted bool
		var jobs int
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_delegations WHERE id=?1 AND parent_id=?2 AND closed=0 AND joined=0),
 (SELECT count(*) FROM conversation_children WHERE delegation=?1)`, r.delegation, p.Conversation).Scan(&permitted, &jobs); err != nil || !permitted {
			return 0, ErrInactive
		}
		if jobs >= delegationJobs {
			return 0, ErrChildLimit
		}
	}
	if coding {
		if err := s.mayUseChildAccount(ctx, tx, p, r.delegation, r.Model); err != nil {
			return 0, err
		}
		if r.Folder != "" {
			return 0, ErrChildCoding
		}
	}
	folder := norm.NFC.String(cases.Fold().String(r.Folder))
	if err := childRoom(ctx, tx, p, gen, folder); err != nil {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO conversation_children
		(parent_id, owner_id, workspace_id, parent_agent, request_key, fingerprint, space_id, generation, folder, title, prompt, provider, model, effort, delegation, target)
		SELECT id, owner_id, workspace_id, agent_id, ?, ?, ?, ?, ?, ?, ?, ?, ?, coalesce(effort, ''), NULLIF(?,0), ? FROM conversations
		WHERE id = ? AND origin_kind IS NOT 'child' RETURNING id`,
		r.Key, hash[:], r.Space, gen, folder, r.Title, r.Prompt, r.Model.Provider, r.Model.ModelID, r.delegation, r.Folder, p.Conversation).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrChildRequest
	}
	if err != nil {
		return 0, err
	}
	for i, dep := range r.DependsOn {
		if dep >= id || slices.Contains(r.DependsOn[:i], dep) {
			return 0, ErrChildDependency
		}
		var accepted int64
		err := tx.QueryRowContext(ctx, `INSERT INTO conversation_dependencies (parent_id, child_id, prerequisite)
			SELECT parent_id, ?, id FROM conversation_children WHERE parent_id = ? AND id = ? AND state IN ('queued', 'starting', 'running', 'done')
			RETURNING prerequisite`, id, p.Conversation, dep).Scan(&accepted)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrChildDependency
		}
		if err != nil {
			return 0, err
		}
	}
	if err := s.armChildren(ctx, tx, p.User, p.Workspace); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.sched.Wake()
	return id, nil
}

func childRoom(ctx context.Context, tx *sql.Tx, p Principal, generation int64, folder string) error {
	var busy bool
	var count int
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM (SELECT generation,folder FROM conversation_children WHERE `+childOpen+` UNION ALL SELECT generation,folder FROM conversation_child_aborts) WHERE generation = ?1
		AND folder <> '' AND ?2 <> '' AND (instr(folder || '/', ?2 || '/') = 1 OR instr(?2 || '/', folder || '/') = 1)),
		(SELECT count(*) FROM conversation_children WHERE owner_id = ?3 AND `+childOpen+`)`, generation, folder, p.User).Scan(&busy, &count)
	switch {
	case err != nil:
		return err
	case busy:
		return ErrChildFolder
	case count >= childLimit:
		return ErrChildLimit
	}
	return nil
}
