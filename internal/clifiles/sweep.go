package clifiles

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (s *Service) Sweep(ctx context.Context, idle time.Duration) (int, error) {
	idleConversations, err := s.idleSince(ctx, s.o.Now().Add(-idle))
	if err != nil {
		return 0, err
	}
	removed := 0
	var failed []string
	for _, id := range idleConversations {
		if err := s.Release(ctx, id, true); err != nil {
			failed = append(failed, fmt.Sprintf("%d: %v", id, err))
			continue
		}
		removed++
	}
	if len(failed) > 0 {
		return removed, errors.New("working folders kept: " + strings.Join(failed, "; "))
	}
	return removed, nil
}
