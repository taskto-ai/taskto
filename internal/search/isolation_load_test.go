package search

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/knowledge"
)

const (
	isolationSpaces   = 100
	isolationReadable = 10
	isolationDocs     = 3
	isolationRounds   = 2
	isolationWrites   = 3
)

type crowd struct {
	w        *world
	reader   *user
	stranger *user
	spaces   []access.Space
	readable map[int64]bool
}

func (c *crowd) put(sp access.Space, prefix string, first int) error {
	ops := make([]knowledge.Op, isolationDocs)
	for i := range ops {
		ops[i] = knowledge.Op{
			Kind:    knowledge.OpPut,
			Path:    fmt.Sprintf("%s/%d.md", prefix, first+i),
			Content: strings.NewReader(fmt.Sprintf("# Ledger %d\n\nthe ledger of space %d\n", first+i, sp.ID)),
		}
	}
	if _, err := c.w.e.kb.Apply(ctx, sp, ops, by, "crowd"); err != nil {
		return err
	}
	_, err := c.w.e.idx.Sync(ctx, sp)
	return err
}

func newCrowd(t *testing.T) *crowd {
	t.Helper()
	w := newWorld(t)
	c := &crowd{w: w, reader: w.join("Reader"), stranger: w.join("Outsider"), readable: map[int64]bool{}}
	for i := range isolationSpaces {
		sp := w.createShared(fmt.Sprintf("Crowd %d", i))
		c.spaces = append(c.spaces, sp)
		if i%(isolationSpaces/isolationReadable) == 3 {
			w.addMember(sp, c.reader, access.RoleViewer)
			c.readable[sp.ID] = true
		}
		if err := c.put(sp, "ledger", 0); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.readable) != isolationReadable {
		t.Fatalf("the reader reads %d spaces, want %d", len(c.readable), isolationReadable)
	}
	return c
}

func (c *crowd) search(u *user) (Results, error) {
	spaces, err := c.w.e.spaces.Readable(ctx, u.id, c.w.ws)
	if err != nil {
		return Results{}, err
	}
	return c.w.e.idx.Search(ctx, c.w.e.spaces, u.id, c.w.ws, spaces, Query{Text: "ledger", Limit: MaxLimit, FullTextOnly: true})
}

func (c *crowd) check(res Results, allowed map[int64]bool, wantAtLeast int) error {
	if len(res.Results) < wantAtLeast {
		return fmt.Errorf("%d results, want at least %d", len(res.Results), wantAtLeast)
	}
	for _, r := range res.Results {
		if !allowed[r.SpaceID] {
			return fmt.Errorf("a result from space %d, which the caller does not read: %s", r.SpaceID, r.Path)
		}
	}
	return nil
}

func TestEverySearchResultIsFromASpaceTheCallerReadsAtEveryConcurrency(t *testing.T) {
	c := newCrowd(t)
	t.Run("a scope entry of any generation names only its own space", c.checkScopeEntriesOfAnyGeneration)
	for _, conc := range []int{1, 8, 32} {
		t.Run(fmt.Sprintf("concurrency=%d", conc), func(t *testing.T) {
			var stop atomic.Bool
			var written atomic.Int64
			var writes sync.WaitGroup
			errs := make(chan error, 2*conc+1)
			writes.Go(func() {
				for i := 0; !stop.Load(); i++ {
					sp := c.spaces[i%len(c.spaces)]
					if c.readable[sp.ID] {
						continue
					}
					if err := c.put(sp, fmt.Sprintf("late%d", conc), i*isolationDocs); err != nil {
						errs <- err
						stop.Store(true)
						return
					}
					written.Add(1)
				}
			})
			for written.Load() == 0 && !stop.Load() {
				time.Sleep(time.Millisecond)
			}
			var wg sync.WaitGroup
			for range conc {
				wg.Go(func() {
					for round := 0; (round < isolationRounds || written.Load() < isolationWrites) && !stop.Load(); round++ {
						res, err := c.search(c.reader)
						if err == nil {
							err = c.check(res, c.readable, isolationReadable*isolationDocs)
						}
						if err == nil {
							var none Results
							if none, err = c.search(c.stranger); err == nil {
								err = c.check(none, nil, 0)
							}
						}
						if err != nil {
							errs <- err
							return
						}
					}
				})
			}
			wg.Wait()
			stop.Store(true)
			writes.Wait()
			close(errs)
			for err := range errs {
				t.Error(err)
			}
			if got := written.Load(); got < isolationWrites {
				t.Errorf("the writer committed %d times while the searches ran, want at least %d", got, isolationWrites)
			}
		})
	}
}

func TestASpaceLostWhileTheCrowdSearchesReleasesNoneOfItsResults(t *testing.T) {
	c := newCrowd(t)
	var lost access.Space
	for _, sp := range c.spaces {
		if c.readable[sp.ID] {
			lost = sp
			break
		}
	}
	var once sync.Once
	c.w.e.idx.beforeRelease = func() {
		once.Do(func() {
			c.w.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, lost.ID, c.reader.id)
		})
	}
	res, err := c.search(c.reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.check(res, c.readable, 0); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(res.Results, func(r Result) bool { return r.SpaceID == lost.ID }) {
		t.Fatalf("results of space %d, which the caller lost while the search ran", lost.ID)
	}
	if len(res.Results) != (isolationReadable-1)*isolationDocs {
		t.Fatalf("%d results, want those of the %d spaces still read", len(res.Results), isolationReadable-1)
	}
	delete(c.readable, lost.ID)
	again, err := c.search(c.reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.check(again, c.readable, (isolationReadable-1)*isolationDocs); err != nil {
		t.Fatal(err)
	}
}

func (c *crowd) checkScopeEntriesOfAnyGeneration(t *testing.T) {
	t.Helper()
	entries := []scopeEntry{}
	for _, sp := range c.spaces {
		if c.readable[sp.ID] {
			entries = append(entries, scopeEntry{ID: sp.ID, Workspace: sp.WorkspaceID})
		}
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	found, err := c.w.e.idx.fullText(ctx, string(raw), matchExpr("ledger"), MaxLimit, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for _, h := range found {
		if !c.readable[h.space] {
			t.Fatalf("a hit in space %d, which no scope entry names", h.space)
		}
		seen[h.space] = true
	}
	if len(seen) != isolationReadable || len(found) != isolationReadable*isolationDocs {
		t.Fatalf("%d hits in %d spaces, want %d in %d", len(found), len(seen), isolationReadable*isolationDocs, isolationReadable)
	}
}
