package vault

import (
	"context"
	"testing"
)

func TestTimeoutSettlesWithTheResultOfAnAdmittedKeySave(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	p := &pending{ctx: ctx, done: make(chan struct{})}
	p.mu.Lock()
	cancel()
	result := make(chan bool, 1)
	go func() { result <- p.wait() }()
	p.saved = true
	p.answered = true
	close(p.done)
	p.mu.Unlock()
	if !<-result {
		t.Fatal("a save committed during timeout was reported as missing")
	}
}

func TestExpiredKeyRequestCannotBeAnswered(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	p := &pending{ctx: ctx, done: make(chan struct{})}
	cancel()
	if p.wait() || !p.answered {
		t.Fatal("an expired request must be closed without saving")
	}
}
