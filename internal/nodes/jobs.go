package nodes

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodejobs"
	"taskto.ai/taskto/internal/schedule"
)

const (
	KindJobCheck schedule.Kind = "node.job-check"

	DefaultJobHours   = 12
	MaxJobHours       = nodejobs.MaxHours
	MaxUnfinishedJobs = 8
	MaxListedJobs     = 50

	jobCheckLive    = 30 * time.Second
	jobCheckAway    = time.Minute
	jobCheckWaiting = 10 * time.Minute
	jobStartGrace   = 10 * time.Minute
	jobLostGrace    = 15 * time.Minute
	jobWaitKeep     = 24 * time.Hour
	jobRowKeep      = 30 * 24 * time.Hour
	jobListBytes    = 48 << 10
	jobListCommand  = 400
	jobKeyPrefix    = "job:"
	jobSendPrefix   = "node-job:"
)

var (
	ErrJobInvalid     = errors.New("nodes: the job is not valid")
	ErrJobLimit       = errors.New("nodes: too many unfinished jobs")
	ErrJobUnavailable = errors.New("nodes: a job can't start for this conversation now")
	ErrJobNotFound    = errors.New("nodes: no such job")
)

type NodeJob struct {
	ID           int64   `json:"id"`
	Node         int64   `json:"node"`
	NodeName     string  `json:"node_name"`
	Workspace    int64   `json:"workspace"`
	Conversation int64   `json:"conversation"`
	Command      string  `json:"command"`
	State        string  `json:"state"`
	Exit         *int    `json:"exit"`
	CreatedAt    string  `json:"created_at"`
	DeadlineAt   string  `json:"deadline_at"`
	EndedAt      *string `json:"ended_at"`
	Truncated    bool    `json:"truncated"`
	Tail         string  `json:"tail"`
	Stopping     bool    `json:"stopping"`
	Waiting      bool    `json:"waiting"`
}

type NodeJobList struct {
	Jobs []NodeJob `json:"jobs" apitypes:"nonnull"`
}

type JobRequest struct {
	Workspace    int64
	Conversation int64
	Command      string
	Hours        int
	Wait         bool
	Approval     string
}

type jobRow struct {
	id, user, node, workspace, conversation, account, generation int64
	token, approval, command, state, wait, tail, nodeName        string
	exit                                                         sql.NullInt64
	created, deadline                                            int64
	ended                                                        sql.NullInt64
	stopAsked, truncated, sent                                   bool
	attempts                                                     int64
}

const jobSelect = `SELECT j.id, j.token, j.user_id, j.node_id, j.workspace_id, j.conversation_id, j.account_id, j.generation, j.approval,
	j.command, j.state, j.wait, j.exit_code, j.created_at, j.deadline_at, j.ended_at, j.stop_asked, j.truncated, j.tail, n.name, j.sent, j.wait_attempts
	FROM node_jobs j JOIN nodes n ON n.id = j.node_id `

type jobScanner interface{ Scan(dest ...any) error }

func scanJob(r jobScanner) (jobRow, error) {
	var j jobRow
	err := r.Scan(&j.id, &j.token, &j.user, &j.node, &j.workspace, &j.conversation, &j.account, &j.generation, &j.approval,
		&j.command, &j.state, &j.wait, &j.exit, &j.created, &j.deadline, &j.ended, &j.stopAsked, &j.truncated, &j.tail, &j.nodeName, &j.sent, &j.attempts)
	return j, err
}

func (j jobRow) unfinished() bool { return j.state == "starting" || j.state == "running" }

func (j jobRow) waiting() bool { return j.wait == "open" || j.wait == "sending" }

func (j jobRow) holds() waitRow {
	return waitRow{id: j.id, user: j.user, node: j.node, workspace: j.workspace, conversation: j.conversation, account: j.account, generation: j.generation}
}

func (j jobRow) view() NodeJob {
	out := NodeJob{ID: j.id, Node: j.node, NodeName: j.nodeName, Workspace: j.workspace, Conversation: j.conversation, Command: j.command,
		State: j.state, CreatedAt: stampOf(j.created), DeadlineAt: stampOf(j.deadline), Truncated: j.truncated, Tail: j.tail,
		Stopping: j.stopAsked && j.unfinished(), Waiting: j.waiting()}
	if j.exit.Valid {
		code := int(j.exit.Int64)
		out.Exit = &code
	}
	if j.ended.Valid {
		at := stampOf(j.ended.Int64)
		out.EndedAt = &at
	}
	return out
}

func jobByID(ctx context.Context, q rowQuerier, id int64) (jobRow, error) {
	return scanJob(q.QueryRowContext(ctx, jobSelect+`WHERE j.id = ?`, id))
}

func ownJob(ctx context.Context, q rowQuerier, user, conversation, id int64) (jobRow, error) {
	row, err := scanJob(q.QueryRowContext(ctx, jobSelect+`WHERE j.id = ? AND j.user_id = ? AND (?3 = 0 OR j.conversation_id = ?3)`, id, user, conversation))
	if errors.Is(err, sql.ErrNoRows) {
		return jobRow{}, ErrJobNotFound
	}
	return row, err
}

func (s *Service) Jobs(ctx context.Context, user, conversation int64) (NodeJobList, error) {
	rows, err := s.db.QueryContext(ctx, jobSelect+`WHERE j.user_id = ? AND (?2 = 0 OR j.conversation_id = ?2) ORDER BY j.id DESC LIMIT ?3`, user, conversation, MaxListedJobs)
	if err != nil {
		return NodeJobList{}, err
	}
	defer rows.Close()
	list := NodeJobList{Jobs: []NodeJob{}}
	size := len(`{"jobs":[]}`)
	for rows.Next() {
		row, err := scanJob(rows)
		if err != nil {
			return NodeJobList{}, err
		}
		job := row.view()
		job.Tail = ""
		job.Command = listedCommand(job.Command)
		raw, err := json.Marshal(job)
		if err != nil {
			return NodeJobList{}, err
		}
		if size += len(raw) + 1; size > jobListBytes {
			break
		}
		list.Jobs = append(list.Jobs, job)
	}
	return list, rows.Err()
}

func listedCommand(command string) string {
	if len(command) <= jobListCommand {
		return command
	}
	cut := jobListCommand
	for cut > 0 && !utf8.RuneStart(command[cut]) {
		cut--
	}
	return command[:cut] + "…"
}

func checkedCommand(command string, hours int) (int, error) {
	if hours == 0 {
		hours = DefaultJobHours
	}
	if strings.TrimSpace(command) == "" || len(command) > nodejobs.MaxCommand || !utf8.ValidString(command) || strings.ContainsRune(command, 0) || hours < 1 || hours > MaxJobHours {
		return 0, ErrJobInvalid
	}
	return hours, nil
}

func (s *Service) StartJob(ctx context.Context, user int64, req JobRequest) (NodeJob, error) {
	hours, err := checkedCommand(req.Command, req.Hours)
	if err != nil {
		return NodeJob{}, err
	}
	raw, err := random(16)
	if err != nil {
		return NodeJob{}, err
	}
	token := "j" + hex.EncodeToString(raw)
	var id int64
	err = s.write(ctx, func(tx *sql.Tx) error {
		if _, err := active(ctx, tx, user); err != nil {
			return err
		}
		if req.Approval != "" {
			var user2, conversation int64
			var command string
			err := tx.QueryRowContext(ctx, `SELECT id, user_id, conversation_id, command FROM node_jobs WHERE approval = ?`, req.Approval).Scan(&id, &user2, &conversation, &command)
			switch {
			case err == nil && user2 == user && conversation == req.Conversation && command == req.Command:
				return nil
			case err == nil:
				return ErrJobInvalid
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		}
		p, err := s.placementOf(ctx, tx, user, req.Workspace, req.Conversation)
		if errors.Is(err, ErrWaitUnavailable) || err == nil && !s.reg.Live(p.node) {
			return ErrJobUnavailable
		}
		if err != nil {
			return err
		}
		held := waitRow{user: user, node: p.node, workspace: req.Workspace, conversation: req.Conversation, account: p.account, generation: p.generation}
		if reason, err := s.waitHolds(ctx, tx, held); err != nil || reason != "" {
			if err == nil {
				err = ErrJobUnavailable
			}
			return err
		}
		var onNode, ofUser int
		if err := tx.QueryRowContext(ctx, `SELECT
			(SELECT count(*) FROM node_jobs WHERE node_id = ?1 AND state IN ('starting', 'running')),
			(SELECT count(*) FROM node_jobs WHERE user_id = ?2 AND state IN ('starting', 'running'))`, p.node, user).Scan(&onNode, &ofUser); err != nil {
			return err
		}
		if onNode >= nodejobs.MaxRunning || ofUser >= MaxUnfinishedJobs {
			return ErrJobLimit
		}
		now := s.now().UnixMilli()
		wait := "none"
		if req.Wait {
			wait = "open"
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO node_jobs(token, user_id, node_id, workspace_id, conversation_id, account_id, generation, approval, command, created_at, deadline_at, wait)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, token, user, p.node, req.Workspace, req.Conversation, p.account, p.generation, req.Approval, req.Command,
			now, now+int64(hours)*time.Hour.Milliseconds(), wait)
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{Workspace: req.Workspace, Actor: user, Action: audit.NodeJobStarted, TargetType: audit.TargetNode, Target: p.node}); err != nil {
			return err
		}
		return s.armJob(ctx, tx, jobRow{id: id, user: user, workspace: req.Workspace, state: "starting"}, jobCheckLive)
	})
	if err != nil {
		return NodeJob{}, err
	}
	return s.refreshJob(ctx, id)
}

type jobSync struct {
	info    *nodejobs.Info
	gone    bool
	refused bool
	stopped bool
}

func (s *Service) mayStart(ctx context.Context, claim *schedule.Job, row jobRow) (string, bool, error) {
	var identity string
	allowed := false
	s.at("job-start")
	err := s.write(ctx, func(tx *sql.Tx) error {
		if claim != nil {
			if err := s.sched.Claim(ctx, tx, *claim); err != nil {
				return err
			}
		}
		now, err := jobByID(ctx, tx, row.id)
		if err != nil {
			return err
		}
		if now.state != "starting" || now.stopAsked {
			return nil
		}
		reason := ""
		identity, err = active(ctx, tx, now.user)
		switch {
		case errors.Is(err, ErrRefused):
			reason = reasonAccount
		case err != nil:
			return err
		default:
			if reason, err = s.waitHolds(ctx, tx, now.holds()); err != nil {
				return err
			}
		}
		if reason != "" && now.sent {
			_, err = tx.ExecContext(ctx, `UPDATE node_jobs SET stop_asked = 1 WHERE id = ? AND state = 'starting'`, now.id)
			return err
		}
		if reason != "" {
			_, err = tx.ExecContext(ctx, `UPDATE node_jobs SET state = 'failed', ended_at = ?, exit_code = NULL WHERE id = ? AND state = 'starting'`, s.now().UnixMilli(), now.id)
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE node_jobs SET sent = 1 WHERE id = ?`, now.id); err != nil {
			return err
		}
		allowed = true
		return nil
	})
	return identity, allowed, err
}

func (s *Service) syncJob(ctx context.Context, row jobRow, claim *schedule.Job) (jobSync, error) {
	if !row.unfinished() || !s.reg.Live(row.node) {
		return jobSync{}, nil
	}
	var identity string
	if row.state == "starting" && !row.stopAsked {
		var allowed bool
		var err error
		if identity, allowed, err = s.mayStart(ctx, claim, row); err != nil {
			return jobSync{}, err
		}
		if !allowed {
			again, err := jobByID(ctx, s.db, row.id)
			if err != nil || !again.unfinished() || !again.stopAsked {
				return jobSync{}, err
			}
			row = again
			if err := s.db.QueryRowContext(ctx, `SELECT cli_identity FROM users WHERE id = ?`, row.user).Scan(&identity); err != nil {
				return jobSync{}, err
			}
		}
	} else if err := s.db.QueryRowContext(ctx, `SELECT cli_identity FROM users WHERE id = ?`, row.user).Scan(&identity); err != nil {
		return jobSync{}, err
	}
	remote, err := s.Remote(row.user, row.node)
	if errors.Is(err, ErrNotConnected) {
		return jobSync{}, nil
	}
	if err != nil {
		return jobSync{}, err
	}
	account := cliowner.Account{User: row.user, Identity: identity}
	var info nodejobs.Info
	switch {
	case row.stopAsked:
		info, err = remote.NodeJobStop(ctx, account, row.token)
	case row.state == "starting":
		info, err = remote.NodeJobStart(ctx, account, cliworker.NodeJobStart{User: row.user, Job: row.token, Conversation: row.conversation, Command: row.command, Deadline: row.deadline, Approved: row.approval != ""})
		if errors.Is(err, nodejobs.ErrExists) {
			info, err = remote.NodeJob(ctx, account, row.token, nodejobs.TailMax)
		}
	default:
		info, err = remote.NodeJob(ctx, account, row.token, nodejobs.TailMax)
	}
	if errors.Is(err, cliworker.ErrBadReply) {
		info, err = remote.NodeJob(ctx, account, row.token, 0)
		if errors.Is(err, cliworker.ErrBadReply) {
			return jobSync{}, fmt.Errorf("nodes: the computer's reply about a job was not accepted: %w", err)
		}
	}
	switch {
	case err == nil:
		return jobSync{info: &info}, nil
	case errors.Is(err, nodejobs.ErrNotFound) && row.stopAsked:
		return jobSync{}, nil
	case errors.Is(err, nodejobs.ErrNotFound):
		return jobSync{gone: true}, nil
	case errors.Is(err, nodejobs.ErrStopped):
		return jobSync{stopped: true}, nil
	case errors.Is(err, cliworker.ErrHeld), errors.Is(err, cliworker.ErrUnsafeAccount), errors.Is(err, cliworker.ErrAsksAlways), errors.Is(err, nodejobs.ErrLimit), errors.Is(err, nodejobs.ErrStart), errors.Is(err, nodejobs.ErrInvalid):
		return jobSync{refused: true}, nil
	}
	return jobSync{}, nil
}

func (s *Service) refreshJob(ctx context.Context, id int64) (NodeJob, error) {
	row, err := jobByID(ctx, s.db, id)
	if err != nil {
		return NodeJob{}, err
	}
	if row.unfinished() {
		sync, err := s.syncJob(ctx, row, nil)
		if err != nil {
			return NodeJob{}, err
		}
		if err := s.write(ctx, func(tx *sql.Tx) error {
			_, err := s.applyJob(ctx, tx, id, sync)
			return err
		}); err != nil {
			return NodeJob{}, err
		}
	}
	row, err = jobByID(ctx, s.db, id)
	return row.view(), err
}

func (s *Service) applyJob(ctx context.Context, tx *sql.Tx, id int64, sync jobSync) (jobRow, error) {
	row, err := jobByID(ctx, tx, id)
	if err != nil || !row.unfinished() {
		return row, err
	}
	now := s.now().UnixMilli()
	end := func(state string, ended int64, exit *int, truncated bool, tail string) error {
		var code sql.NullInt64
		if exit != nil && state == "exited" {
			code = sql.NullInt64{Int64: int64(*exit), Valid: true}
		}
		_, err := tx.ExecContext(ctx, `UPDATE node_jobs SET state = ?, ended_at = ?, exit_code = ?, truncated = ?, tail = ? WHERE id = ? AND state IN ('starting', 'running')`,
			state, ended, code, truncated, tail, id)
		return err
	}
	switch {
	case sync.info != nil:
		info := sync.info
		ended := info.Ended
		if ended <= 0 {
			ended = now
		}
		switch info.Status {
		case nodejobs.Running:
			_, err = tx.ExecContext(ctx, `UPDATE node_jobs SET state = 'running', truncated = ?, tail = ? WHERE id = ? AND state IN ('starting', 'running')`, info.Truncated, info.Tail, id)
		default:
			err = end(string(info.Status), ended, info.Exit, info.Truncated, info.Tail)
		}
	case sync.refused:
		err = end("failed", now, nil, false, "")
	case sync.stopped:
		err = end("stopped", now, nil, false, "")
	case sync.gone && row.state == "running":
		err = end("lost", now, nil, row.truncated, row.tail)
	case row.state == "starting" && now > row.created+jobStartGrace.Milliseconds():
		err = end("failed", now, nil, false, "")
	case row.state == "running" && now > row.deadline+jobLostGrace.Milliseconds():
		err = end("lost", now, nil, row.truncated, row.tail)
	}
	if err != nil {
		return row, err
	}
	return jobByID(ctx, tx, id)
}

func (s *Service) armJob(ctx context.Context, tx *sql.Tx, row jobRow, after time.Duration) error {
	if s.sched == nil {
		return nil
	}
	_, err := s.sched.Reschedule(ctx, tx, schedule.Job{Kind: KindJobCheck, UserID: row.user, WorkspaceID: row.workspace,
		DedupeKey: jobKeyPrefix + itoa(row.id), Payload: jobPayload(row.id), RunAt: s.now().Add(after).UTC()})
	if errors.Is(err, schedule.ErrTooMany) {
		return nil
	}
	return err
}

func (s *Service) StopJob(ctx context.Context, user, conversation, id int64) (NodeJob, error) {
	err := s.write(ctx, func(tx *sql.Tx) error {
		row, err := ownJob(ctx, tx, user, conversation, id)
		if err != nil || !row.unfinished() || row.stopAsked {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE node_jobs SET stop_asked = 1 WHERE id = ?`, id); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{Workspace: row.workspace, Actor: user, Action: audit.NodeJobStopped, TargetType: audit.TargetNode, Target: row.node}); err != nil {
			return err
		}
		return s.armJob(ctx, tx, row, jobCheckLive)
	})
	if err != nil {
		return NodeJob{}, err
	}
	return s.refreshJob(ctx, id)
}

func (s *Service) ReadJob(ctx context.Context, user, conversation, id int64) (NodeJob, error) {
	if _, err := ownJob(ctx, s.db, user, conversation, id); err != nil {
		return NodeJob{}, err
	}
	return s.refreshJob(ctx, id)
}

func (s *Service) WaitForJob(ctx context.Context, user, conversation, id int64) (NodeJob, error) {
	err := s.write(ctx, func(tx *sql.Tx) error {
		row, err := ownJob(ctx, tx, user, conversation, id)
		if err != nil {
			return err
		}
		if !row.unfinished() {
			return ErrJobInvalid
		}
		if row.waiting() {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE node_jobs SET wait = 'open', wait_reason = '' WHERE id = ? AND state IN ('starting', 'running')`, id); err != nil {
			return err
		}
		return s.armJob(ctx, tx, row, jobCheckLive)
	})
	if err != nil {
		return NodeJob{}, err
	}
	row, err := jobByID(ctx, s.db, id)
	return row.view(), err
}

func (s *Service) CancelJobWait(ctx context.Context, user, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE node_jobs SET wait = 'canceled', wait_reason = 'canceled' WHERE id = ? AND user_id = ? AND wait = 'open'`, id, user)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		if err == nil {
			err = ErrJobNotFound
		}
		return err
	}
	return nil
}
