package loadtest

import (
	"context"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"sync"
	"time"
)

type LevelResult struct {
	Clients    int                `json:"clients"`
	DurationMS int64              `json:"duration_ms"`
	Ops        map[string]OpStats `json:"ops"`
}

type ScenarioResult struct {
	Name     string          `json:"name"`
	Levels   []LevelResult   `json:"levels"`
	Chat     *ChatResult     `json:"chat,omitempty"`
	Search   *SearchResult   `json:"search,omitempty"`
	Events   *EventsResult   `json:"events,omitempty"`
	Messages *MessagesResult `json:"messages,omitempty"`
	CLICaps  *CLICapsResult  `json:"cli_caps,omitempty"`
}

type readTarget struct {
	space int64
	path  string
}

type docAccess struct {
	reads  []readTarget
	writes []int64
}

func (w *World) docAccess() []docAccess {
	access := make([]docAccess, len(w.Users))
	for s, sp := range w.Plan.Spaces {
		for _, m := range sp.Members {
			for _, d := range sp.Docs {
				access[m.User].reads = append(access[m.User].reads, readTarget{w.Spaces[s], d.Path})
			}
			if m.Role == "editor" {
				access[m.User].writes = append(access[m.User].writes, w.Spaces[s])
			}
		}
	}
	return access
}

func RunDocuments(ctx context.Context, w *World, levels []int, duration time.Duration, writeRatio float64, seed uint64) ScenarioResult {
	access := w.docAccess()
	result := ScenarioResult{Name: "documents_mix"}
	for _, level := range levels {
		if ctx.Err() != nil {
			break
		}
		result.Levels = append(result.Levels, runDocumentLevel(ctx, w, access, level, duration, writeRatio, seed))
	}
	return result
}

func runDocumentLevel(ctx context.Context, w *World, access []docAccess, clients int, duration time.Duration, writeRatio float64, seed uint64) LevelResult {
	levelCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	var (
		mu  sync.Mutex
		all []Op
		wg  sync.WaitGroup
	)
	start := time.Now()
	for i := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ops := documentClient(levelCtx, w, w.Users[i%len(w.Users)], access[i%len(w.Users)], clients, i, writeRatio, seed)
			mu.Lock()
			all = append(all, ops...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	byKind := map[string][]Op{}
	for _, op := range all {
		byKind[op.Kind] = append(byKind[op.Kind], op)
	}
	level := LevelResult{Clients: clients, DurationMS: elapsed.Milliseconds(), Ops: map[string]OpStats{}}
	for kind, ops := range byKind {
		level.Ops[kind] = Summarize(ops, elapsed)
	}
	return level
}

func documentClient(ctx context.Context, w *World, user *Actor, acc docAccess, level, index int, writeRatio float64, seed uint64) []Op {
	stream := fnv.New64a()
	_, _ = fmt.Fprintf(stream, "%d/%d", level, index)
	r := rand.New(rand.NewPCG(seed, stream.Sum64()))
	var ops []Op
	for n := 0; ctx.Err() == nil; n++ {
		var reply Reply
		kind := "read"
		switch {
		case len(acc.writes) > 0 && (len(acc.reads) == 0 || r.Float64() < writeRatio):
			kind = "write"
			space := acc.writes[r.IntN(len(acc.writes))]
			path := fmt.Sprintf("load/l%d-c%d-%d.md", level, index, n)
			reply = w.putDoc(ctx, user.Client, space, path, Text(r, SampleSize(r)))
		case len(acc.reads) > 0:
			target := acc.reads[r.IntN(len(acc.reads))]
			reply = user.Client.Do(ctx, "GET", w.path("/spaces/", target.space, "/docs/", target.path), nil, nil)
		default:
			return ops
		}
		if ctx.Err() != nil && reply.Status == 0 {
			break
		}
		ops = append(ops, Op{Kind: kind, Elapsed: reply.Elapsed, Status: reply.Status, Code: reply.Code})
	}
	return ops
}
