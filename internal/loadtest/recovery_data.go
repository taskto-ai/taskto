package loadtest

import (
	"context"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type bulkTask struct {
	kind string
	size int
	n    uint64
}

var bulkShares = []struct {
	kind     string
	share    float64
	min, max int
}{
	{"large", 0.70, 4 << 20, 4 << 20},
	{"document", 0.25, 64 << 10, 512 << 10},
	{"card", 0.05, 8 << 10, 8 << 10},
}

func planBulk(target int64, seed uint64) []bulkTask {
	r := rand.New(rand.NewPCG(seed, 7))
	var (
		tasks []bulkTask
		n     uint64
	)
	for _, s := range bulkShares {
		left := int64(float64(target) * s.share)
		for left > 0 {
			size := int(min(int64(s.min+r.IntN(s.max-s.min+1)), left))
			tasks = append(tasks, bulkTask{s.kind, size, n})
			n++
			left -= int64(size)
		}
	}
	return tasks
}

func (w *World) FillBulk(ctx context.Context, target int64, seed uint64) (BulkCounts, error) {
	tasks := planBulk(target, seed)
	var (
		large, docs, cards, bytes atomic.Int64
		board                     created
	)
	counts := func() BulkCounts {
		return BulkCounts{Spaces: len(w.Spaces), LargeFiles: int(large.Load()), Documents: int(docs.Load()), Cards: int(cards.Load()), Bytes: bytes.Load()}
	}
	for _, t := range tasks {
		if t.kind == "card" {
			if reply := w.Admin.Do(ctx, "POST", w.path("/spaces/", w.Spaces[0], "/boards"), map[string]string{"name": syntheticName("Bulk")}, &board); !reply.OK() {
				return counts(), reply.Err("board")
			}
			break
		}
	}
	err := each(ctx, len(tasks), 4, func(i int) error {
		t := tasks[i]
		r := rand.New(rand.NewPCG(seed, t.n+100))
		space := w.Spaces[i%len(w.Spaces)]
		var reply Reply
		switch t.kind {
		case "large":
			var key [32]byte
			binary.LittleEndian.PutUint64(key[:], seed^t.n)
			content := make([]byte, t.size)
			_, _ = rand.NewChaCha8(key).Read(content)
			reply = w.putFile(ctx, w.Admin, space, fmt.Sprintf("bulk/large-%d.zip", t.n), content)
			large.Add(1)
		case "document":
			reply = w.putDoc(ctx, w.Admin, space, fmt.Sprintf("bulk/doc-%d.md", t.n), Text(r, t.size))
			docs.Add(1)
		default:
			reply = w.Admin.Do(ctx, "POST", w.path("/spaces/", w.Spaces[0], "/boards/", board.ID, "/cards"),
				map[string]string{"title": syntheticName(fmt.Sprintf("Card %d", t.n)), "body": Text(r, t.size)}, nil)
			cards.Add(1)
		}
		if !reply.OK() {
			return reply.Err(t.kind)
		}
		bytes.Add(int64(t.size))
		return nil
	})
	return counts(), err
}

type counterRun struct {
	space, board, card int64
	version            int
	docVersion         string
	acked              atomic.Int64
	times              []time.Time
	exit               string
	killed             atomic.Bool
}

const (
	counterPace     = 15 * time.Millisecond
	writerCancelled = "cancelled"
	writerKilled    = "server_killed"
)

var counterReplyCodes = map[string]bool{
	"doc_exists": true, "doc_changed": true, "doc_deleted": true, "doc_path_taken": true, "card_changed": true,
	"network": true, "timeout": true, "decode": true, "request": true, "canceled": true,
}

var httpStatusCode = regexp.MustCompile(`^http_[1-5][0-9][0-9]$`)

func counterReplyCode(reply Reply) string {
	if counterReplyCodes[reply.Code] || httpStatusCode.MatchString(reply.Code) {
		return reply.Code
	}
	return "other"
}

const counterPath = "rpo/counter.md"

func (w *World) startCounter(ctx context.Context, space int64) (*counterRun, error) {
	c := &counterRun{space: space}
	var board created
	if reply := w.Admin.Do(ctx, "POST", w.path("/spaces/", space, "/boards"), map[string]string{"name": syntheticName("Counter")}, &board); !reply.OK() {
		return nil, reply.Err("board")
	}
	var card struct {
		ID      int64 `json:"id"`
		Version int   `json:"version"`
	}
	if reply := w.Admin.Do(ctx, "POST", w.path("/spaces/", space, "/boards/", board.ID, "/cards"), map[string]string{"title": syntheticName("Counter"), "body": "0"}, &card); !reply.OK() {
		return nil, reply.Err("card")
	}
	c.board, c.card, c.version = board.ID, card.ID, card.Version
	return c, nil
}

func (c *counterRun) failed(ctx context.Context, what string, reply Reply) string {
	switch {
	case ctx.Err() != nil:
		return writerCancelled
	case reply.Status == 0 && c.killed.Load():
		return writerKilled
	}
	return what + "_write_failed_" + counterReplyCode(reply)
}

func (w *World) writeCounter(ctx context.Context, c *counterRun) string {
	for n := 1; ; n++ {
		var doc struct {
			Doc struct {
				Version string `json:"version"`
			} `json:"doc"`
		}
		body := map[string]string{"content": strconv.Itoa(n), "base_version": c.docVersion}
		if reply := w.Admin.Do(ctx, "PUT", w.path("/spaces/", c.space, "/docs/", counterPath), body, &doc); !reply.OK() {
			return c.failed(ctx, "document", reply)
		}
		c.docVersion = doc.Doc.Version
		var card struct {
			Version int `json:"version"`
		}
		path := w.path("/spaces/", c.space, "/boards/", c.board, "/cards/", c.card)
		if reply := w.Admin.Do(ctx, "PATCH", path, map[string]any{"version": c.version, "body": strconv.Itoa(n)}, &card); !reply.OK() {
			return c.failed(ctx, "card", reply)
		}
		c.version = card.Version
		c.times = append(c.times, time.Now())
		c.acked.Add(1)
		if sleepCtx(ctx, counterPace) != nil {
			return writerCancelled
		}
	}
}

func (w *World) readCounters(ctx context.Context, client *Client, workspace int64, c *counterRun) (database, git int, err error) {
	base := fmt.Sprintf("/api/workspaces/%d/spaces/%d", workspace, c.space)
	var card struct {
		Body string `json:"body"`
	}
	if reply := client.Do(ctx, "GET", fmt.Sprintf("%s/boards/%d/cards/%d", base, c.board, c.card), nil, &card); !reply.OK() {
		return 0, -1, reply.Err("counter card")
	}
	if database, err = strconv.Atoi(strings.TrimSpace(card.Body)); err != nil {
		return 0, -1, err
	}
	var doc struct {
		Content string `json:"content"`
	}
	if reply := client.Do(ctx, "GET", base+"/docs/"+counterPath, nil, &doc); !reply.OK() {
		return database, -1, nil
	}
	if git, err = strconv.Atoi(strings.TrimSpace(doc.Content)); err != nil {
		git = -1
	}
	return database, git, nil
}

func (r *recoveryRun) rpoAndRTO(ctx context.Context, w *World, srv *Server, removal *RemovalReplay) (*RPOResult, *Recovery, error) {
	gone, err := w.addUser(ctx, "removed after the backup")
	if err != nil {
		return nil, nil, err
	}
	c, err := w.startCounter(ctx, w.Spaces[0])
	if err != nil {
		return nil, nil, err
	}
	writerCtx, stopWriter := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); c.exit = w.writeCounter(writerCtx, c) }()
	defer func() { stopWriter(); <-done }()
	if err := sleepCtx(ctx, time.Second); err != nil {
		return nil, nil, err
	}
	rpo := &RPOResult{}
	var backupStart time.Time
	st, tries, err := r.backupRetrying(ctx, srv.DataDir(), func() { rpo.AckedBeforeBackup, backupStart = int(c.acked.Load()), time.Now() })
	rpo.BackupAttempts = tries.Count
	if err != nil {
		return rpo, nil, err
	}
	backupEnd := time.Now()
	if reply := w.Admin.Do(ctx, "DELETE", w.path("/members/", gone.ID), nil, nil); !reply.OK() {
		return rpo, nil, reply.Err("remove a member after the backup")
	}
	if err := sleepCtx(ctx, r.cfg.RPOTail); err != nil {
		return rpo, nil, err
	}
	c.killed.Store(true)
	srv.Kill()
	killed := time.Now()
	stopWriter()
	<-done
	rpo.AckedAtKill, rpo.WriterExit = len(c.times), c.exit
	rpo.BackupStartToKillMS, rpo.BackupEndToKillMS = ms(killed.Sub(backupStart)), ms(killed.Sub(backupEnd))
	rto, err := r.recoverFrom(ctx, "f4", st.LastSnapshot, killed, false, func(ctx context.Context, client *Client, workspace int64) (err error) {
		rpo.Restored, rpo.GitRestored, err = w.readCounters(ctx, client, workspace, c)
		if err != nil {
			return err
		}
		removal.StayedRemoved, err = notAMember(ctx, client, workspace, gone.ID)
		return err
	})
	if err != nil {
		return rpo, &rto, err
	}
	rpo.LostWrites = max(rpo.AckedAtKill-rpo.Restored, 0)
	if rpo.Restored > 0 && rpo.Restored <= rpo.AckedAtKill {
		rpo.LossMS = ms(killed.Sub(c.times[rpo.Restored-1]))
	}
	rpo.WithinBound = rpo.Restored >= rpo.AckedBeforeBackup
	return rpo, &rto, nil
}

func (p RPOResult) writerAdvanced() bool {
	return p.AckedBeforeBackup > 0 && p.AckedAtKill > p.AckedBeforeBackup
}

func rpoVerdicts(p *RPOResult) (failures, findings []string) {
	if p == nil {
		return nil, nil
	}
	if !p.writerAdvanced() {
		failures = append(failures, "f3_writer_stopped")
	}
	if !p.WithinBound {
		failures = append(failures, "f3_loss_beyond_last_backup")
	}
	if p.GitRestored < p.AckedBeforeBackup {
		findings = append(findings, "f3_document_counter_behind")
	}
	return failures, findings
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func notAMember(ctx context.Context, client *Client, workspace, user int64) (bool, error) {
	var list struct {
		Members []struct {
			ID int64 `json:"id"`
		} `json:"members"`
	}
	if reply := client.Do(ctx, "GET", fmt.Sprintf("/api/workspaces/%d/members", workspace), nil, &list); !reply.OK() {
		return false, reply.Err("members")
	}
	for _, m := range list.Members {
		if m.ID == user {
			return false, nil
		}
	}
	return true, nil
}
