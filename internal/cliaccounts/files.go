package cliaccounts

import (
	"context"
	"log/slog"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

const maxNotedLeftOut = 10

type Files interface {
	Prepare(ctx context.Context, t clifiles.Turn) clifiles.Prepared
	Finish(ctx context.Context, t clifiles.Turn) cliworker.FilesSummary
	Release(ctx context.Context, conversation int64, save bool) error
	ReleaseAsync(conversation int64)
}

func (s *Service) SetFiles(f Files) { s.files = f }

func (s *Service) beginFiles(conversation int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.filesLive == nil {
		s.filesLive = map[int64]bool{}
	}
	s.filesLive[conversation] = true
}

func (s *Service) leaveFiles(conversation int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.filesLive, conversation)
	archived := s.filesArchived[conversation]
	delete(s.filesArchived, conversation)
	return archived
}

func (s *Service) forgetFiles(conversation int64, id string) {
	s.mu.Lock()
	delete(s.preparedFiles, id)
	s.mu.Unlock()
	s.endFiles(conversation)
}

func (s *Service) endFiles(conversation int64) {
	if s.leaveFiles(conversation) && s.files != nil {
		s.files.ReleaseAsync(conversation)
	}
}

func (s *Service) ReleaseFilesOnArchive(conversation int64) {
	if s.files == nil {
		return
	}
	s.mu.Lock()
	if s.filesLive[conversation] {
		if s.filesArchived == nil {
			s.filesArchived = map[int64]bool{}
		}
		s.filesArchived[conversation] = true
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.files.ReleaseAsync(conversation)
}

func (s *Service) FilesWorker() clifiles.Worker {
	aw, ok := s.worker.(accountWorker)
	if !ok {
		return nil
	}
	w, _ := aw.w.(clifiles.Worker)
	return w
}

func filesTurn(p conversations.Principal, cli cliworker.CLI) clifiles.Turn {
	return clifiles.Turn{Conversation: p.Conversation, User: p.User, Workspace: p.Workspace, Agent: cli.Name()}
}

func (s *Service) prepareFiles(ctx context.Context, p conversations.Principal, id string, cli cliworker.CLI, onComputer bool) string {
	if s.files == nil {
		return ""
	}
	prepared := clifiles.Prepared{Summary: cliworker.FilesSummary{Unavailable: clifiles.ReasonComputer}}
	if !onComputer {
		s.beginFiles(p.Conversation)
		prepared = s.files.Prepare(ctx, filesTurn(p, cli))
	}
	s.mu.Lock()
	if s.preparedFiles == nil {
		s.preparedFiles = map[string]cliworker.FilesSummary{}
	}
	s.preparedFiles[id] = prepared.Summary
	s.mu.Unlock()
	return filesNote(prepared)
}

func (s *Service) emitFiles(out *eventWriter, id string) {
	s.mu.Lock()
	sum, ok := s.preparedFiles[id]
	delete(s.preparedFiles, id)
	s.mu.Unlock()
	if ok && !sum.Empty() {
		out.write(cliworker.Event{Type: cliworker.EventFiles, Files: &sum})
	}
}

func (s *Service) finishFiles(ctx context.Context, p conversations.Principal, spec cliworker.TurnSpec) cliworker.FilesSummary {
	archived := s.leaveFiles(p.Conversation)
	if s.files == nil {
		return cliworker.FilesSummary{}
	}
	if _, onNode, err := s.nodeRowOf(ctx, p.User, spec.ID); err != nil || onNode {
		return cliworker.FilesSummary{}
	}
	if archived {
		if err := s.files.Release(ctx, p.Conversation, true); err != nil {
			slog.WarnContext(ctx, "cli files: the folder of an archived conversation could not be released; the cleanup tries again", "conversation", p.Conversation, "err", err)
		}
		return cliworker.FilesSummary{}
	}
	return s.files.Finish(ctx, filesTurn(p, spec.CLI))
}

func filesNote(p clifiles.Prepared) string {
	if !p.Available {
		return "The person's files are not in files/ in this turn.\n\n"
	}
	var b strings.Builder
	b.WriteString("The person's files are in files/ in your working directory (files/My files/, and one folder for each shared space they are in). Edit them there: your changes are saved to the person's files after this turn.")
	if left := p.Summary.LeftOut; len(left) > 0 {
		b.WriteString(" Not copied, over a limit:")
		for i, f := range left {
			if i == maxNotedLeftOut {
				b.WriteString(" and more")
				break
			}
			b.WriteString(" " + strconv.Quote(f.Path))
		}
		b.WriteString(".")
	}
	b.WriteString("\n\n")
	return b.String()
}
