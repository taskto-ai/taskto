package export

import (
	"context"

	"taskto.ai/taskto/internal/chatprefs"
)

func (ex *run) chatPreferences(ctx context.Context) error {
	prefs, saved, err := chatprefs.Load(ctx, ex.svc.db, ex.ws.WorkspaceID, ex.user.ID)
	if err != nil || !saved {
		return err
	}
	if err := ex.check(ctx, place{}); err != nil {
		return err
	}
	return ex.json(ex.names.claim("chat-preferences.json"), prefs)
}
