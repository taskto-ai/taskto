package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/access"
)

type ToolReads int

const (
	ToolReadsUnknown ToolReads = iota
	ToolReadsNamedSpace
	ToolReadsFoundSpaces
	ToolReadsChats
	ToolReadsNoSpace
)

func (s *Service) SetToolReads(reads func(tool string) ToolReads) { s.toolReads = reads }

type readsProof int

const (
	provenNone readsProof = iota
	unproven
	provenRead
)

type toolStep struct {
	id, tool string
	result   bool
	failed   bool
	private  bool
	named    bool
	found    readsProof
}

type privateReadScan struct {
	reads func(tool string) ToolReads
	space int64
	proof readsProof
	page  []toolStep
	pages [][]toolStep
}

func (p *privateReadScan) saw(proof readsProof) { p.proof = max(p.proof, proof) }

func (p *privateReadScan) endPage() {
	p.pages = append(p.pages, p.page)
	p.page = nil
}

func (p *privateReadScan) observe(entry legacyEntry) {
	switch entry.Kind {
	case "pi.user", "pi.assistant", "pi.system", "pi.tool-result", compactionKind, copyKind, noteKind:
	case inputKind:
		p.saw(inputProof(entry.Data))
	default:
		p.saw(unproven)
	}
	for _, m := range entry.Model {
		switch m.Role {
		case "user", "system":
		case "assistant":
			p.calls(m.Content)
		case "toolResult":
			step := toolStep{id: m.ToolCallID, tool: m.ToolName, result: true, failed: m.IsError}
			if p.rule(m.ToolName) == ToolReadsFoundSpaces && !m.IsError {
				step.found = p.hits(m.Content)
			}
			p.page = append(p.page, step)
		default:
			p.saw(unproven)
		}
	}
}

func inputProof(data json.RawMessage) readsProof {
	var in struct {
		Provider string            `json:"provider"`
		Attached []json.RawMessage `json:"attached"`
	}
	if recordsPrivateInput(data) || len(data) > 0 && json.Unmarshal(data, &in) != nil || len(in.Attached) > 0 || isCLIProvider(in.Provider) {
		return unproven
	}
	return provenNone
}

func (p *privateReadScan) calls(content json.RawMessage) {
	var text string
	if len(content) == 0 || json.Unmarshal(content, &text) == nil {
		return
	}
	var parts []legacyPart
	if json.Unmarshal(content, &parts) != nil {
		p.saw(unproven)
		return
	}
	for _, part := range parts {
		if part.Type == "toolCall" {
			step := toolStep{id: part.ID, tool: part.Name}
			step.named, step.private = p.spacesIn(part.Arguments)
			p.page = append(p.page, step)
		}
	}
}

func (p *privateReadScan) spacesIn(args json.RawMessage) (named, private bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(args, &fields) != nil {
		return false, false
	}
	for key, value := range fields {
		if !slices.ContainsFunc(toolSpaceKeys, func(k string) bool { return strings.EqualFold(k, key) }) {
			continue
		}
		var id int64
		if json.Unmarshal(value, &id) != nil || id < 0 {
			return false, false
		}
		named = named || id > 0
		private = private || id > 0 && id == p.space
	}
	return named, private
}

func (p *privateReadScan) hits(content json.RawMessage) readsProof {
	var text string
	if json.Unmarshal(content, &text) != nil {
		text = textOf(content)
	}
	var reply struct {
		Results *[]struct {
			Space int64 `json:"space_id"`
		} `json:"results"`
	}
	if json.Unmarshal([]byte(text), &reply) != nil || reply.Results == nil {
		return unproven
	}
	proof := provenNone
	for _, hit := range *reply.Results {
		switch {
		case hit.Space <= 0:
			proof = max(proof, unproven)
		case hit.Space == p.space:
			proof = provenRead
		}
	}
	return proof
}

func (p *privateReadScan) rule(tool string) ToolReads {
	if p.reads == nil {
		return ToolReadsUnknown
	}
	return p.reads(tool)
}

func (p *privateReadScan) verdict() readsProof {
	open := map[string]toolStep{}
	for _, page := range slices.Backward(p.pages) {
		for _, step := range page {
			if p.rule(step.tool) == ToolReadsNoSpace {
				continue
			}
			call, asked := open[step.id]
			if !step.result {
				if asked || step.id == "" {
					p.saw(unproven)
				}
				open[step.id] = step
				continue
			}
			delete(open, step.id)
			if !asked || call.tool != step.tool {
				p.saw(unproven)
				continue
			}
			p.saw(p.stepProof(call, step))
		}
	}
	if len(open) > 0 {
		p.saw(unproven)
	}
	return p.proof
}

func (p *privateReadScan) stepProof(call, result toolStep) readsProof {
	elsewhere := call.named && !call.private
	switch p.rule(call.tool) {
	case ToolReadsNamedSpace:
		switch {
		case elsewhere:
			return provenNone
		case call.private && !result.failed:
			return provenRead
		}
	case ToolReadsFoundSpaces:
		switch {
		case !result.failed:
			return result.found
		case elsewhere:
			return provenNone
		}
	}
	return unproven
}

func (s *Service) newPrivateReadScan(ctx context.Context, c Conversation) (*privateReadScan, error) {
	p := &privateReadScan{reads: s.toolReads}
	var origin string
	var originSpace int64
	var doubtful bool
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(c.origin_kind, ''), coalesce(c.origin_space_id, 0),
			coalesce((SELECT id FROM spaces WHERE workspace_id = c.workspace_id AND owner_id = c.owner_id AND kind = ?2), 0),
			EXISTS (SELECT 1 FROM conversation_children WHERE parent_id = c.id) OR EXISTS (SELECT 1 FROM skill_folders WHERE conversation_id = c.id)
		FROM conversations c WHERE c.id = ?1`, c.ID, access.Private).Scan(&origin, &originSpace, &p.space, &doubtful)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	switch {
	case origin == "app" && p.space != 0 && originSpace == p.space:
		p.saw(provenRead)
	case origin != "" && origin != "routine", doubtful, p.space == 0:
		p.saw(unproven)
	}
	return p, nil
}

func (s *Service) readsToSettle(ctx context.Context, id int64) (queued bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM private_reads_to_settle WHERE conversation_id = ?)`, id).Scan(&queued)
	return queued, err
}

func (s *Service) settlePrivateReads(ctx context.Context, rt Runtime, c Conversation) error {
	queued, err := s.readsToSettle(ctx, c.ID)
	if err != nil || !queued {
		return err
	}
	limited, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	proof, settled, err := s.privateReadsProof(limited, rt, c)
	if err != nil && ctx.Err() == nil && limited.Err() != nil {
		return errClassifyBusy
	}
	if err != nil || !settled {
		return err
	}
	return s.recordReadsProof(ctx, c.ID, proof)
}

func (s *Service) privateReadsProof(ctx context.Context, rt Runtime, c Conversation) (proof readsProof, settled bool, err error) {
	for {
		h, kept, err := s.historyOf(ctx, rt, c)
		if err != nil {
			return unproven, false, err
		}
		if h.reads != provenNone {
			return h.reads, true, nil
		}
		if h.newest == 0 {
			var spoken bool
			if err := s.db.QueryRowContext(ctx, `SELECT has_messages FROM conversations WHERE id = ?`, c.ID).Scan(&spoken); err != nil {
				return unproven, false, err
			}
			if spoken {
				return unproven, true, nil
			}
		}
		settled, err := s.historyEndsAt(ctx, rt, c, h.newest)
		if err != nil || settled {
			return provenNone, settled, err
		}
		s.forgetHistory(c.ID)
		if !kept {
			return unproven, false, nil
		}
	}
}

func (s *Service) recordReadsProof(ctx context.Context, id int64, proof readsProof) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM private_reads_to_settle WHERE conversation_id = ?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	switch proof {
	case provenRead:
		err = raisePrivateMarksIn(ctx, tx, id, privateMarks{read: true})
	case provenNone:
		_, err = tx.ExecContext(ctx, `INSERT INTO conversation_private_reads (conversation_id) VALUES (?)
			ON CONFLICT (conversation_id) DO UPDATE SET unrecorded = 0`, id)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}
