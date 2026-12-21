package loadtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	streamsPerUser       = 12
	streamCap            = 16
	streamConversations  = 10
	restartConversations = 25
	turnTimeout          = 2 * time.Minute
	settleTimeout        = 90 * time.Second
	settlePoll           = 200 * time.Millisecond
	accessLossGrace      = 500 * time.Millisecond
	minStreamTurn        = 3 * time.Second
	minNodeMajor         = 22
)

var (
	ErrChatSetup      = errors.New("the chat scenarios could not be set up")
	ErrStreamCap      = errors.New("the per-user stream cap did not hold")
	ErrStreamLeak     = errors.New("a reader who lost access still received events")
	ErrAccessLoss     = errors.New("the access loss did not happen during a turn, so it proves nothing")
	ErrTurnRepeated   = errors.New("a turn ran twice or a retried request made a new turn")
	ErrNotSettled     = errors.New("a conversation was not answered after the server's restart")
	ErrNotRestarted   = errors.New("the server did not come back after it was stopped")
	ErrNotInterrupted = errors.New("the stop did not interrupt a turn, so the restart proves nothing")
)

type ChatConfig struct {
	Enabled  bool
	Levels   []int
	Events   int
	Delay    time.Duration
	Viewers  int
	Readers  int
	Restarts []string
}

type ChatLevel struct {
	LevelResult
	ServerRSSPeakKiB  int64  `json:"server_rss_peak_kib"`
	SidecarRSSPeakKiB int64  `json:"sidecar_rss_peak_kib"`
	BusyReturns       *int64 `json:"busy_returns"`
}

type StreamsResult struct {
	Conversations    int      `json:"conversations"`
	Viewers          int      `json:"viewers"`
	Readers          int      `json:"readers"`
	StreamOpen       OpStats  `json:"stream_open"`
	ViewerFirstEvent OpStats  `json:"viewer_first_event"`
	CapOpened        int      `json:"cap_opened"`
	CapCode          string   `json:"cap_code"`
	CapReopened      bool     `json:"cap_reopened"`
	LostDuringTurn   bool     `json:"lost_during_turn"`
	LostStreamEnded  bool     `json:"lost_stream_ended"`
	LostDenied       bool     `json:"lost_denied"`
	LeakedEvents     int      `json:"leaked_events"`
	Failures         []string `json:"failures"`
}

type RestartResult struct {
	Signal             string `json:"signal"`
	Conversations      int    `json:"conversations"`
	Acknowledged       int    `json:"acknowledged"`
	Resent             int    `json:"resent"`
	RecoveryMS         int64  `json:"recovery_ms"`
	Replied            int    `json:"replied"`
	Unanswered         int    `json:"unanswered"`
	Unsettled          int    `json:"unsettled"`
	Recovered          bool   `json:"recovered"`
	InFlight           int    `json:"in_flight_at_stop"`
	WaitExpired        bool   `json:"wait_expired"`
	TurnsStarted       int    `json:"turns_started"`
	TurnsCompleted     int    `json:"turns_completed"`
	TurnsRestarted     int    `json:"turns_restarted"`
	RepeatedTurns      int    `json:"repeated_turns"`
	RetryNewSubmission int    `json:"retry_new_submission"`
}

type ChatResult struct {
	Events       int             `json:"events_per_turn"`
	DelayMS      int64           `json:"event_delay_ms"`
	SetupFailure string          `json:"setup_failure,omitempty"`
	Levels       []ChatLevel     `json:"levels"`
	Streams      *StreamsResult  `json:"streams,omitempty"`
	Restarts     []RestartResult `json:"restarts,omitempty"`
}

func (r *ChatResult) Err() error {
	if r == nil {
		return nil
	}
	var errs []error
	if r.SetupFailure != "" {
		errs = append(errs, ErrChatSetup)
	}
	if s := r.Streams; s != nil {
		if s.CapOpened != streamCap || s.CapCode != "too_many_streams" || !s.CapReopened {
			errs = append(errs, ErrStreamCap)
		}
		if s.LeakedEvents > 0 || !s.LostDenied || !s.LostStreamEnded {
			errs = append(errs, ErrStreamLeak)
		}
		if !s.LostDuringTurn {
			errs = append(errs, ErrAccessLoss)
		}
	}
	add := func(err error) {
		if !slices.Contains(errs, err) {
			errs = append(errs, err)
		}
	}
	for _, restart := range r.Restarts {
		if !restart.Recovered {
			add(ErrNotRestarted)
		}
		if restart.Unsettled > 0 || restart.Unanswered > 0 || restart.Replied != restart.Conversations {
			add(ErrNotSettled)
		}
		if restart.InFlight <= 0 || restart.WaitExpired {
			add(ErrNotInterrupted)
		}
		if restart.RepeatedTurns > 0 || restart.RetryNewSubmission > 0 {
			add(ErrTurnRepeated)
		}
	}
	return errors.Join(errs...)
}

func (c Config) validateChat() error {
	chat := c.Chat
	if !chat.Enabled {
		if c.AgentEntry != "" && c.Scenario != ScenarioCLICaps {
			return errors.New("-agent-entry is only for -chat or -scenario cli_caps")
		}
		return nil
	}
	if c.URL != "" {
		return errors.New("-chat starts its own server: it restarts it and needs the agent runtime, so it can't be used with -url")
	}
	if c.AgentEntry == "" {
		return errors.New("-chat needs -agent-entry, the built agent runtime (agent/dist/index.js)")
	}
	if len(chat.Levels) == 0 {
		return errors.New("-chat-levels: at least one number of conversations")
	}
	for _, level := range chat.Levels {
		if level < 1 || level > 200 {
			return fmt.Errorf("-chat-levels: %d is not a number of conversations from 1 to 200", level)
		}
	}
	switch {
	case chat.Events < 1 || chat.Events > 1000:
		return errors.New("-chat-events: from 1 to 1000")
	case chat.Delay < 0 || chat.Delay > 10*time.Second:
		return errors.New("-chat-delay: from 0 to 10s")
	case chat.Viewers < 0 || chat.Viewers > 32 || chat.Readers < chat.Viewers || chat.Readers > 64:
		return errors.New("-chat-viewers: from 0 to 32, and -chat-readers from the viewers up to 64")
	}
	for _, signal := range chat.Restarts {
		if signal != "term" && signal != "kill" {
			return errors.New("-chat-restart: term, kill, or both separated by a comma")
		}
	}
	if (chat.Viewers > 0 || len(chat.Restarts) > 0) && time.Duration(chat.Events)*chat.Delay < minStreamTurn {
		return fmt.Errorf("-chat-events × -chat-delay is a turn of less than %s, too short for the streams and the restart: lengthen it, or leave them out with -chat-viewers 0 and an empty -chat-restart", minStreamTurn)
	}
	return nil
}

func nodeMajor(version string) int {
	major, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(version), "v"), ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return 0
	}
	return n
}

func (c Config) chatPrerequisites() error {
	if _, err := exec.LookPath("node"); err != nil {
		return fmt.Errorf("-chat needs Node.js %d or newer for the agent runtime, and none is in PATH", minNodeMajor)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "node", "--version").Output()
	if err != nil || nodeMajor(string(out)) < minNodeMajor {
		return fmt.Errorf("-chat needs Node.js %d or newer for the agent runtime", minNodeMajor)
	}
	if info, err := os.Stat(c.AgentEntry); err != nil || info.IsDir() {
		return errors.New("-chat needs the built agent runtime: run pnpm --filter @taskto/agent build, then pass -agent-entry agent/dist/index.js")
	}
	return nil
}

func (c Config) withChatFlags(flags []string) []string {
	if !c.Chat.Enabled {
		return flags
	}
	return append(slices.Clone(flags), "-agent", "-agent-entry="+c.AgentEntry)
}

type chatEnv struct {
	w        *World
	server   *Server
	model    *FakeModel
	cfg      Config
	provider string
	owners   []*Actor
	readers  []*Actor
	run      string
}

type chatConv struct {
	user *Actor
	id   int64
}

type barrier struct {
	wg      sync.WaitGroup
	release chan struct{}
}

func newBarrier(n int) *barrier {
	b := &barrier{release: make(chan struct{})}
	b.wg.Add(n)
	go func() { b.wg.Wait(); close(b.release) }()
	return b
}

func (b *barrier) arrive(ctx context.Context) {
	b.wg.Done()
	select {
	case <-b.release:
	case <-ctx.Done():
	}
}

func RunChat(ctx context.Context, w *World, server *Server, cfg Config) ScenarioResult {
	chat := &ChatResult{Events: cfg.Chat.Events, DelayMS: cfg.Chat.Delay.Milliseconds(), Levels: []ChatLevel{}}
	result := ScenarioResult{Name: "chat", Chat: chat}
	model, err := StartFakeModel(cfg.Chat.Events, cfg.Chat.Delay)
	if err != nil {
		chat.SetupFailure = "fake_model"
		return result
	}
	defer model.Close()
	suffix := make([]byte, 3)
	_, _ = rand.Read(suffix)
	e := &chatEnv{w: w, server: server, model: model, cfg: cfg, run: hex.EncodeToString(suffix)}
	if code := e.setup(ctx); code != "" {
		chat.SetupFailure = code
		return result
	}
	for _, n := range cfg.Chat.Levels {
		if ctx.Err() != nil {
			return result
		}
		chat.Levels = append(chat.Levels, e.level(ctx, n))
	}
	if cfg.Chat.Viewers > 0 && ctx.Err() == nil {
		chat.Streams = e.streams(ctx)
	}
	for _, signal := range cfg.Chat.Restarts {
		if ctx.Err() == nil {
			chat.Restarts = append(chat.Restarts, e.restart(ctx, signal))
		}
	}
	return result
}

func (e *chatEnv) users(ctx context.Context, n int, name string) ([]*Actor, error) {
	users := make([]*Actor, n)
	err := each(ctx, n, 4, func(i int) (err error) {
		users[i], err = e.w.addUser(ctx, name)
		return err
	})
	return users, err
}

func (e *chatEnv) setup(ctx context.Context) string {
	var account struct {
		Provider string `json:"provider"`
	}
	reply := e.w.Admin.Do(ctx, "POST", e.w.path("/providers"), map[string]any{
		"name": "load-fake", "display_name": "Load fake", "base_url": e.model.URL, "api_key": fakeModelKey,
		"models": []map[string]string{{"id": fakeModelID}},
	}, &account)
	if !reply.OK() || account.Provider == "" {
		return "provider"
	}
	e.provider = account.Provider
	most := slices.Max(e.cfg.Chat.Levels)
	if len(e.cfg.Chat.Restarts) > 0 {
		most = max(most, restartConversations)
	}
	var err error
	if e.owners, err = e.users(ctx, (most+streamsPerUser-1)/streamsPerUser, "Chat Owner"); err != nil {
		return "users"
	}
	if e.readers, err = e.users(ctx, e.cfg.Chat.Readers, "Chat Reader"); err != nil {
		return "users"
	}
	probe := e.w.Probe
	if probe == nil {
		return ""
	}
	conv, reply := e.newConversation(ctx, probe.Owner)
	if !reply.OK() || !probe.Owner.Client.Do(ctx, "GET", e.w.path("/conversations/", conv), nil, nil).OK() {
		return "probe_conversation"
	}
	probe.Conversation.Store(conv)
	return ""
}

func (e *chatEnv) newConversation(ctx context.Context, u *Actor) (int64, Reply) {
	var created struct {
		ID int64 `json:"id"`
	}
	reply := u.Client.Do(ctx, "POST", e.w.path("/conversations"), map[string]any{
		"title": "Load chat", "model": map[string]string{"provider": e.provider, "model_id": fakeModelID},
	}, &created)
	return created.ID, reply
}

func (e *chatEnv) marker(label string, i int) string {
	return fmt.Sprintf("load-turn-%s-%s-%d", e.run, label, i)
}

func (e *chatEnv) send(ctx context.Context, c chatConv, marker string) (Reply, int64) {
	var sent struct {
		SubmissionID int64 `json:"submission_id"`
	}
	reply := c.user.Client.Do(ctx, "POST", e.w.path("/conversations/", c.id, "/messages"),
		map[string]string{"content": "Answer " + marker + " briefly.", "request_id": "req-" + marker}, &sent)
	return reply, sent.SubmissionID
}

func (e *chatEnv) settle(ctx context.Context, c chatConv, submission int64, budget time.Duration) string {
	deadline := time.Now().Add(budget)
	for {
		var body struct {
			Status string `json:"status"`
		}
		reply := c.user.Client.Do(ctx, "GET", e.w.path("/conversations/", c.id, "/submissions/", submission, "/reply"), nil, &body)
		switch {
		case reply.OK() && (body.Status == "ready" || body.Status == "no_reply"):
			return body.Status
		case reply.Status == 404:
			return "lost"
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return "timeout"
		}
		select {
		case <-ctx.Done():
		case <-time.After(settlePoll):
		}
	}
}

func assistantOutput(data string) bool {
	return strings.Contains(data, `["docs","pi.live","generation","message"],{"role":"assistant"`)
}

func completionOp(state string, elapsed time.Duration) Op {
	op := Op{Kind: "completion", Elapsed: elapsed, Status: 200}
	if state != "ready" {
		op.Status, op.Code = 0, state
	}
	return op
}

func (e *chatEnv) streamedTurn(ctx context.Context, c chatConv, marker string, gate *barrier) []Op {
	opened := make(chan struct{}, 1)
	first := make(chan time.Time, 1)
	var armed atomic.Bool
	stream, reply := c.user.Client.Watch(ctx, e.w.path("/conversations/", c.id, "/events"), func(ev StreamEvent) {
		switch {
		case ev.Type == "value":
			select {
			case opened <- struct{}{}:
			default:
			}
		case ev.Type == "ops" && armed.Load() && assistantOutput(ev.Data):
			select {
			case first <- ev.At:
			default:
			}
		}
	})
	if stream == nil {
		gate.arrive(ctx)
		return []Op{{Kind: "stream", Elapsed: reply.Elapsed, Status: reply.Status, Code: reply.Code}}
	}
	defer stream.Close()
	select {
	case <-opened:
	case <-time.After(turnTimeout):
	case <-ctx.Done():
	}
	gate.arrive(ctx)
	armed.Store(true)
	start := time.Now()
	sent, submission := e.send(ctx, c, marker)
	ops := []Op{{Kind: "send", Elapsed: sent.Elapsed, Status: sent.Status, Code: sent.Code}}
	if !sent.OK() {
		return ops
	}
	select {
	case at := <-first:
		ops = append(ops, Op{Kind: "first_event", Elapsed: at.Sub(start), Status: 200})
	case <-time.After(turnTimeout):
		ops = append(ops, Op{Kind: "first_event", Elapsed: turnTimeout, Code: "timeout"})
	case <-ctx.Done():
		return ops
	}
	state := e.settle(ctx, c, submission, turnTimeout)
	return append(ops, completionOp(state, time.Since(start)))
}

func (e *chatEnv) peakRSS(ctx context.Context) func() (server, sidecar int64) {
	ctx, stop := context.WithCancel(ctx)
	done := make(chan [2]int64, 1)
	go func() {
		var peaks [2]int64
		for {
			peaks[0], peaks[1] = max(peaks[0], e.server.RSSKiB()), max(peaks[1], e.server.ChildrenRSSKiB())
			select {
			case <-ctx.Done():
				done <- peaks
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
	}()
	return func() (int64, int64) {
		stop()
		peaks := <-done
		return peaks[0], peaks[1]
	}
}

func (e *chatEnv) busyReturns(ctx context.Context) *int64 {
	var body struct {
		SQLite struct {
			BusyReturns int64 `json:"busy_returns"`
		} `json:"sqlite"`
	}
	if !e.w.Admin.Do(ctx, "GET", e.w.path("/capacity/load"), nil, &body).OK() {
		return nil
	}
	return &body.SQLite.BusyReturns
}

func (e *chatEnv) level(ctx context.Context, n int) ChatLevel {
	before := e.busyReturns(ctx)
	stopSampling := e.peakRSS(ctx)
	var (
		mu    sync.Mutex
		all   []Op
		wg    sync.WaitGroup
		gate  = newBarrier(n)
		label = "l" + strconv.Itoa(n)
		start = time.Now()
	)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			user := e.owners[i%len(e.owners)]
			id, reply := e.newConversation(ctx, user)
			var ops []Op
			if reply.OK() {
				ops = e.streamedTurn(ctx, chatConv{user, id}, e.marker(label, i), gate)
			} else {
				gate.arrive(ctx)
			}
			ops = append(ops, Op{Kind: "create", Elapsed: reply.Elapsed, Status: reply.Status, Code: reply.Code})
			mu.Lock()
			all = append(all, ops...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	level := ChatLevel{LevelResult: LevelResult{Clients: n, DurationMS: elapsed.Milliseconds(), Ops: map[string]OpStats{}}}
	byKind := map[string][]Op{}
	for _, op := range all {
		byKind[op.Kind] = append(byKind[op.Kind], op)
	}
	for kind, ops := range byKind {
		level.Ops[kind] = Summarize(ops, elapsed)
	}
	level.ServerRSSPeakKiB, level.SidecarRSSPeakKiB = stopSampling()
	if after := e.busyReturns(ctx); before != nil && after != nil {
		delta := *after - *before
		level.BusyReturns = &delta
	}
	return level
}
