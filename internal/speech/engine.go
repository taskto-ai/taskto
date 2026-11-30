package speech

import (
	"context"
	"errors"

	"taskto.ai/taskto/internal/apierr"
)

type Engine interface {
	Speak(ctx context.Context, text string, opts Options) (Audio, error)
}

type Options struct {
	Language string
	Voice    string
}

type Audio struct {
	Format string
	Bytes  []byte
}

type Unavailable struct {
	Reason string
	Code   apierr.Code
	Params apierr.Params
}

func (u *Unavailable) Error() string { return u.Reason }

func unavailable(err error) (*Unavailable, bool) {
	var u *Unavailable
	ok := errors.As(err, &u)
	return u, ok
}
