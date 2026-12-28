package nodes

import (
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/cliworker"
)

var ErrNotConnected = errors.New("nodes: the computer has no tunnel")

func (r *Registry) Live(node int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[node]
	return e != nil && !e.closing && e.client != nil
}

func (r *Registry) AsksAlways(node int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[node]
	return e == nil || e.client == nil || e.traits.restricted
}

func (s *Service) AsksAlways(node int64) bool { return s.reg.AsksAlways(node) }

func (s *Service) Online(node int64) bool { return s.reg.Live(node) }

func (s *Service) Remote(user, node int64) (*cliworker.Remote, error) {
	client := s.reg.Client(user, node)
	if client == nil {
		return nil, ErrNotConnected
	}
	return cliworker.NewRemoteWith(&http.Client{Transport: client}), nil
}
