package access

import (
	"context"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
)

var ErrKeptOffComputers = apierr.New(http.StatusForbidden, apierr.CodeSpaceKeptOffComputers,
	"an admin turned off offline downloads for this space, so a conversation running on a paired computer can't use it")

type computerTurnKey struct{}

func ForComputerTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, computerTurnKey{}, true)
}

func keptOffComputer(ctx context.Context, s Space) bool {
	on, _ := ctx.Value(computerTurnKey{}).(bool)
	return on && !s.OfflineDownloads && s.Access.Allows(Read)
}

func refusedForComputer(err error) bool { return errors.Is(err, ErrKeptOffComputers) }
