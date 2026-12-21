package conversations

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

const (
	benchOwners    = 10
	benchAppends   = 512
	benchTextBytes = 400
)

var benchLeaves atomic.Int64

var (
	benchSizes    = []int{1_000, 10_000}
	benchMessages = []int{100, 1_000, 10_000}
)

type benchRuntime struct {
	Runtime
	messages []agentrt.Message
}

func (r *benchRuntime) Messages(context.Context, int64) ([]agentrt.Message, error) {
	return r.messages, nil
}

func benchPercentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p * float64(len(sorted)) / 100))
	return sorted[min(max(rank, 1), len(sorted))-1]
}

func benchService(b *testing.B, conversations int, rt Runtime) (*Service, *sql.DB) {
	b.Helper()
	ctx := b.Context()
	sqlDB, err := db.Open(ctx, filepath.Join(b.TempDir(), db.FileName))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		b.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO workspaces (name) VALUES ('Bench')`); err != nil {
		b.Fatal(err)
	}
	for i := 1; i <= benchOwners; i++ {
		if _, err := sqlDB.ExecContext(ctx, `INSERT INTO users (email, name, password_hash) VALUES (?, 'bench', 'x')`, fmt.Sprintf("bench%d@example.com", i)); err != nil {
			b.Fatal(err)
		}
		if _, err := sqlDB.ExecContext(ctx, `INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, ?, 'member')`, i); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := sqlDB.ExecContext(ctx, `
		WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM c WHERE i < ?)
		INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title, usage_mark, has_messages, updated_at)
		SELECT i, 1, 1 + (i % ?), 1000000 + i, 'Conversation ' || i, 0, 1,
			strftime('%Y-%m-%dT%H:%M:%fZ', '2026-01-01', '+' || i || ' seconds')
		FROM c`, conversations, benchOwners); err != nil {
		b.Fatal(err)
	}
	var agent Agent
	if rt != nil {
		agent = func(context.Context) (Runtime, error) { return rt, nil }
	}
	s := New(sqlDB, agent)
	b.Cleanup(func() { _ = s.Close(context.Background()) })
	return s, sqlDB
}

func BenchmarkList(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprintf("conversations=%d", n), func(b *testing.B) {
			s, _ := benchService(b, n, nil)
			const user = 1
			own, err := s.list(b.Context(), 1, user, false, false)
			if err != nil || len(own) != n/benchOwners {
				b.Fatalf("the owner lists %d conversations, want %d: %v", len(own), n/benchOwners, err)
			}
			b.Run("own", func(b *testing.B) {
				for b.Loop() {
					if _, err := s.list(b.Context(), 1, user, false, false); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(len(own)), "rows")
				benchLeaves.Add(1)
			})
			b.Run("reach", func(b *testing.B) {
				id := own[len(own)/2].ID
				for b.Loop() {
					if _, err := s.reach(b.Context(), 1, user, id); err != nil {
						b.Fatal(err)
					}
				}
				benchLeaves.Add(1)
			})
		})
	}
}

func BenchmarkAppend(b *testing.B) {
	for _, n := range benchSizes {
		for _, writers := range []int{1, 8} {
			b.Run(fmt.Sprintf("conversations=%d/writers=%d", n, writers), func(b *testing.B) {
				s, sqlDB := benchService(b, n, nil)
				sqlDB.SetMaxIdleConns(writers)
				var next atomic.Int64
				round := func() []time.Duration {
					lat := make([][]time.Duration, writers)
					var wg sync.WaitGroup
					for g := range writers {
						wg.Go(func() {
							for range benchAppends / writers {
								id := next.Add(1)%int64(n) + 1
								began := time.Now()
								if err := s.touch(b.Context(), id, 1000000+id, true); err != nil {
									b.Error(err)
									return
								}
								lat[g] = append(lat[g], time.Since(began))
							}
						})
					}
					wg.Wait()
					return slices.Concat(lat...)
				}
				round()
				var all []time.Duration
				for b.Loop() {
					all = append(all, round()...)
				}
				slices.Sort(all)
				b.ReportMetric(float64(len(all))/b.Elapsed().Seconds(), "appends/s")
				b.ReportMetric(float64(benchPercentile(all, 50).Microseconds())/1000, "p50-ms")
				b.ReportMetric(float64(benchPercentile(all, 99).Microseconds())/1000, "p99-ms")
				if !b.Failed() {
					benchLeaves.Add(1)
				}
			})
		}
	}
}

func BenchmarkTranscript(b *testing.B) {
	for _, n := range benchMessages {
		b.Run(fmt.Sprintf("messages=%d", n), func(b *testing.B) {
			msgs := make([]agentrt.Message, n)
			for i := range msgs {
				role := "user"
				if i%2 == 1 {
					role = "assistant"
				}
				msgs[i] = agentrt.Message{Role: role, Text: strings.Repeat("word ", benchTextBytes/5)}
			}
			s, _ := benchService(b, 1, &benchRuntime{messages: msgs})
			var size int
			for b.Loop() {
				text, err := s.Transcript(b.Context(), 1000001)
				if err != nil {
					b.Fatal(err)
				}
				size = len(text)
			}
			b.ReportMetric(float64(size)/1024, "transcript-KiB")
			benchLeaves.Add(1)
		})
	}
}
