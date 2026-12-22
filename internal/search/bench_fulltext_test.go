package search

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/knowledge"
)

const largeEnv = "TASKTO_BENCH_LARGE"

type rung struct {
	name  string
	n     int
	large bool
}

var ladder = []rung{{"1k", 1_000, false}, {"10k", 10_000, false}, {"100k", 100_000, false}, {"1M", 1_000_000, true}}

var buildLadder = []rung{{"100", 100, false}, {"1k", 1_000, false}, {"10k", 10_000, true}}

func (r rung) skipped(b *testing.B, unit string) bool {
	if r.large && os.Getenv(largeEnv) != "1" {
		fmt.Printf("skipped %s/%s=%s: set %s=1 to run it\n", b.Name(), unit, r.name, largeEnv)
		return true
	}
	return false
}

const (
	benchVocabulary  = 5000
	benchRound       = 256
	benchWriterEvery = 5 * time.Millisecond
)

var benchBaseFiles = 1000

func benchWord(i int) string { return "term" + strconv.Itoa(i) + "x" }

type passageSource struct{ r *rand.Rand }

func newPassageSource(seed uint64) *passageSource {
	return &passageSource{r: rand.New(rand.NewPCG(seed, 7))}
}

func (p *passageSource) text(words int) string {
	out := make([]string, words)
	for i := range out {
		out[i] = benchWord(int(float64(benchVocabulary) * math.Pow(p.r.Float64(), 3)))
	}
	return strings.Join(out, " ")
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p * float64(len(sorted)) / 100))
	return sorted[min(max(rank, 1), len(sorted))-1]
}

func inserter(ctx context.Context, tx *sql.Tx, spaceID int64, prefix string, src *passageSource) (func(i int) error, error) {
	docs, err := tx.PrepareContext(ctx, `INSERT INTO search_docs (space_id, path, version, markdown, title, text_format)
		VALUES (?, ?, ?, 1, ?, ?) RETURNING id`)
	if err != nil {
		return nil, err
	}
	fts, err := tx.PrepareContext(ctx, `INSERT INTO search_fts (rowid, path, title, body) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return nil, err
	}
	return func(i int) error {
		path := prefix + "/" + strconv.Itoa(i) + ".md"
		title := src.text(3)
		var id int64
		if err := docs.QueryRowContext(ctx, spaceID, path, "v"+strconv.Itoa(i), title, textFormat).Scan(&id); err != nil {
			return err
		}
		_, err := fts.ExecContext(ctx, id, path, title, src.text(30))
		return err
	}, nil
}

func seedPassages(b *testing.B, sqlDB *sql.DB, spaceID int64, n int) {
	b.Helper()
	ctx := b.Context()
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO search_spaces (space_id, commit_id) VALUES (?, 'bench')
		ON CONFLICT (space_id) DO NOTHING`, spaceID); err != nil {
		b.Fatal(err)
	}
	insert, err := inserter(ctx, tx, spaceID, "bench", newPassageSource(1))
	if err != nil {
		b.Fatal(err)
	}
	for i := range n {
		if err := insert(i); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
}

func benchQueries(n int) []string {
	out := make([]string, n)
	for i := range out {
		first := 10 + (i*37)%2500
		out[i] = benchWord(first)
		if i%2 == 1 {
			out[i] += " " + benchWord(10+(i*91+13)%2500)
		}
	}
	return out
}

func warmConns(b *testing.B, sqlDB *sql.DB, size int) {
	b.Helper()
	sqlDB.SetMaxIdleConns(size)
	conns := make([]*sql.Conn, 0, size)
	for range size {
		var conn *sql.Conn
		var err error
		dbtest.Apart(func() { conn, err = sqlDB.Conn(b.Context()) })
		if err != nil {
			b.Fatal(err)
		}
		conns = append(conns, conn)
	}
	for _, conn := range conns {
		if err := conn.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

func runQueries(b *testing.B, conc, total int, fn func(i int) error) []time.Duration {
	b.Helper()
	var next atomic.Int64
	lat := make([][]time.Duration, conc)
	errs := make(chan error, conc)
	var wg sync.WaitGroup
	for g := range conc {
		wg.Go(func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= total {
					return
				}
				began := time.Now()
				if err := fn(i); err != nil {
					errs <- err
					return
				}
				lat[g] = append(lat[g], time.Since(began))
			}
		})
	}
	wg.Wait()
	close(errs)
	if err := <-errs; err != nil {
		b.Fatal(err)
	}
	return slices.Concat(lat...)
}

var (
	writerRuns  atomic.Int64
	benchLeaves atomic.Int64
)

type background struct {
	err  atomic.Pointer[error]
	stop func()
}

func startWriter(b *testing.B, x *Index, spaceID int64, first int) *background {
	b.Helper()
	ctx, cancel := context.WithCancel(b.Context())
	bg := &background{}
	run := writerRuns.Add(1)
	var wg sync.WaitGroup
	wg.Go(func() {
		src := newPassageSource(2)
		tick := time.NewTicker(benchWriterEvery)
		defer tick.Stop()
		for i := first; ; i++ {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			err := x.write(ctx, func(tx *sql.Tx) error {
				insert, err := inserter(ctx, tx, spaceID, "live"+strconv.FormatInt(run, 10), src)
				if err != nil {
					return err
				}
				return insert(i)
			})
			if err != nil {
				if ctx.Err() == nil {
					bg.err.Store(&err)
				}
				return
			}
		}
	})
	bg.stop = func() {
		cancel()
		wg.Wait()
	}
	b.Cleanup(bg.stop)
	return bg
}

func reportLatencies(b *testing.B, lat []time.Duration, label string) {
	b.Helper()
	slices.Sort(lat)
	b.ReportMetric(float64(len(lat))/b.Elapsed().Seconds(), label+"/s")
	for _, p := range []float64{50, 95, 99} {
		b.ReportMetric(float64(percentile(lat, p).Microseconds())/1000, fmt.Sprintf("p%g-ms", p))
	}
}

func BenchmarkFullText(b *testing.B) {
	for _, r := range ladder {
		if r.skipped(b, "passages") {
			continue
		}
		b.Run("passages="+r.name, func(b *testing.B) {
			w := newWorld(b)
			idx := w.e.idx
			queries := benchQueries(benchRound)
			for _, conc := range []int{1, 8, 32} {
				b.Run(fmt.Sprintf("concurrency=%d", conc), func(b *testing.B) {
					sp := w.createShared(fmt.Sprintf("Corpus %d", conc))
					seedPassages(b, w.e.db, sp.ID, r.n)
					in := spacesJSON(b, sp)
					search := func(i int) error {
						_, err := idx.fullText(b.Context(), in, matchExpr(queries[i%len(queries)]), 20, 0, true)
						return err
					}
					found, err := idx.fullText(b.Context(), in, matchExpr(queries[0]), 20, 0, true)
					if err != nil || len(found) == 0 {
						b.Fatalf("the first query found %d passages: %v", len(found), err)
					}
					warmConns(b, idx.db, conc+1)
					bg := startWriter(b, idx, sp.ID, r.n)
					runQueries(b, conc, 4*conc, search)
					var lat []time.Duration
					for b.Loop() {
						lat = append(lat, runQueries(b, conc, benchRound, search)...)
					}
					bg.stop()
					if err := bg.err.Load(); err != nil {
						b.Fatal(*err)
					}
					reportLatencies(b, lat, "queries")
					benchLeaves.Add(1)
				})
			}
		})
	}
}

func putFiles(b *testing.B, w *world, sp access.Space, prefix string, from, n int, src *passageSource) {
	b.Helper()
	const batch = 250
	for start := from; start < from+n; start += batch {
		ops := make([]knowledge.Op, 0, batch)
		for i := start; i < min(start+batch, from+n); i++ {
			body := "# Note " + strconv.Itoa(i) + "\n\n" + src.text(60) + "\n"
			ops = append(ops, knowledge.Op{Kind: knowledge.OpPut, Path: fmt.Sprintf("%s/%d.md", prefix, i), Content: strings.NewReader(body)})
		}
		if _, err := w.e.kb.Apply(b.Context(), sp, ops, by, "bench"); err != nil {
			b.Fatal(err)
		}
	}
}

func forgetIndex(b *testing.B, sqlDB *sql.DB, spaceID int64) {
	b.Helper()
	for _, stmt := range []string{`DELETE FROM search_spaces WHERE space_id = ?`, `DELETE FROM search_docs WHERE space_id = ?`} {
		if _, err := sqlDB.ExecContext(b.Context(), stmt, spaceID); err != nil {
			b.Fatal(err)
		}
	}
}

func indexedDocs(b *testing.B, sqlDB *sql.DB, spaceID int64) int {
	b.Helper()
	var n int
	if err := sqlDB.QueryRowContext(b.Context(), `SELECT count(*) FROM search_docs WHERE space_id = ?`, spaceID).Scan(&n); err != nil {
		b.Fatal(err)
	}
	return n
}

func BenchmarkIndexBuild(b *testing.B) {
	for _, r := range buildLadder {
		if r.skipped(b, "files") {
			continue
		}
		b.Run("files="+r.name, func(b *testing.B) {
			w := newWorld(b)
			sp := w.team
			putFiles(b, w, sp, "build", 0, r.n, newPassageSource(3))
			for b.Loop() {
				b.StopTimer()
				forgetIndex(b, w.e.db, sp.ID)
				b.StartTimer()
				if _, err := w.e.idx.Sync(b.Context(), sp); err != nil {
					b.Fatal(err)
				}
			}
			if got := indexedDocs(b, w.e.db, sp.ID); got != r.n {
				b.Fatalf("%d documents are indexed, want %d", got, r.n)
			}
			b.ReportMetric(float64(r.n*b.N)/b.Elapsed().Seconds(), "docs/s")
			benchLeaves.Add(1)
		})
	}
}

func BenchmarkCatchUp(b *testing.B) {
	for _, commits := range []int{10, 100} {
		b.Run(fmt.Sprintf("commits=%d", commits), func(b *testing.B) {
			w := newWorld(b)
			sp := w.team
			src := newPassageSource(4)
			putFiles(b, w, sp, "base", 0, benchBaseFiles, src)
			if _, err := w.e.idx.Sync(b.Context(), sp); err != nil {
				b.Fatal(err)
			}
			round := 0
			for b.Loop() {
				b.StopTimer()
				for i := range commits {
					body := []byte("# Late " + strconv.Itoa(i) + "\n\n" + src.text(60) + "\n")
					if _, err := w.e.kb.Put(b.Context(), sp, fmt.Sprintf("late/%d-%d.md", round, i), body, "", by, "bench"); err != nil {
						b.Fatal(err)
					}
				}
				round++
				b.StartTimer()
				if _, err := w.e.idx.Sync(b.Context(), sp); err != nil {
					b.Fatal(err)
				}
			}
			if got, want := indexedDocs(b, w.e.db, sp.ID), benchBaseFiles+commits*b.N; got != want {
				b.Fatalf("%d documents are indexed, want %d", got, want)
			}
			b.ReportMetric(float64(commits*b.N)/b.Elapsed().Seconds(), "commits/s")
			benchLeaves.Add(1)
		})
	}
}
