package loadtest

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type watcher struct {
	first  chan time.Time
	armed  atomic.Bool
	lostAt atomic.Int64
	leaked atomic.Int64
}

func newWatcher() *watcher { return &watcher{first: make(chan time.Time, 1)} }

func (wt *watcher) on(ev StreamEvent) {
	if ev.Type == "end" {
		return
	}
	if lost := wt.lostAt.Load(); lost != 0 {
		if ev.At.UnixNano() > lost+accessLossGrace.Nanoseconds() {
			wt.leaked.Add(1)
		}
		return
	}
	if ev.Type == "ops" && wt.armed.Load() && assistantOutput(ev.Data) {
		select {
		case wt.first <- ev.At:
		default:
		}
	}
}

func awaitFirst(ctx context.Context, first <-chan time.Time, turnsDone <-chan struct{}) bool {
	select {
	case <-first:
		return true
	case <-turnsDone:
		return false
	case <-ctx.Done():
		return false
	}
}

func viewerFirstEvent(wt *watcher, started time.Time) Op {
	select {
	case at := <-wt.first:
		return Op{Kind: "viewer_first_event", Elapsed: at.Sub(started), Status: 200}
	default:
		return Op{Kind: "viewer_first_event", Elapsed: time.Since(started), Code: "timeout"}
	}
}

func (e *chatEnv) streams(ctx context.Context) *StreamsResult {
	cfg := e.cfg.Chat
	res := &StreamsResult{Conversations: streamConversations, Viewers: cfg.Viewers, Readers: cfg.Readers, Failures: []string{}}
	convs := make([]chatConv, streamConversations)
	for i := range convs {
		user := e.owners[i%len(e.owners)]
		id, reply := e.newConversation(ctx, user)
		if !reply.OK() {
			res.Failures = append(res.Failures, "create")
			return res
		}
		convs[i] = chatConv{user, id}
	}
	if err := each(ctx, len(convs)*len(e.readers), 8, func(i int) error {
		reader := e.readers[i%len(e.readers)]
		reply := convs[i/len(e.readers)].user.Client.Do(ctx, "PUT", e.w.path("/conversations/", convs[i/len(e.readers)].id, "/members/", reader.ID), map[string]string{"role": "viewer"}, nil)
		if !reply.OK() {
			return reply.Err("share")
		}
		return nil
	}); err != nil {
		res.Failures = append(res.Failures, "share")
		return res
	}

	var (
		mu       sync.Mutex
		opens    []Op
		watchers = make([][]*watcher, cfg.Viewers)
		open     = make([][]*Stream, cfg.Viewers)
	)
	for v := range watchers {
		watchers[v], open[v] = make([]*watcher, len(convs)), make([]*Stream, len(convs))
		for c := range convs {
			watchers[v][c] = newWatcher()
		}
	}
	defer func() {
		for _, row := range open {
			for _, stream := range row {
				if stream != nil {
					stream.Close()
				}
			}
		}
	}()
	if err := each(ctx, cfg.Viewers*len(convs), 16, func(i int) error {
		v, c := i/len(convs), i%len(convs)
		stream, reply := e.readers[v].Client.Watch(ctx, e.w.path("/conversations/", convs[c].id, "/events"), watchers[v][c].on)
		mu.Lock()
		defer mu.Unlock()
		opens = append(opens, Op{Kind: "stream_open", Elapsed: reply.Elapsed, Status: reply.Status, Code: reply.Code})
		if stream == nil {
			return reply.Err("stream")
		}
		open[v][c] = stream
		return nil
	}); err != nil {
		res.Failures = append(res.Failures, "stream")
	}
	res.StreamOpen = Summarize(opens, time.Second)

	lost, lostStream := watchers[0][0], open[0][0]
	for _, row := range watchers {
		for _, wt := range row {
			wt.armed.Store(true)
		}
	}
	var (
		wg         sync.WaitGroup
		turns      sync.WaitGroup
		turnsDone  = make(chan struct{})
		started    = time.Now()
		settledAt  atomic.Int64
		unsharedAt atomic.Int64
	)
	for c := range convs {
		turns.Add(1)
		go func() {
			defer turns.Done()
			reply, submission := e.send(ctx, convs[c], e.marker("b2", c))
			if reply.OK() {
				e.settle(ctx, convs[c], submission, turnTimeout)
			}
			if c == 0 {
				settledAt.Store(time.Now().UnixNano())
			}
		}()
	}
	go func() { turns.Wait(); close(turnsDone) }()
	if lostStream != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !awaitFirst(ctx, lost.first, turnsDone) {
				return
			}
			reply := convs[0].user.Client.Do(ctx, "DELETE", e.w.path("/conversations/", convs[0].id, "/members/", e.readers[0].ID), nil, nil)
			if !reply.OK() {
				return
			}
			unsharedAt.Store(time.Now().UnixNano())
			lost.lostAt.Store(time.Now().UnixNano())
			select {
			case <-lostStream.Ended():
				res.LostStreamEnded = true
			case <-time.After(5 * time.Second):
			}
			after := e.readers[0].Client.Do(ctx, "GET", e.w.path("/conversations/", convs[0].id), nil, nil)
			res.LostDenied = after.Status == 404
		}()
	}
	turns.Wait()
	wg.Wait()
	time.Sleep(accessLossGrace)
	var firsts []Op
	for v, row := range watchers {
		for c, wt := range row {
			if open[v][c] == nil || (v == 0 && c == 0) {
				continue
			}
			select {
			case at := <-wt.first:
				firsts = append(firsts, Op{Kind: "viewer_first_event", Elapsed: at.Sub(started), Status: 200})
			default:
				firsts = append(firsts, Op{Kind: "viewer_first_event", Elapsed: time.Since(started), Code: "timeout"})
			}
		}
	}
	res.ViewerFirstEvent = Summarize(firsts, time.Since(started))
	res.LeakedEvents = int(lost.leaked.Load())
	res.LostDuringTurn = unsharedAt.Load() != 0 && settledAt.Load()-unsharedAt.Load() > 2*accessLossGrace.Nanoseconds()
	e.streamCap(ctx, res)
	return res
}

const (
	capReleaseWait = 5 * time.Second
	capReleasePoll = 50 * time.Millisecond
)

func (e *chatEnv) streamCap(ctx context.Context, res *StreamsResult) {
	users, err := e.users(ctx, 1, "Chat Cap")
	if err != nil {
		res.Failures = append(res.Failures, "cap_user")
		return
	}
	id, reply := e.newConversation(ctx, users[0])
	if !reply.OK() {
		res.Failures = append(res.Failures, "cap_conversation")
		return
	}
	var open []*Stream
	defer func() {
		for _, stream := range open {
			stream.Close()
		}
	}()
	path := e.w.path("/conversations/", id, "/events")
	for range streamCap + 1 {
		stream, reply := users[0].Client.Watch(ctx, path, func(StreamEvent) {})
		if stream == nil {
			res.CapCode = reply.Code
			break
		}
		open = append(open, stream)
	}
	res.CapOpened = len(open)
	if len(open) == 0 {
		return
	}
	open[0].Close()
	deadline := time.Now().Add(capReleaseWait)
	for {
		again, reply := users[0].Client.Watch(ctx, path, func(StreamEvent) {})
		if again != nil {
			res.CapReopened = true
			open = append(open, again)
			return
		}
		if reply.Code != "too_many_streams" || time.Now().After(deadline) || ctx.Err() != nil {
			return
		}
		time.Sleep(capReleasePoll)
	}
}

func (e *chatEnv) turnCounts(label string) (started, completed, restarted, repeated int) {
	prefix := "load-turn-" + e.run + "-" + label + "-"
	s, c := e.model.Turns()
	for marker, n := range s {
		if strings.HasPrefix(marker, prefix) {
			started += n
			if n > 1 {
				restarted++
			}
		}
	}
	for marker, n := range c {
		if strings.HasPrefix(marker, prefix) {
			completed += n
			if n > 1 {
				repeated++
			}
		}
	}
	return started, completed, restarted, repeated
}

func (e *chatEnv) restart(ctx context.Context, signal string) RestartResult {
	n := restartConversations
	res := RestartResult{Signal: signal, Conversations: n}
	label := "r" + signal
	convs := make([]chatConv, n)
	if err := each(ctx, n, 8, func(i int) error {
		user := e.owners[i%len(e.owners)]
		id, reply := e.newConversation(ctx, user)
		if !reply.OK() {
			return reply.Err("create")
		}
		convs[i] = chatConv{user, id}
		return nil
	}); err != nil {
		res.Unsettled = n
		return res
	}
	var (
		wg   sync.WaitGroup
		subs = make([]int64, n)
	)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if reply, submission := e.send(ctx, convs[i], e.marker(label, i)); reply.OK() {
				subs[i] = submission
			}
		}()
	}
	for deadline := time.Now().Add(settleTimeout); ; time.Sleep(25 * time.Millisecond) {
		if started, _, _, _ := e.turnCounts(label); started >= n/2 {
			break
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			res.WaitExpired = true
			break
		}
	}
	resume := func() {}
	if e.w.Probe != nil {
		e.w.Probe.Pause()
		resume = sync.OnceFunc(e.w.Probe.Resume)
		defer resume()
	}
	began := time.Now()
	started, completed, _, _ := e.turnCounts(label)
	res.InFlight = started - completed
	err := e.server.Restart(ctx, signal == "kill")
	wg.Wait()
	if err == nil {
		_, err = WaitReady(ctx, e.w.Admin, settleTimeout)
	}
	if err != nil {
		res.Unsettled = n
		return res
	}
	resume()
	res.Recovered = true
	res.RecoveryMS = time.Since(began).Milliseconds()
	states := make([]string, n)
	acked := make([]bool, n)
	var again atomic.Int64
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if subs[i] == 0 {
				_, subs[i] = e.send(ctx, convs[i], e.marker(label, i))
			} else {
				acked[i] = true
			}
			if subs[i] == 0 {
				states[i] = "timeout"
				return
			}
			states[i] = e.settle(ctx, convs[i], subs[i], settleTimeout)
			if retry, submission := e.send(ctx, convs[i], e.marker(label, i)); retry.OK() && submission != subs[i] {
				again.Add(1)
				e.settle(ctx, convs[i], submission, settleTimeout)
			}
		}()
	}
	wg.Wait()
	for i, state := range states {
		switch {
		case acked[i]:
			res.Acknowledged++
		default:
			res.Resent++
		}
		switch state {
		case "ready":
			res.Replied++
		case "no_reply":
			res.Unanswered++
		default:
			res.Unsettled++
		}
	}
	res.RetryNewSubmission = int(again.Load())
	res.TurnsStarted, res.TurnsCompleted, res.TurnsRestarted, res.RepeatedTurns = e.turnCounts(label)
	return res
}
