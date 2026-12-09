package knowledge

import (
	"context"
	"fmt"

	"github.com/go-git/go-git/v5/plumbing/object"

	"taskto.ai/taskto/internal/apierr"
)

type hiddenKey struct{}

func WithHidden(ctx context.Context, hidden func(path string) bool) context.Context {
	if hidden == nil {
		return ctx
	}
	if previous := hiddenFrom(ctx); previous != nil {
		return context.WithValue(ctx, hiddenKey{}, func(name string) bool { return previous(name) || hidden(name) })
	}
	return context.WithValue(ctx, hiddenKey{}, hidden)
}

func hiddenFrom(ctx context.Context) func(string) bool {
	hidden, _ := ctx.Value(hiddenKey{}).(func(string) bool)
	return hidden
}

func (r *repo) hide(ctx context.Context) { r.hidden = hiddenFrom(ctx) }

func (r *repo) isHidden(name string) bool { return r.hidden != nil && r.hidden(name) }

func (r *repo) touchesHidden(parent, c *object.Commit) (bool, error) {
	if r.hidden == nil {
		return false, nil
	}
	var from, to *object.Tree
	var err error
	if parent != nil {
		if from, err = parent.Tree(); err != nil {
			return false, err
		}
	}
	if to, err = c.Tree(); err != nil {
		return false, err
	}
	changes, err := object.DiffTree(from, to)
	if err != nil {
		return false, err
	}
	for _, ch := range changes {
		if (ch.From.Name != "" && r.hidden(ch.From.Name)) || (ch.To.Name != "" && r.hidden(ch.To.Name)) {
			return true, nil
		}
	}
	return false, nil
}

func hiddenWrite(name, base string) error {
	if base != "" {
		return errorf(apierr.CodeDocDeleted, pathParams(name), "%w: %s was deleted since version %s", ErrConflict, name, base)
	}
	return fmt.Errorf("%w: %s", ErrNotFound, name)
}
