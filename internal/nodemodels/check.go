package nodemodels

import "context"

func (d Declared) Count(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, DefaultLimits.List, errSlow)
	defer cancel()
	models, err := d.describe(ctx)
	return len(models), err
}
