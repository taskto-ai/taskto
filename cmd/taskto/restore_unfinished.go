package main

import (
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/conversations"
)

func unfinishedWork() []backup.EndUnfinished {
	return []backup.EndUnfinished{conversations.EndRestoredChildren}
}
