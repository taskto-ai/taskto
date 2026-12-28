package clifiles

import (
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/knowledge"
)

const ForgetBatchForTest = forgetBatch

func (s *Service) RememberForTest(conversation int64) {
	s.lock(conversation)()
	s.noteGiven(conversation, true)
	s.keepUntold(conversation, cliworker.FilesSummary{Changes: []cliworker.FilesChange{{Path: "plan.svg", Outcome: string(knowledge.OutcomeRefused)}}})
}

func (s *Service) RememberedForTest(conversation int64) (untold, given, locked bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, untold = s.untold[conversation]
	_, given = s.given[conversation]
	_, locked = s.locks[conversation]
	return untold, given, locked
}
