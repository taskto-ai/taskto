package cliaccounts

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/unattended"
)

const (
	maxNoted     = 10
	maxNotedName = 200
	replyNote    = "When a drawing explains something better than words, put it in the reply itself, as SVG in an `svg` code fence; most replies need none. When numbers are clearer seen than read, put them there too, as JSON in a `taskto-view` code fence, one view in each: {\"type\":\"chart\",\"title\":\"Sales\",\"variant\":\"bar\",\"unit\":\"€\",\"x\":[\"2026-01\",\"2026-02\"],\"series\":[{\"name\":\"Store\",\"values\":[12,9.5]}]}. A chart is a line, bar or area. {\"type\":\"table\"} takes title, columns and rows of text, numbers or null; {\"type\":\"stats\"} takes title and items of label, value and unit. Only literal values and these fields work. Numbers are formatted for the person, so write a year or a code as text."
)

type Files interface {
	Prepare(ctx context.Context, t clifiles.Turn) clifiles.Prepared
	Finish(ctx context.Context, t clifiles.Turn) cliworker.FilesSummary
	Release(ctx context.Context, conversation int64, save bool) error
	ReleaseAsync(conversation int64)
	GiveBack(conversation int64, summary cliworker.FilesSummary)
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
	s.returnFiles(conversation, id)
	s.endFiles(conversation)
}

func (s *Service) takePrepared(id string) (cliworker.FilesSummary, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sum, ok := s.preparedFiles[id]
	delete(s.preparedFiles, id)
	return sum, ok
}

func (s *Service) returnFiles(conversation int64, id string) {
	if sum, ok := s.takePrepared(id); ok && !sum.Empty() {
		s.files.GiveBack(conversation, sum)
	}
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

func filesTurn(p conversations.Principal, cli cliworker.CLI, node int64) clifiles.Turn {
	return clifiles.Turn{Conversation: p.Conversation, User: p.User, Workspace: p.Workspace, Agent: cli.Name(), Node: node}
}

func (s *Service) prepareFiles(ctx context.Context, p conversations.Principal, id string, cli cliworker.CLI, node int64) string {
	if s.files == nil {
		return ""
	}
	s.beginFiles(p.Conversation)
	prepared := s.files.Prepare(ctx, filesTurn(p, cli, node))
	s.mu.Lock()
	if s.preparedFiles == nil {
		s.preparedFiles = map[string]cliworker.FilesSummary{}
	}
	s.preparedFiles[id] = prepared.Summary
	s.mu.Unlock()
	return filesNote(prepared)
}

func (s *Service) emitFiles(ctx context.Context, out *eventWriter, conversation int64, id string) {
	sum, ok := s.takePrepared(id)
	if !ok || sum.Empty() {
		return
	}
	if ctx.Err() != nil || !out.write(cliworker.Event{Type: cliworker.EventFiles, Files: &sum}) {
		s.files.GiveBack(conversation, sum)
	}
}

func (s *Service) finishFiles(ctx context.Context, p conversations.Principal, spec cliworker.TurnSpec) cliworker.FilesSummary {
	archived := s.leaveFiles(p.Conversation)
	if s.files == nil || fromAssistant(p) || s.withoutFiles(ctx, spec.ID) {
		return cliworker.FilesSummary{}
	}
	if archived {
		if err := s.files.Release(ctx, p.Conversation, true); err != nil {
			slog.WarnContext(ctx, "cli files: the folder of an archived conversation could not be released; the cleanup tries again", "conversation", p.Conversation, "err", err)
		}
		return cliworker.FilesSummary{}
	}
	return s.files.Finish(ctx, filesTurn(p, spec.CLI, 0))
}

func (s *Service) withoutFiles(ctx context.Context, turn string) bool {
	if len(s.unattended) == 0 {
		return false
	}
	r, found, err := unattended.ByTurn(ctx, s.db, turn)
	if err != nil {
		slog.WarnContext(ctx, "cli files: a turn's files are not saved, because what it may do could not be read", "turn", turn, "err", err)
		return true
	}
	if found && !r.Files {
		return true
	}
	gone, err := unattended.IsGone(ctx, s.db, turn)
	if err != nil {
		slog.WarnContext(ctx, "cli files: a turn's files are not saved, because whether its worker was declared gone could not be read", "turn", turn, "err", err)
	}
	return gone || err != nil
}

func filesNote(p clifiles.Prepared) string {
	if !p.Available {
		return "The person's files are not in files/ in this turn, and a file you make in your working directory is not delivered: answer in the reply and don't call such a file saved. " + replyNote + "\n\n"
	}
	var b strings.Builder
	b.WriteString("Knowledge base documents are in files/ in your working directory, grouped by space. After this turn, your changes there are saved to the spaces the person may write in.")
	noteNames(&b, " Read-only, so nothing is saved there:", p.ReadOnly)
	place := "a space's folder there"
	if p.PrivateFolder != "" {
		place = quoteName("files/" + p.PrivateFolder + "/")
		b.WriteString(" Put files made for the person in " + place + ", which they find in Files & Docs, Personal, or in a team space's folder if they ask; make the folder if it is missing.")
	} else {
		b.WriteString(" Put files made for the person in " + place + ".")
	}
	b.WriteString(" A file directly in files/ or anywhere else is not delivered. Saving happens after you answer, so say where you put a file, not that it was saved. " + replyNote)
	if len(p.Undelivered) > 0 {
		loose := make([]string, 0, maxNoted+1)
		for _, name := range p.Undelivered[:min(len(p.Undelivered), maxNoted+1)] {
			loose = append(loose, "files/"+name)
		}
		noteNames(&b, " Left by an earlier turn and not delivered:", loose)
		b.WriteString(" Move what was meant for the person into " + place + " and the rest out of files/.")
	}
	leftOut := make([]string, 0, len(p.Summary.LeftOut))
	for _, f := range p.Summary.LeftOut {
		leftOut = append(leftOut, f.Path)
	}
	noteNames(&b, " Not copied, over a limit:", leftOut)
	b.WriteString("\n\n")
	return b.String()
}

func noteNames(b *strings.Builder, what string, names []string) {
	if len(names) == 0 {
		return
	}
	b.WriteString(what)
	for i, name := range names {
		if i == maxNoted {
			b.WriteString(" and more")
			break
		}
		b.WriteString(" " + quoteName(name))
	}
	b.WriteString(".")
}

func quoteName(name string) string {
	if len(name) <= maxNotedName {
		return strconv.Quote(name)
	}
	end := maxNotedName
	for end > 0 && !utf8.RuneStart(name[end]) {
		end--
	}
	return strconv.Quote(name[:end]) + "…"
}
