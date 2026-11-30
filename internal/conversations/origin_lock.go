package conversations

import "context"

type originGuard struct {
	held  chan struct{}
	users int
}

func (s *Service) lockOrigin(ctx context.Context, key string) (func(), error) {
	s.mu.Lock()
	g := s.originGuards[key]
	if g == nil {
		g = &originGuard{held: make(chan struct{}, 1)}
		s.originGuards[key] = g
	}
	g.users++
	s.mu.Unlock()
	leave := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if g.users--; g.users == 0 {
			delete(s.originGuards, key)
		}
	}
	select {
	case g.held <- struct{}{}:
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
	return func() {
		<-g.held
		leave()
	}, nil
}
