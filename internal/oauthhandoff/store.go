package oauthhandoff

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"sync"
	"time"
)

var (
	ErrInvalid = errors.New("invalid or expired handoff")
	ErrFull    = errors.New("handoff store full")
	ErrPending = errors.New("handoff pending")
)

const (
	secretBytes = 32
	maxResult   = 32 << 10
	maxLifetime = 15 * time.Minute
)

type Store struct {
	mu       sync.Mutex
	entries  map[[32]byte]*entry
	states   map[[32]byte][32]byte
	capacity int
	lifetime time.Duration
	now      func() time.Time
}

type entry struct {
	state   [32]byte
	expires time.Time
	result  []byte
	ready   bool
}

func New(capacity int, lifetime time.Duration) (*Store, error) {
	if capacity < 1 || capacity > 100000 || lifetime <= 0 || lifetime > maxLifetime {
		return nil, ErrInvalid
	}
	return &Store{entries: make(map[[32]byte]*entry), states: make(map[[32]byte][32]byte), capacity: capacity, lifetime: lifetime, now: time.Now}, nil
}

func secret() (string, [32]byte, error) {
	var b [secretBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", [32]byte{}, err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), sha256.Sum256(b[:]), nil
}

func key(s string) ([32]byte, bool) {
	if len(s) != base64.RawURLEncoding.EncodedLen(secretBytes) {
		return [32]byte{}, false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || len(b) != secretBytes {
		return [32]byte{}, false
	}
	return sha256.Sum256(b), true
}

func (s *Store) Start() (state, poll string, err error) {
	state, stateKey, err := secret()
	if err != nil {
		return "", "", err
	}
	poll, pollKey, err := secret()
	if err != nil {
		return "", "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) >= s.capacity {
		s.cleanup()
		if len(s.entries) >= s.capacity {
			return "", "", ErrFull
		}
	}
	if _, ok := s.states[stateKey]; ok {
		return "", "", ErrInvalid
	}
	if _, ok := s.entries[pollKey]; ok {
		return "", "", ErrInvalid
	}
	s.entries[pollKey] = &entry{state: stateKey, expires: s.now().Add(s.lifetime)}
	s.states[stateKey] = pollKey
	return state, poll, nil
}

func (s *Store) Complete(state string, result []byte) error {
	stateKey, ok := key(state)
	if !ok || len(result) == 0 || len(result) > maxResult {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pollKey, ok := s.states[stateKey]
	if !ok {
		return ErrInvalid
	}
	e := s.entries[pollKey]
	if !s.now().Before(e.expires) {
		delete(s.entries, pollKey)
		delete(s.states, stateKey)
		return ErrInvalid
	}
	delete(s.states, stateKey)
	e.result = append([]byte(nil), result...)
	e.ready = true
	return nil
}

func (s *Store) Consume(poll string) ([]byte, error) {
	pollKey, ok := key(poll)
	if !ok {
		return nil, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[pollKey]
	if !ok {
		return nil, ErrInvalid
	}
	if !s.now().Before(e.expires) {
		delete(s.entries, pollKey)
		delete(s.states, e.state)
		return nil, ErrInvalid
	}
	if !e.ready {
		return nil, ErrPending
	}
	delete(s.entries, pollKey)
	return e.result, nil
}

func (s *Store) Cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup()
}

func (s *Store) cleanup() {
	now := s.now()
	for k, e := range s.entries {
		if !now.Before(e.expires) {
			delete(s.states, e.state)
			delete(s.entries, k)
		}
	}
}
