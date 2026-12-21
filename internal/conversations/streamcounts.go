package conversations

type StreamCounts struct {
	Open          int64
	BusiestPerson int64
	MaxPerPerson  int64
}

func (s *Service) StreamCounts() StreamCounts {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := StreamCounts{MaxPerPerson: int64(s.maxStreams)}
	for _, n := range s.streams {
		c.Open += int64(n)
		c.BusiestPerson = max(c.BusiestPerson, int64(n))
	}
	return c
}
