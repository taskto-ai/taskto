package clifiles

func (s *Service) RemembersForTest(conversation int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, untold := s.untold[conversation]
	_, locked := s.locks[conversation]
	return untold || locked || s.given[conversation]
}
