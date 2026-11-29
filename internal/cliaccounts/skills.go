package cliaccounts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
)

type SkillIndex func(ctx context.Context, workspace, user int64) string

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

func (s *Service) skillsTold(ctx context.Context, conversation, account int64) (string, error) {
	var hash string
	err := s.db.QueryRowContext(ctx, `SELECT skills_hash FROM cli_sessions WHERE conversation_id = ? AND account_id = ?`,
		conversation, account).Scan(&hash)
	return hash, err
}

func (s *Service) recordSkills(ctx context.Context, conversation, account int64, hash string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE cli_sessions SET skills_hash = ? WHERE conversation_id = ? AND account_id = ?`,
		hash, conversation, account)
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
