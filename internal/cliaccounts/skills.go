package cliaccounts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/skills"
)

const maxIndexReads = 3

type SkillIndex func(ctx context.Context, workspace, user, conversation int64) string

func (s *Service) SetSkillIndex(f SkillIndex) { s.skillIndex = f }

func skillsHash(index string) string {
	if index == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(index))
	return hex.EncodeToString(sum[:])
}

func withSkills(block, text string) string {
	if room := maxPromptBytes - len(block); len(text) > room {
		text = text[len(text)-room:]
	}
	return block + text
}

func (s *Service) skillsTold(ctx context.Context, conversation int64, at pin) (string, error) {
	var hash string
	err := s.db.QueryRowContext(ctx, `SELECT skills_hash FROM cli_sessions WHERE conversation_id = ? AND account_id = ? AND generation = ?`,
		conversation, at.account, at.generation).Scan(&hash)
	return hash, err
}

func (s *Service) recordSkills(ctx context.Context, conversation int64, at pin, hash string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE cli_sessions SET skills_hash = ? WHERE conversation_id = ? AND account_id = ? AND generation = ?
		AND EXISTS (SELECT 1 FROM cli_accounts WHERE id = ? AND generation = ?)`,
		hash, conversation, at.account, at.generation, at.account, at.generation)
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

func (s *Service) readSkills(ctx context.Context, p conversations.Principal, spec cliworker.TurnSpec) string {
	if spec.Tools == nil || s.skillIndex == nil {
		return ""
	}
	return s.skillIndex(ctx, p.Workspace, p.User, p.Conversation)
}

func tellSkills(spec cliworker.TurnSpec, index, told string) cliworker.TurnSpec {
	hash := skillsHash(index)
	if index == "" {
		if spec.Resume && told != "" {
			spec.Prompt = withSkills(skills.EmptyIndexNotice, spec.Prompt)
		}
		return spec
	}
	block := skills.IndexPreamble + index + "\n"
	if spec.Resume && spec.FreshPrompt == "" {
		spec.FreshPrompt = spec.Prompt
	}
	if spec.FreshPrompt != "" {
		spec.FreshPrompt = withSkills(block, spec.FreshPrompt)
	}
	if !spec.Resume || told != hash {
		spec.Prompt = withSkills(block, spec.Prompt)
	}
	return spec
}

func (s *Service) carrySkills(ctx context.Context, p conversations.Principal, spec *cliworker.TurnSpec, told string) (string, error) {
	index := s.readSkills(ctx, p, *spec)
	for read := 1; ; read++ {
		composed := tellSkills(*spec, index, told)
		if index == "" {
			*spec = composed
			return "", nil
		}
		again := s.readSkills(ctx, p, *spec)
		if again == index {
			*spec = composed
			return skillsHash(index), nil
		}
		if read == maxIndexReads {
			again = ""
		}
		index = again
	}
}
