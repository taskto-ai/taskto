package conversations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	"taskto.ai/taskto/internal/agentrt"
	mentions "taskto.ai/taskto/internal/mention"
)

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

func (s *Service) submitMentions(ctx context.Context, rt Runtime, conversation, agent, sender int64, original string, in agentrt.Input) (int64, []int64, error) {
	p, ok := rt.(proofRuntime)
	var recipients []int64
	if ok && in.RequestID != "" {
		recipients = mentions.Parse(original)
	}
	if len(recipients) == 0 {
		id, err := rt.Submit(ctx, agent, in)
		return id, nil, err
	}
	stored, bindingOK := s.boundRecipients(ctx, conversation, agent, sender, in.RequestID, recipients)
	in.AdmissionProof = mentionProof(conversation, agent, sender, in.RequestID, recipients)
	result, err := p.SubmitWithProof(ctx, agent, in)
	if err != nil {
		return 0, nil, err
	}
	if !bindingOK || !slices.Equal(stored, recipients) || result.AdmissionProof != in.AdmissionProof {
		return result.SubmissionID, nil, nil
	}
	return result.SubmissionID, stored, nil
}

func (s *Service) boundRecipients(ctx context.Context, conversation, agent, sender int64, request string, recipients []int64) ([]int64, bool) {
	stored, err := s.bindMentions(ctx, conversation, agent, sender, request, recipients)
	return stored, err == nil
}
