package directory

func (s *Service) SetLimits(writesPerTry, liveEvery int) {
	s.limits = limits{writesPerTry: writesPerTry, liveEvery: liveEvery}
}
