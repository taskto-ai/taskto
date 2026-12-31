package browser

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const WindowWait = 5500 * time.Millisecond

const (
	frozenWait = 30 * time.Second
	calmTick   = 100 * time.Millisecond
)

var errTabStays = errors.New("a page that stopped answering could not be closed")

type sentInput struct {
	givenUp time.Time
	settled time.Time
	asked   int
}

func (b *instance) input(ctx context.Context, tab, session, method string, params any) error {
	err := b.cdp.Call(ctx, session, method, params, nil)
	var unanswered *unansweredError
	if b.kind == Personal && errors.As(err, &unanswered) {
		b.remember(tab, session)
	}
	return err
}

func (b *instance) remember(tab, session string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	in := b.inputs[tab]
	if in == nil || !in.settled.IsZero() {
		in = &sentInput{givenUp: time.Now()}
		b.inputs[tab] = in
	}
	if since, ok := b.blocked[session]; ok {
		in.settled = since
		return
	}
	in.asked++
	go func() {
		_, _ = b.eval(context.Background(), session, 0, "1")
		b.mu.Lock()
		defer b.mu.Unlock()
		if in.asked--; in.asked == 0 {
			in.settle()
		}
	}()
}

func (in *sentInput) settle() {
	if in.settled.IsZero() {
		in.settled = time.Now()
	}
}

func (b *instance) watchPage(ctx context.Context, session string) error {
	b.mu.Lock()
	watched := b.watched[session]
	b.mu.Unlock()
	if watched || b.kind != Personal {
		return nil
	}
	for _, method := range []string{"Inspector.enable", "Page.enable"} {
		if err := b.cdp.Call(ctx, session, method, nil, nil); err != nil {
			return noTab(err)
		}
	}
	b.mu.Lock()
	b.watched[session] = true
	b.mu.Unlock()
	return nil
}

func (b *instance) noticed(session, method string, _ json.RawMessage) {
	switch method {
	case "Page.javascriptDialogOpening", "Inspector.targetCrashed":
		b.mu.Lock()
		defer b.mu.Unlock()
		b.blocked[session] = time.Now()
		for tab, in := range b.inputs {
			if b.sessions[tab] == session {
				in.settle()
			}
		}
	case "Page.javascriptDialogClosed", "Inspector.targetReloadedAfterCrash":
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.blocked, session)
	}
}

func (b *instance) calm(ctx context.Context) error {
	for {
		waiting, frozen := b.restless(time.Now())
		for _, tab := range waiting {
			if _, err := b.info(ctx, tab); errors.Is(err, ErrNoTab) {
				b.forget(tab)
			} else if err != nil {
				return err
			}
		}
		for _, tab := range frozen {
			if err := b.end(ctx, tab); err != nil && !errors.Is(err, ErrNoTab) {
				return err
			}
		}
		if len(waiting)+len(frozen) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(calmTick):
		}
	}
}

func (b *instance) restless(now time.Time) (waiting, frozen []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for tab, in := range b.inputs {
		switch {
		case in.settled.IsZero() && now.Sub(in.givenUp) >= b.frozenWait:
			frozen = append(frozen, tab)
		case in.settled.IsZero() || now.Sub(in.settled) < b.windowWait:
			waiting = append(waiting, tab)
		default:
			delete(b.inputs, tab)
		}
	}
	return waiting, frozen
}
