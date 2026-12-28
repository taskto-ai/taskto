package cliworker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodejobs"
)

const (
	NodeMaxJobBody  = 8 << 10
	NodeMaxJobReply = 32 << 10
	NodeMaxJobList  = 512 << 10

	approvedHeader = "X-Taskto-Approved"

	nodeJobReplyRoom = NodeMaxJobReply - 512
)

type NodeJobStart struct {
	User         int64  `json:"user"`
	Job          string `json:"job"`
	Conversation int64  `json:"conversation"`
	Command      string `json:"command"`
	Deadline     int64  `json:"deadline"`
	Approved     bool   `json:"-"`
}

func (j NodeJobStart) Check() error {
	switch {
	case j.User <= 0 || j.Conversation <= 0 || !nodejobs.ValidID(j.Job) || j.Command == "" || len(j.Command) > nodejobs.MaxCommand || j.Deadline <= 0:
		return errors.New("invalid job")
	}
	return nil
}

type NodeJobList struct {
	Jobs []nodejobs.Info `json:"jobs"`
}

func (s *nodeServer) engine() (*nodejobs.Engine, error) {
	if s.w.node == nil || s.w.node.jobs == nil {
		return nil, ErrUnavailable
	}
	return s.w.node.jobs, nil
}

func jobFailure(err error) error {
	if errors.Is(err, nodejobs.ErrInvalid) {
		return badRequest{err}
	}
	return err
}

func (s *nodeServer) jobDir(ctx context.Context, a cliowner.Account, conversation int64) (string, error) {
	ns := s.w.node
	if err := ns.mu.LockContext(ctx); err != nil {
		return "", err
	}
	defer ns.mu.Unlock()
	if err := ns.access(a); err != nil && !errors.Is(err, errUnbound) {
		return "", err
	}
	f, dir, err := ns.openConversation(conversation)
	if err != nil {
		return "", err
	}
	_ = f.Close()
	return dir, nil
}

func (s *nodeServer) jobStart(rw http.ResponseWriter, r *http.Request, _ string) {
	if r.URL.RawQuery != "" {
		refuseNode(rw, errInvalidAccount)
		return
	}
	var req NodeJobStart
	if err := DecodeStrict(r.Body, NodeMaxJobBody, &req); err != nil {
		refuseNode(rw, badRequest{err})
		return
	}
	identity, ok := headerIdentity(r)
	a := cliowner.Account{User: req.User, Identity: identity}
	if !ok || req.Check() != nil {
		refuseNode(rw, badRequest{errors.New("invalid job")})
		return
	}
	if err := s.pinned(a); err != nil {
		refuseNode(rw, err)
		return
	}
	engine, err := s.engine()
	if err != nil {
		refuseNode(rw, err)
		return
	}
	if _, err := engine.Owner(req.Job); err != nil {
		if held := s.w.held(); held != nil {
			refuseNode(rw, held)
			return
		}
		if s.w.node.refuse.Restricted() && !approvedByOwner(r) {
			refuseNode(rw, ErrAsksAlways)
			return
		}
	}
	dir, err := s.jobDir(r.Context(), a, req.Conversation)
	if err != nil {
		refuseNode(rw, err)
		return
	}
	info, err := engine.Start(nodejobs.Request{ID: req.Job, User: req.User, Conversation: req.Conversation, Command: req.Command, Dir: dir, Deadline: req.Deadline})
	if err != nil {
		refuseNode(rw, jobFailure(err))
		return
	}
	reply(rw, info.Fit(nodeJobReplyRoom))
}

func approvedByOwner(r *http.Request) bool {
	values := r.Header.Values(approvedHeader)
	return len(values) == 1 && values[0] == "1"
}

func (s *nodeServer) ownedJob(rw http.ResponseWriter, r *http.Request, id string, extra ...string) (*nodejobs.Engine, cliowner.Account, url.Values, bool) {
	a, q, err := s.queryAccount(r, extra...)
	if err != nil {
		refuseNode(rw, err)
		return nil, a, nil, false
	}
	engine, err := s.engine()
	if err != nil {
		refuseNode(rw, err)
		return nil, a, nil, false
	}
	owner, err := engine.Owner(id)
	if err != nil || owner != a.User {
		refuseNode(rw, nodejobs.ErrNotFound)
		return nil, a, nil, false
	}
	return engine, a, q, true
}

func (s *nodeServer) jobInfo(rw http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("job")
	engine, _, q, ok := s.ownedJob(rw, r, id, "tail")
	if !ok {
		return
	}
	tail := nodejobs.TailMax
	if q.Has("tail") {
		n, good := queryInt(q, "tail")
		if !good || n < 0 || n > nodejobs.TailMax {
			refuseNode(rw, badRequest{errors.New("invalid tail")})
			return
		}
		tail = int(n)
	}
	info, err := engine.Get(id, tail)
	if err != nil {
		refuseNode(rw, jobFailure(err))
		return
	}
	reply(rw, info.Fit(nodeJobReplyRoom))
}

func (s *nodeServer) jobStop(rw http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("job")
	a, _, err := s.queryAccount(r)
	if err != nil {
		refuseNode(rw, err)
		return
	}
	engine, err := s.engine()
	if err != nil {
		refuseNode(rw, err)
		return
	}
	info, err := engine.StopFor(id, a.User)
	if err != nil {
		refuseNode(rw, jobFailure(err))
		return
	}
	reply(rw, info.Fit(nodeJobReplyRoom))
}

func (s *nodeServer) jobList(rw http.ResponseWriter, r *http.Request, _ string) {
	a, _, err := s.queryAccount(r)
	if err != nil {
		refuseNode(rw, err)
		return
	}
	engine, err := s.engine()
	if err != nil {
		refuseNode(rw, err)
		return
	}
	jobs, err := engine.List(a.User)
	if err != nil {
		refuseNode(rw, jobFailure(err))
		return
	}
	if jobs == nil {
		jobs = []nodejobs.Info{}
	}
	reply(rw, NodeJobList{Jobs: jobs})
}

func (c *Remote) NodeJobStart(ctx context.Context, a cliowner.Account, req NodeJobStart) (nodejobs.Info, error) {
	if !c.strict {
		return nodejobs.Info{}, ErrNotStrictRemote
	}
	if err := req.Check(); err != nil || req.User != a.User {
		return nodejobs.Info{}, nodejobs.ErrInvalid
	}
	var headers []string
	if req.Approved {
		headers = append(headers, approvedHeader)
	}
	var out nodejobs.Info
	if err := c.doLimit(ctx, a, http.MethodPost, "/jobs", req, &out, replyLimit{bytes: NodeMaxJobReply, timeout: NodeCallTimeout, status: http.StatusOK}, NodeMaxJobBody, headers...); err != nil {
		return nodejobs.Info{}, err
	}
	return checkedJob(out, req.Job, req.Conversation)
}

func (c *Remote) NodeJob(ctx context.Context, a cliowner.Account, id string, tail int) (nodejobs.Info, error) {
	if !c.strict {
		return nodejobs.Info{}, ErrNotStrictRemote
	}
	if !nodejobs.ValidID(id) || tail < 0 || tail > nodejobs.TailMax {
		return nodejobs.Info{}, nodejobs.ErrInvalid
	}
	var out nodejobs.Info
	path := "/jobs/" + id + "?user=" + strconv.FormatInt(a.User, 10) + "&tail=" + strconv.Itoa(tail)
	if err := c.doLimit(ctx, a, http.MethodGet, path, nil, &out, replyLimit{bytes: NodeMaxJobReply, timeout: NodeCallTimeout, status: http.StatusOK}, 0); err != nil {
		return nodejobs.Info{}, err
	}
	return checkedJob(out, id, 0)
}

func (c *Remote) NodeJobStop(ctx context.Context, a cliowner.Account, id string) (nodejobs.Info, error) {
	if !c.strict {
		return nodejobs.Info{}, ErrNotStrictRemote
	}
	if !nodejobs.ValidID(id) {
		return nodejobs.Info{}, nodejobs.ErrInvalid
	}
	var out nodejobs.Info
	path := "/jobs/" + id + "/stop?user=" + strconv.FormatInt(a.User, 10)
	limit := replyLimit{bytes: NodeMaxJobReply, timeout: NodeCallTimeout, status: http.StatusOK}
	if err := c.doLimit(ctx, a, http.MethodPost, path, nil, &out, limit, 0); err != nil {
		return nodejobs.Info{}, err
	}
	return checkedJob(out, id, 0)
}

func (c *Remote) NodeJobs(ctx context.Context, a cliowner.Account) ([]nodejobs.Info, error) {
	if !c.strict {
		return nil, ErrNotStrictRemote
	}
	var out NodeJobList
	path := "/jobs?user=" + strconv.FormatInt(a.User, 10)
	if err := c.doLimit(ctx, a, http.MethodGet, path, nil, &out, replyLimit{bytes: NodeMaxJobList, timeout: NodeCallTimeout, status: http.StatusOK}, 0); err != nil {
		return nil, err
	}
	if len(out.Jobs) > nodejobs.MaxListed {
		return nil, fmt.Errorf("%w: too many jobs", ErrBadReply)
	}
	for _, info := range out.Jobs {
		if _, err := checkedJob(info, info.ID, 0); err != nil {
			return nil, err
		}
	}
	return out.Jobs, nil
}

func checkedJob(info nodejobs.Info, id string, conversation int64) (nodejobs.Info, error) {
	if err := info.Check(); err != nil || info.ID != id || conversation != 0 && info.Conversation != conversation {
		return nodejobs.Info{}, fmt.Errorf("%w: a job that does not fit", ErrBadReply)
	}
	return info, nil
}
