package main

import (
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/routines"
)

func unfinishedWork() []backup.EndUnfinished {
	return []backup.EndUnfinished{conversations.EndRestoredChildren, routines.PauseRestored, routines.EndRestored}
}
