package loadtest

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	searchDefaultSpaces   = 100
	searchDefaultReadable = 10
	searchDefaultCatchUp  = 200
	searchMaxPassages     = 1_000_000
	searchVocabulary      = 5000
	searchFillWorkers     = 16
	searchWriterEvery     = 20 * time.Millisecond
	searchIndexTimeout    = 45 * time.Minute
	searchPageLimit       = 20
	searchPagesChecked    = 5
	searchHybridQueries   = 40
	searchModel           = "load-embed"
	searchSentinel        = "lsnoconsentx"
	searchHold            = "lsholdx"
	searchFollowUp        = "term0x"
	searchModeHybrid      = "hybrid"
	searchNoticePending   = "pending"
	searchFollowPages     = 2
	searchPendingPolls    = 40
	searchPendingEvery    = 250 * time.Millisecond
	searchErrorPercent    = 1
	searchJudgedQueries   = 300
	searchJudgedLimit     = 2 * time.Minute
	searchJudgedEvery     = 5 * time.Millisecond
)

var (
	searchLevels = []int{1, 8, 32}

	ErrSearch = errors.New("the search scenario failed")
)

type SearchConfig struct {
	Rungs    []int
	CatchUp  int
	Spaces   int
	Readable int
}

func Ladder(large bool) []int {
	if large {
		return []int{1_000, 10_000, 100_000, 1_000_000}
	}
	return []int{1_000, 10_000, 100_000}
}

func (c SearchConfig) spaces() int {
	if c.Spaces == 0 {
		return searchDefaultSpaces
	}
	return c.Spaces
}

func (c SearchConfig) readable() int {
	if c.Readable == 0 {
		return searchDefaultReadable
	}
	return c.Readable
}

func (c SearchConfig) catchUp() int {
	if c.CatchUp == 0 {
		return searchDefaultCatchUp
	}
	return c.CatchUp
}

func (c SearchConfig) Validate() error {
	if len(c.Rungs) == 0 {
		return nil
	}
	if c.Spaces < 0 || c.Readable < 0 {
		return errors.New("-search: the spaces and the readable ones can't be negative")
	}
	if c.CatchUp < 0 || c.CatchUp > 100_000 {
		return errors.New("-search-catchup: from 0 to 100000 commits")
	}
	if c.spaces()%c.readable() != 0 || c.spaces() < 2*c.readable() {
		return errors.New("-search: the spaces must be a multiple of the readable ones, and at least twice as many")
	}
	prev := 0
	for _, n := range c.Rungs {
		if n <= prev || n > searchMaxPassages {
			return fmt.Errorf("-search: rungs must rise, each from 1 to %d passages", searchMaxPassages)
		}
		prev = n
	}
	if c.Rungs[0] < c.spaces() {
		return errors.New("-search: the first rung needs at least one passage per space")
	}
	return nil
}

type SearchEnv struct {
	Seed        uint64
	Duration    time.Duration
	LocalServer bool
	RSS         func() int64
	ServerFlags []string
}

type SearchRung struct {
	Passages       int           `json:"passages"`
	FillMS         int64         `json:"fill_ms"`
	IndexBuildMS   int64         `json:"index_build_ms"`
	CatchUpCommits int           `json:"catch_up_commits"`
	CatchUpMS      int64         `json:"catch_up_ms"`
	IndexSurplus   int           `json:"index_surplus"`
	Levels         []LevelResult `json:"levels"`
}

type SearchAccess struct {
	Queries        int64 `json:"queries"`
	FailedQueries  int64 `json:"failed_queries"`
	HybridReplies  int64 `json:"hybrid_replies"`
	ResultsChecked int64 `json:"results_checked"`
	Denied         int64 `json:"denied_queries"`
	Controls       int64 `json:"control_queries"`
	ControlsFailed int64 `json:"controls_failed"`
	Violations     int64 `json:"violations"`
}

type SearchRemoval struct {
	Ran            bool `json:"ran"`
	BeforeHits     int  `json:"before_hits"`
	FollowUpBefore int  `json:"follow_up_before"`
	PendingBefore  int  `json:"pending_before"`
	HybridAfter    int  `json:"hybrid_after"`
	CheckErrors    int  `json:"check_errors"`
	Leaks          int  `json:"leaks"`
	ScopedStatus   int  `json:"scoped_status"`
}

type SearchSemantic struct {
	Status        string `json:"status"`
	Code          string `json:"code,omitempty"`
	Consented     int    `json:"consented_spaces"`
	EmbedMS       int64  `json:"embed_ms"`
	Requests      int64  `json:"embedding_requests"`
	Inputs        int64  `json:"embedding_inputs"`
	PendingStart  *int   `json:"pending_at_start,omitempty"`
	PendingEnd    *int   `json:"pending_at_end,omitempty"`
	Embedded      *int   `json:"embedded_documents,omitempty"`
	CacheCapBytes int64  `json:"vector_cache_cap_bytes"`
	RSSMeasured   bool   `json:"rss_measured"`
	RSSBeforeKiB  int64  `json:"rss_before_kib,omitempty"`
	RSSAfterKiB   int64  `json:"rss_after_kib,omitempty"`
}

type SearchResult struct {
	Spaces   int             `json:"spaces"`
	Readable int             `json:"readable_spaces"`
	Probes   int             `json:"probe_users"`
	Rungs    []SearchRung    `json:"rungs"`
	Access   SearchAccess    `json:"access"`
	Removal  SearchRemoval   `json:"removal"`
	Semantic *SearchSemantic `json:"semantic,omitempty"`
	Failure  string          `json:"failure,omitempty"`
}

func (r *SearchResult) Err() error {
	if r == nil || r.Failure == "" {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrSearch, r.Failure)
}

type searchPage struct {
	Results []struct {
		SpaceID int64 `json:"space_id"`
	} `json:"results"`
	Mode       string `json:"mode"`
	NextOffset *int   `json:"next_offset"`
	Notices    []struct {
		Code  string `json:"code"`
		Count int    `json:"count"`
	} `json:"notices"`
}

func (p searchPage) pending() int {
	n := 0
	for _, notice := range p.Notices {
		if notice.Code == searchNoticePending {
			n += notice.Count
		}
	}
	return n
}

func (p searchPage) fromSpace(id int64) int {
	n := 0
	for _, r := range p.Results {
		if r.SpaceID == id {
			n++
		}
	}
	return n
}

type searchRun struct {
	w         *World
	cfg       SearchConfig
	env       SearchEnv
	spaces    []int64
	users     []*Actor
	allowed   []map[int64]bool
	removed   *Actor
	result    *SearchResult
	hybrid    atomic.Bool
	next      atomic.Int64
	written   atomic.Int64
	baseline  int
	failOnce  sync.Once
	fake      *fakeEmbeddings
	account   int64
	consented []int64
	surplus   int

	pendingPolls int
	indexTimeout time.Duration
	lastState    *indexState
	closeOnce    sync.Once
	tally        struct{ queries, failed, hybrid, checked, denied, controls, controlsFailed, violations atomic.Int64 }
}

func (s *searchRun) fail(code string) {
	s.failOnce.Do(func() { s.result.Failure = code })
}

func streamOf(name string, parts ...int) uint64 {
	h := fnv.New64a()
	_, _ = fmt.Fprint(h, name, parts)
	return h.Sum64()
}

func searchWord(r *rand.Rand) string {
	return "term" + strconv.Itoa(int(searchVocabulary*math.Pow(r.Float64(), 3))) + "x"
}

func spaceMarker(i int) string { return "lsmark" + strconv.Itoa(i) + "x" }

func searchDocument(seed uint64, seq, space, spaces int) string {
	r := rand.New(rand.NewPCG(seed, streamOf("doc", seq)))
	var b strings.Builder
	b.WriteString("# " + searchWord(r) + " " + searchWord(r) + "\n\n" + spaceMarker(space) + "\n")
	if space == spaces-1 {
		b.WriteString(searchSentinel + "\n")
	}
	for line := 0; line < 5+r.IntN(6); line++ {
		for range 12 {
			b.WriteString(searchWord(r) + " ")
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (s *searchRun) reserve(n int) int { return int(s.next.Add(int64(n))) - n }

func (s *searchRun) put(ctx context.Context, seq, space int) Reply {
	path := fmt.Sprintf("load-search/d%d.md", seq)
	reply := s.w.putDoc(ctx, s.w.Admin, s.spaces[space], path, searchDocument(s.env.Seed, seq, space, len(s.spaces)))
	if reply.OK() {
		s.written.Add(1)
	}
	return reply
}

func (s *searchRun) fill(ctx context.Context, n int) error {
	if n <= 0 {
		return nil
	}
	first := s.reserve(n)
	return each(ctx, n, searchFillWorkers, func(i int) error {
		if reply := s.put(ctx, first+i, (first+i)%len(s.spaces)); !reply.OK() {
			return reply.Err("search document")
		}
		return nil
	})
}

type indexState struct {
	Documents int `json:"documents"`
	Pending   int `json:"pending"`
}

func (s *searchRun) state(ctx context.Context) (indexState, error) {
	var st indexState
	if reply := s.w.Admin.Do(ctx, "GET", s.w.path("/search/settings"), nil, &st); !reply.OK() {
		return st, reply.Err("search settings")
	}
	return st, nil
}

func (s *searchRun) awaitIndexed(ctx context.Context, noPending bool) error {
	timeout := s.indexTimeout
	if timeout == 0 {
		timeout = searchIndexTimeout
	}
	deadline := time.Now().Add(timeout)
	for {
		st, err := s.state(ctx)
		s.lastState = nil
		if err == nil {
			s.lastState = &st
		}
		expected := s.baseline + int(s.written.Load())
		if err == nil && st.Documents >= expected && (!noPending || st.Pending == 0) {
			s.surplus = st.Documents - expected
			return nil
		}
		if time.Now().After(deadline) {
			s.fail("index_timed_out")
			return ErrSearch
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (s *searchRun) steadyBaseline(ctx context.Context) error {
	last := -1
	for range 240 {
		st, err := s.state(ctx)
		if err != nil {
			return err
		}
		if st.Documents == last {
			s.baseline = st.Documents
			return nil
		}
		last = st.Documents
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	s.baseline = last
	return nil
}

func (s *searchRun) setup(ctx context.Context, admin *Client, workspace int64) error {
	s.w = &World{Admin: admin, Workspace: workspace}
	readable := s.cfg.readable()
	probes := len(s.spaces) / readable
	s.users = make([]*Actor, probes)
	if err := each(ctx, probes+1, 4, func(i int) (err error) {
		actor, err := s.w.addUser(ctx, fmt.Sprintf("Load Search User %d", i+1))
		if i == probes {
			s.removed = actor
		} else {
			s.users[i] = actor
		}
		return err
	}); err != nil {
		return err
	}
	s.allowed = make([]map[int64]bool, probes)
	for i := range s.allowed {
		s.allowed[i] = map[int64]bool{}
	}
	return each(ctx, len(s.spaces), 8, func(i int) error {
		id, err := s.w.addSpace(ctx, fmt.Sprintf("Load Search Space %d", i+1))
		if err != nil {
			return err
		}
		s.spaces[i] = id
		if err := s.w.addMember(ctx, id, s.users[i/readable].ID, "viewer"); err != nil {
			return err
		}
		if i < readable {
			return s.w.addMember(ctx, id, s.removed.ID, "viewer")
		}
		return nil
	})
}

func (s *searchRun) query(ctx context.Context, c *Client, q string, post bool, offset int) (Reply, searchPage) {
	var page searchPage
	if post {
		body := map[string]any{"q": q, "limit": searchPageLimit, "offset": offset}
		return c.Do(ctx, "POST", s.w.path("/search"), body, &page), page
	}
	path := s.w.path("/search", "?q="+url.QueryEscape(q)+"&limit="+strconv.Itoa(searchPageLimit)+"&offset="+strconv.Itoa(offset))
	return c.Do(ctx, "GET", path, nil, &page), page
}

func (s *searchRun) tallyPage(user int, page searchPage) {
	for _, res := range page.Results {
		s.tally.checked.Add(1)
		if !s.allowed[user][res.SpaceID] {
			s.tally.violations.Add(1)
		}
	}
}

func (s *searchRun) follow(ctx context.Context, user int, q string, post bool, page searchPage) {
	for range searchFollowPages {
		if page.NextOffset == nil {
			return
		}
		reply, next := s.query(ctx, s.users[user].Client, q, post, *page.NextOffset)
		if ctx.Err() != nil && reply.Status == 0 {
			return
		}
		if !reply.OK() {
			s.tally.failed.Add(1)
			return
		}
		s.tallyPage(user, next)
		page = next
	}
}

func (s *searchRun) one(ctx context.Context, r *rand.Rand, user int) Op {
	readable := s.cfg.readable()
	kind, q := "search", searchWord(r)
	denied, control := false, false
	switch n := r.IntN(100); {
	case n < 5:
		kind, denied = "search_denied", true
		q = spaceMarker((user*readable + readable + r.IntN(len(s.spaces)-readable)) % len(s.spaces))
	case n < 15:
		kind, control = "search_marker", true
		q = spaceMarker(user*readable + r.IntN(readable))
	}
	post := s.hybrid.Load() && kind == "search" && r.IntN(5) == 0
	if post {
		kind = "search_hybrid"
	}
	reply, page := s.query(ctx, s.users[user].Client, q, post, 0)
	if ctx.Err() != nil && reply.Status == 0 {
		return Op{Kind: kind}
	}
	s.tally.queries.Add(1)
	if !reply.OK() {
		s.tally.failed.Add(1)
	}
	if denied {
		s.tally.denied.Add(1)
	}
	if post && page.Mode == searchModeHybrid {
		s.tally.hybrid.Add(1)
	}
	s.tallyPage(user, page)
	if reply.OK() && r.IntN(4) == 0 {
		s.follow(ctx, user, q, post, page)
	}
	if control {
		s.tally.controls.Add(1)
		if !reply.OK() || len(page.Results) == 0 {
			s.tally.controlsFailed.Add(1)
		}
	}
	return Op{Kind: kind, Elapsed: reply.Elapsed, Status: reply.Status, Code: reply.Code}
}

func (s *searchRun) client(ctx context.Context, level, index int) []Op {
	r := rand.New(rand.NewPCG(s.env.Seed, streamOf("client", level, index)))
	var ops []Op
	for ctx.Err() == nil {
		if op := s.one(ctx, r, index%len(s.users)); op.Status != 0 || ctx.Err() == nil {
			ops = append(ops, op)
		}
	}
	return ops
}

func (s *searchRun) writer(ctx context.Context) []Op {
	r := rand.New(rand.NewPCG(s.env.Seed, streamOf("writer")))
	var ops []Op
	for ctx.Err() == nil {
		reply := s.put(ctx, s.reserve(1), s.cfg.readable()+r.IntN(len(s.spaces)-s.cfg.readable()))
		if ctx.Err() != nil && reply.Status == 0 {
			break
		}
		ops = append(ops, Op{Kind: "write", Elapsed: reply.Elapsed, Status: reply.Status, Code: reply.Code})
		select {
		case <-ctx.Done():
		case <-time.After(searchWriterEvery):
		}
	}
	return ops
}

func (s *searchRun) level(ctx context.Context, clients int, during func(context.Context)) LevelResult {
	levelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu  sync.Mutex
		all []Op
		wg  sync.WaitGroup
	)
	collect := func(ops []Op) {
		mu.Lock()
		all = append(all, ops...)
		mu.Unlock()
	}
	start := time.Now()
	wg.Add(2)
	go func() { defer wg.Done(); defer cancel(); s.awaitLevelEnd(ctx, during != nil) }()
	go func() { defer wg.Done(); collect(s.writer(levelCtx)) }()
	if during != nil {
		wg.Add(1)
		go func() { defer wg.Done(); during(ctx) }()
	}
	for i := range clients {
		wg.Add(1)
		go func() { defer wg.Done(); collect(s.client(levelCtx, clients, i)) }()
	}
	wg.Wait()
	elapsed := time.Since(start)
	byKind := map[string][]Op{}
	for _, op := range all {
		byKind[op.Kind] = append(byKind[op.Kind], op)
	}
	res := LevelResult{Clients: clients, DurationMS: elapsed.Milliseconds(), Ops: map[string]OpStats{}}
	for kind, ops := range byKind {
		res.Ops[kind] = Summarize(ops, elapsed)
	}
	return res
}

func (s *searchRun) awaitLevelEnd(ctx context.Context, judged bool) {
	enough := s.tally.queries.Load() + searchJudgedQueries
	limit := time.Now().Add(s.env.Duration + searchJudgedLimit)
	for wait := s.env.Duration; ; wait = searchJudgedEvery {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if !judged || s.tally.queries.Load() >= enough || time.Now().After(limit) {
			return
		}
	}
}

func (s *searchRun) removeMidRun(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(s.env.Duration / 2):
	}
	rem := &s.result.Removal
	c, space := s.removed.Client, s.spaces[0]
	marker := spaceMarker(0)
	hybrid := s.hybrid.Load()
	if reply := s.w.putDoc(ctx, s.w.Admin, space, "load-search/control.md", controlDocument(hybrid)); !reply.OK() {
		s.fail("removal_control_failed")
		return
	}
	s.written.Add(1)
	_, before := s.query(ctx, c, marker, false, 0)
	rem.BeforeHits = before.fromSpace(space)
	rem.FollowUpBefore = s.followUpHits(ctx, c, space)
	if hybrid {
		rem.PendingBefore = s.awaitPending(ctx, c)
	}
	if reply := s.w.Admin.Do(ctx, "DELETE", s.w.path("/spaces/", space, "/members/", s.removed.ID), nil, nil); !reply.OK() {
		s.fail("removal_failed")
		return
	}
	rem.Ran = true
	check := func(post bool, q string) {
		for page, offset := 0, 0; page < searchPagesChecked; page++ {
			reply, got := s.query(ctx, c, q, post, offset)
			if !reply.OK() {
				rem.CheckErrors++
				return
			}
			rem.Leaks += got.fromSpace(space)
			if !post && q == marker && (len(got.Results) > 0 || got.NextOffset != nil) {
				rem.Leaks++
			}
			if post {
				if got.Mode == searchModeHybrid {
					rem.HybridAfter++
				}
				if got.pending() > 0 {
					rem.Leaks++
				}
			}
			if got.NextOffset == nil {
				return
			}
			offset = *got.NextOffset
		}
	}
	check(false, marker)
	check(false, searchFollowUp)
	if hybrid {
		check(true, marker)
		check(true, searchFollowUp)
	}
	rem.ScopedStatus = c.Do(ctx, "GET", s.w.path("/spaces/", space, "/search?q="+searchFollowUp), nil, nil).Status
}

func controlDocument(hold bool) string {
	var b strings.Builder
	b.WriteString("# " + spaceMarker(0) + "\n\n")
	for range 5 {
		b.WriteString(searchFollowUp + " ")
	}
	if hold {
		b.WriteString("\n" + searchHold + "\n")
	}
	return b.String()
}

func (s *searchRun) followUpHits(ctx context.Context, c *Client, space int64) int {
	hits := 0
	for page, offset := 0, 0; page < searchPagesChecked; page++ {
		reply, got := s.query(ctx, c, searchFollowUp, false, offset)
		if !reply.OK() {
			return hits
		}
		hits += got.fromSpace(space)
		if got.NextOffset == nil {
			return hits
		}
		offset = *got.NextOffset
	}
	return hits
}

func (s *searchRun) awaitPending(ctx context.Context, c *Client) int {
	polls := searchPendingPolls
	if s.pendingPolls > 0 {
		polls = s.pendingPolls
	}
	for range polls {
		reply, page := s.query(ctx, c, spaceMarker(0), true, 0)
		if reply.OK() && page.Mode == searchModeHybrid && page.pending() > 0 {
			return page.pending()
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(searchPendingEvery):
		}
	}
	return 0
}

func RunSearch(ctx context.Context, admin *Client, workspace int64, cfg SearchConfig, env SearchEnv) ScenarioResult {
	s := &searchRun{cfg: cfg, env: env, spaces: make([]int64, cfg.spaces())}
	s.result = &SearchResult{Spaces: len(s.spaces), Readable: cfg.readable(), Probes: len(s.spaces) / cfg.readable()}
	out := ScenarioResult{Name: "search_ladder", Search: s.result}
	defer s.closeSemantic()
	defer s.stopSemantic(ctx)
	if err := s.setup(ctx, admin, workspace); err != nil {
		s.fail("setup_failed")
		return out
	}
	for i := range s.users {
		for k := range cfg.readable() {
			s.allowed[i][s.spaces[i*cfg.readable()+k]] = true
		}
	}
	if err := s.steadyBaseline(ctx); err != nil {
		s.fail("setup_failed")
		return out
	}
	for i, n := range cfg.Rungs {
		last := i == len(cfg.Rungs)-1
		rung := SearchRung{Passages: n, CatchUpCommits: cfg.catchUp()}
		start := time.Now()
		if err := s.fill(ctx, n-int(s.written.Load())); err != nil {
			s.fail("fill_failed")
			return out
		}
		rung.FillMS = time.Since(start).Milliseconds()
		if s.awaitIndexed(ctx, false) != nil {
			return out
		}
		rung.IndexBuildMS = time.Since(start).Milliseconds()
		if last {
			s.semantic(ctx)
		}
		for j, clients := range searchLevels {
			if ctx.Err() != nil {
				return out
			}
			var during func(context.Context)
			if last && j == len(searchLevels)-1 {
				during = s.removeMidRun
			}
			rung.Levels = append(rung.Levels, s.level(ctx, clients, during))
		}
		start = time.Now()
		if err := s.fill(ctx, cfg.catchUp()); err != nil {
			s.fail("fill_failed")
			return out
		}
		if s.awaitIndexed(ctx, false) != nil {
			return out
		}
		rung.CatchUpMS = time.Since(start).Milliseconds()
		rung.IndexSurplus = s.surplus
		s.result.Rungs = append(s.result.Rungs, rung)
	}
	s.closeSemantic()
	s.finish(ctx)
	return out
}

func (s *searchRun) finish(ctx context.Context) {
	a := &s.result.Access
	a.Queries, a.ResultsChecked, a.Denied = s.tally.queries.Load(), s.tally.checked.Load(), s.tally.denied.Load()
	a.Controls, a.ControlsFailed, a.Violations = s.tally.controls.Load(), s.tally.controlsFailed.Load(), s.tally.violations.Load()
	a.FailedQueries, a.HybridReplies = s.tally.failed.Load(), s.tally.hybrid.Load()
	rem := s.result.Removal
	hybrid := s.hybrid.Load()
	semanticMeasured := s.result.Semantic != nil && s.result.Semantic.Status == "measured"
	switch {
	case ctx.Err() != nil:
	case a.Violations > 0:
		s.fail("leak")
	case a.ControlsFailed > 0:
		s.fail("control_failed")
	case a.FailedQueries*100 > a.Queries*searchErrorPercent:
		s.fail("search_errors")
	case semanticMeasured && a.HybridReplies == 0:
		s.fail("semantic_inert")
	case a.ResultsChecked == 0 || a.Denied == 0 || a.Controls == 0:
		s.fail("inert")
	case !rem.Ran:
		s.fail("removal_not_run")
	case rem.CheckErrors > 0:
		s.fail("removal_check_failed")
	case rem.BeforeHits == 0 || rem.FollowUpBefore == 0 || (hybrid && (rem.PendingBefore == 0 || rem.HybridAfter == 0)):
		s.fail("removal_control_failed")
	case rem.Leaks > 0 || (rem.ScopedStatus != http.StatusForbidden && rem.ScopedStatus != http.StatusNotFound):
		s.fail("removal_leak")
	}
}
