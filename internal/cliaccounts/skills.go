package cliaccounts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/guidance"
	"taskto.ai/taskto/internal/skills"
)

const (
	maxIndexReads    = 3
	sharedSession    = "shared"
	withdrawGuidance = "Disregard all previous profile guidance and skill lists.\n\n"
)

func (s *Service) SetGuidance(c *conversations.Service) { s.guidance = c }

func skillsHash(block string) string {
	if block == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(block))
	return hex.EncodeToString(sum[:])
}

func (s *Service) skillsTold(ctx context.Context, conversation int64, at pin, session string) (string, error) {
	var hash string
	err := s.db.QueryRowContext(ctx, `SELECT skills_hash FROM cli_sessions WHERE guidance_confirmed = 1 AND conversation_id = ? AND account_id = ? AND generation = ? AND session_id = ?`,
		conversation, at.account, at.generation, session).Scan(&hash)
	return hash, err
}

func (s *Service) recordSkills(ctx context.Context, conversation int64, at pin, session, hash string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE cli_sessions SET skills_hash = ?, guidance_confirmed = 1 WHERE conversation_id = ? AND account_id = ? AND generation = ? AND session_id = ?
		AND EXISTS (SELECT 1 FROM cli_accounts WHERE id = ? AND generation = ?)`,
		hash, conversation, at.account, at.generation, session, at.account, at.generation)
	return err
}

func (s *Service) expectSkills(turn, hash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.skillsSent == nil {
		s.skillsSent = map[string]string{}
	}
	s.skillsSent[turn] = hash
}

func (s *Service) expectedSkills(turn string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hash, ok := s.skillsSent[turn]
	return hash, ok
}

func (s *Service) carrySkills(ctx context.Context, p conversations.Principal, tools bool) (guidance.Sections, bool, error) {
	if fromAssistant(p) {
		return guidance.Sections{}, false, nil
	}
	if s.guidance == nil {
		return guidance.Sections{}, s.ownerHolds(ctx, p), nil
	}
	current, private, err := s.guidance.TurnGuidance(ctx, p, tools)
	for read := 0; err == nil && private && current != (guidance.Sections{}) && read < maxIndexReads; read++ {
		again, ok, err := s.guidance.TurnGuidance(ctx, p, tools)
		if err != nil || !ok || again == current {
			return again, ok, err
		}
		current = again
	}
	current.Skills = ""
	return current, private, err
}

func tellSkills(spec *cliworker.TurnSpec, sections guidance.Sections, private bool, told, note string) string {
	block := sections.Block()
	hash := skillsHash(block)
	if !private {
		hash = sharedSession
	} else if sections.Agent != "" {
		hash = "agent:" + hash
	}
	if spec.Resume && spec.FreshPrompt == "" && (block != "" || told != "") {
		spec.FreshPrompt = spec.Prompt
	}
	if spec.FreshPrompt != "" {
		spec.FreshPrompt = capPrompt(note+block, spec.FreshPrompt)
	}
	if spec.Resume {
		switch {
		case told == hash:
			block = ""
		case strings.HasPrefix(told, "agent:"):
			block = withdrawGuidance + block
		case told != "" && sections.Skills == "":
			block = skills.EmptyIndexNotice + block
		}
	}
	spec.Prompt = capPrompt(note+block, spec.Prompt)
	return hash
}
