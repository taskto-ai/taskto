package instancelimits

import (
	"errors"
	"fmt"
	"net/http"
	"sync"

	"taskto.ai/taskto/internal/apierr"
)

type Resource string

const (
	Turns   Resource = "turns"
	Streams Resource = "streams"
)

type FullError struct {
	Resource Resource
	Limit    int
}

func (e *FullError) Error() string {
	return fmt.Sprintf("instancelimits: this server's limit of %d %s at once is reached", e.Limit, e.Resource)
}

func (e *FullError) API() *apierr.Error {
	code := apierr.CodeInstanceTurnsBusy
	what := "agent turns"
	if e.Resource == Streams {
		code, what = apierr.CodeInstanceStreamsFull, "open live streams"
	}
	return apierr.New(http.StatusTooManyRequests, code,
		fmt.Sprintf("this server is at its limit of %d %s: try again in a moment", e.Limit, what), apierr.Params{"max": e.Limit})
}

func AsFull(err error) (*FullError, bool) {
	var full *FullError
	return full, errors.As(err, &full)
}

type Counter struct {
	resource Resource

	mu    sync.Mutex
	limit int
	held  int
}

func NewCounter(resource Resource) *Counter { return &Counter{resource: resource} }

func (c *Counter) SetLimit(n int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.limit = max(n, 0)
}

func (c *Counter) Limit() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.limit
}

func (c *Counter) Held() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.held
}

func noop() {}

func (c *Counter) Acquire() (func(), error) {
	if c == nil {
		return noop, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.limit > 0 && c.held >= c.limit {
		return nil, &FullError{Resource: c.resource, Limit: c.limit}
	}
	return c.take(), nil
}

func (c *Counter) Force() func() {
	if c == nil {
		return noop
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.take()
}

func (c *Counter) take() func() {
	c.held++
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.held--
		})
	}
}
