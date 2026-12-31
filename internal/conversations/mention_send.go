package conversations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	mentions "taskto.ai/taskto/internal/mention"
	"taskto.ai/taskto/internal/notifications"
)

const notificationDispatchTimeout = 5 * time.Second

type proofRuntime interface {
	SubmitWithProof(context.Context, int64, agentrt.Input) (agentrt.SubmitResult, error)
}

func mentionProof(conversation, agent, sender int64, request string, recipients []int64) string {
	if recipients == nil {
		recipients = []int64{}
	}
	data, _ := json.Marshal(struct {
		Conversation int64   `json:"conversation"`
		Agent        int64   `json:"agent"`
		Sender       int64   `json:"sender"`
		Request      string  `json:"request"`
		Recipients   []int64 `json:"recipients"`
	}{conversation, agent, sender, request, recipients})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func submitInput(ctx context.Context, rt Runtime, agent int64, in agentrt.Input) (agentrt.SubmitResult, error) {
	if p, ok := rt.(proofRuntime); ok {
		return p.SubmitWithProof(ctx, agent, in)
	}
	id, err := rt.Submit(ctx, agent, in)
	return agentrt.SubmitResult{SubmissionID: id, Created: true}, err
}

func (s *Service) submitMentions(ctx context.Context, rt Runtime, conversation, agent, sender int64, original string, in agentrt.Input) (agentrt.SubmitResult, []int64, error) {
	return s.submitNewMentions(ctx, rt, conversation, agent, sender, original, "", in)
}

var suggestedUser = regexp.MustCompile(`\(user:([0-9]{1,18})\)`)

func shownASCII(text string) string {
	return strings.Map(func(r rune) rune {
		if r <= ' ' || r > '~' {
			return -1
		}
		return r
	}, text)
}

func (s *Service) submitNewMentions(ctx context.Context, rt Runtime, conversation, agent, sender int64, original, suggested string, in agentrt.Input) (agentrt.SubmitResult, []int64, error) {
	var recipients []int64
	if _, ok := rt.(proofRuntime); ok && in.RequestID != "" {
		recipients = mentions.Parse(original)
		if suggested != "" {
			present := map[int64]bool{}
			for _, match := range suggestedUser.FindAllStringSubmatch(shownASCII(suggested), -1) {
				id, _ := strconv.ParseInt(match[1], 10, 64)
				present[id] = true
			}
			recipients = slices.DeleteFunc(recipients, func(id int64) bool { return present[id] })
		}
	}
	if len(recipients) == 0 {
		result, err := submitInput(ctx, rt, agent, in)
		return result, nil, err
	}
	stored, bindingOK := s.boundRecipients(ctx, conversation, agent, sender, in.RequestID, recipients)
	in.AdmissionProof = mentionProof(conversation, agent, sender, in.RequestID, recipients)
	result, err := submitInput(ctx, rt, agent, in)
	if err != nil {
		return agentrt.SubmitResult{}, nil, err
	}
	if !bindingOK || !slices.Equal(stored, recipients) || result.AdmissionProof != in.AdmissionProof {
		return result, nil, nil
	}
	return result, stored, nil
}

func (s *Service) boundRecipients(ctx context.Context, conversation, agent, sender int64, request string, recipients []int64) ([]int64, bool) {
	stored, err := s.bindMentions(ctx, conversation, agent, sender, request, recipients)
	return stored, err == nil
}

func (s *Service) notifyMentions(ctx context.Context, c Conversation, sender, submission int64, recipients []int64) ([]int64, error) {
	return s.notifyReaders(ctx, c, sender, recipients, notifications.KindConversationMention, fmt.Sprintf("msg:%d:%d", c.agentID, submission))
}

func (s *Service) notifyReaders(ctx context.Context, c Conversation, sender int64, recipients []int64, kind, key string) ([]int64, error) {
	if len(recipients) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, notificationDispatchTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := stillReaches(ctx, tx, c, sender); err != nil {
		return nil, err
	}
	var skipped []int64
	for _, recipient := range recipients {
		if recipient == sender {
			continue
		}
		err := stillReaches(ctx, tx, c, recipient)
		if errors.Is(err, errNotFound) {
			skipped = append(skipped, recipient)
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := notifications.Add(ctx, tx, notifications.Notice{
			UserID: recipient, WorkspaceID: c.WorkspaceID, Kind: kind,
			Ref:       notifications.Ref{Conversation: c.ID, ConversationRuntime: c.agentID, User: sender},
			DedupeKey: key,
		}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return skipped, nil
}
