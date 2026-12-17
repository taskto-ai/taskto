package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
)

type JobTools struct{ s *Service }

func (s *Service) JobTools() JobTools { return JobTools{s: s} }

func strictArgs(args json.RawMessage, v any) error {
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage(`{}`)
	}
	d := json.NewDecoder(bytes.NewReader(args))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

func jobRefusal(err error) error {
	switch {
	case errors.Is(err, ErrJobLimit):
		return &agenttools.Refusal{Status: http.StatusConflict, Code: apierr.CodeNodeJobLimit, Message: "four background jobs are already unfinished on this computer, or eight in all: stop one or wait for one to end"}
	case errors.Is(err, ErrJobUnavailable):
		return &agenttools.Refusal{Status: http.StatusConflict, Code: apierr.CodeNodeJobUnavailable, Message: "a background job can't start now: the computer is not connected or this conversation no longer runs on it"}
	case errors.Is(err, ErrJobNotFound):
		return &agenttools.Refusal{Status: http.StatusNotFound, Code: apierr.CodeNodeJobNotFound, Message: "no such background job in this conversation"}
	case errors.Is(err, ErrJobInvalid):
		return &agenttools.Refusal{Status: http.StatusBadRequest, Code: apierr.CodeBadRequest, Message: "the command, the hours or the job is not valid, or the job already ended"}
	}
	return err
}

func (t JobTools) Call(ctx context.Context, workspace, user, conversation int64, name string, args json.RawMessage, approval string) (any, error) {
	var in struct {
		Command string `json:"command"`
		Hours   int    `json:"hours"`
		Wait    bool   `json:"wait"`
		Job     int64  `json:"job"`
	}
	if err := strictArgs(args, &in); err != nil {
		return nil, jobRefusal(ErrJobInvalid)
	}
	var out any
	var err error
	switch name {
	case "start_job":
		out, err = t.s.StartJob(ctx, user, JobRequest{Workspace: workspace, Conversation: conversation, Command: in.Command, Hours: in.Hours, Wait: in.Wait, Approval: approval})
	case "list_jobs":
		out, err = t.s.Jobs(ctx, user, conversation)
	case "read_job":
		out, err = t.s.ReadJob(ctx, user, conversation, in.Job)
	case "stop_job":
		out, err = t.s.StopJob(ctx, user, conversation, in.Job)
	case "wait_for_job":
		out, err = t.s.WaitForJob(ctx, user, conversation, in.Job)
	default:
		err = ErrJobNotFound
	}
	if err != nil {
		return nil, jobRefusal(err)
	}
	return out, nil
}
