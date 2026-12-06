package mail

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type heldSender struct {
	name    string
	started chan struct{}
	release chan struct{}
	mu      sync.Mutex
	sent    []string
}

func newHeldSender(name string) *heldSender {
	return &heldSender{name: name, started: make(chan struct{}, 8), release: make(chan struct{})}
}

func (s *heldSender) Send(ctx context.Context, m Message) error {
	s.started <- struct{}{}
	select {
	case <-s.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, m.Subject)
	return nil
}

func (s *heldSender) delivered() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sent...)
}

func TestASendInFlightFinishesOnTheSenderItStartedWith(t *testing.T) {
	old, next := newHeldSender("old"), newHeldSender("new")
	svc := NewService(old, Info{Host: "old.example.org"})
	done := make(chan error, 1)
	go func() {
		done <- svc.Send(context.Background(), Message{To: []string{"a@example.org"}, Subject: "first"})
	}()
	<-old.started

	svc.Replace(next, Info{Host: "new.example.org"})
	if got := svc.Info().Host; got != "new.example.org" {
		t.Fatalf("the swap isn't seen: %q", got)
	}
	close(old.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(old.delivered()) != 1 || len(next.delivered()) != 0 {
		t.Fatalf("the first send went to old %v, new %v", old.delivered(), next.delivered())
	}

	close(next.release)
	if err := svc.Send(context.Background(), Message{To: []string{"a@example.org"}, Subject: "second"}); err != nil {
		t.Fatal(err)
	}
	if len(old.delivered()) != 1 || len(next.delivered()) != 1 {
		t.Fatalf("the second send went to old %v, new %v", old.delivered(), next.delivered())
	}
}

func TestAHandleKeepsTheSenderAndTheInfoItWasTakenWith(t *testing.T) {
	old, next := newHeldSender("old"), newHeldSender("new")
	close(old.release)
	close(next.release)
	svc := NewService(old, Info{Host: "old.example.org"})
	h, ok := svc.Acquire()
	if !ok {
		t.Fatal("a configured service gave no handle")
	}
	svc.Replace(next, Info{Host: "new.example.org"})
	if err := h.SendTemplate(context.Background(), "a@example.org", "en", "test", map[string]string{"name": "A"}); err != nil {
		t.Fatal(err)
	}
	if h.Info().Host != "old.example.org" || len(old.delivered()) != 1 || len(next.delivered()) != 0 {
		t.Fatalf("handle info %q, old %v, new %v", h.Info().Host, old.delivered(), next.delivered())
	}
	svc.Replace(nil, Info{})
	if _, ok := svc.Acquire(); ok || svc.Configured() || svc.Info() != (Info{}) {
		t.Fatal("a cleared service still hands out a sender")
	}
	if err := svc.Send(context.Background(), Message{}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("a send after the clear: %v", err)
	}
	if err := svc.SendTemplate(context.Background(), "a@example.org", "en", "test", nil); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("a template send after the clear: %v", err)
	}
	if err := h.Send(context.Background(), Message{To: []string{"a@example.org"}}); err != nil {
		t.Fatalf("a handle taken before the clear still sends: %v", err)
	}
}

func TestANilServiceIsNotConfiguredAndAServiceWithoutASenderCanBeFilledLater(t *testing.T) {
	var none *Service
	if none.Configured() || none.Info() != (Info{}) {
		t.Fatal("a nil service is configured")
	}
	if _, ok := none.Acquire(); ok {
		t.Fatal("a nil service gave a handle")
	}
	svc := NewService(nil, Info{})
	if svc.Configured() {
		t.Fatal("an empty service is configured")
	}
	next := newHeldSender("later")
	close(next.release)
	svc.Replace(next, Info{Host: "later.example.org"})
	if !svc.Configured() || svc.Info().Host != "later.example.org" {
		t.Fatal("the sender set later isn't used")
	}
}

func TestSwappingWhileSendsRun(t *testing.T) {
	var wg sync.WaitGroup
	svc := NewService(nil, Info{})
	quick := &quickSender{}
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if i%2 == 0 {
				svc.Replace(quick, Info{Host: "a.example.org"})
			} else {
				svc.Replace(nil, Info{})
			}
		}
	}()
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		if h, ok := svc.Acquire(); ok {
			if h.Info().Host != "a.example.org" {
				t.Fatalf("a handle with the wrong info: %+v", h.Info())
			}
			_ = h.Send(context.Background(), Message{})
		}
	}
	close(stop)
	wg.Wait()
}

type quickSender struct{}

func (*quickSender) Send(context.Context, Message) error { return nil }
