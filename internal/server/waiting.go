package server

import (
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/waiting"
)

func waitingSources(opts Options) []waiting.Source {
	var sources []waiting.Source
	if opts.Conversations != nil {
		var asking conversations.QuestionChats
		if opts.Notifications != nil {
			asking = opts.Notifications.QuestionChats
		}
		sources = append(sources, opts.Conversations.WaitingSources(asking)...)
	}
	if opts.Notifications != nil {
		sources = append(sources, opts.Notifications.WaitingSource())
	}
	if opts.Routines != nil {
		sources = append(sources, opts.Routines.WaitingSource(), opts.Routines.ContinueSource())
	}
	return sources
}
