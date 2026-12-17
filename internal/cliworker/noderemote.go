package cliworker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"taskto.ai/taskto/internal/cliowner"
)

func statusLimit(status int) replyLimit {
	l := defaultLimit
	l.status = status
	return l
}

type cutIsUnreachable struct{ r io.Reader }

func (b cutIsUnreachable) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	return n, err
}

func (c *Remote) strictReply(res *http.Response, limit replyLimit, out any) error {
	body := cutIsUnreachable{res.Body}
	switch {
	case res.StatusCode >= 300 && res.StatusCode < 400:
		return ErrRedirect
	case res.StatusCode >= 300:
		var e NodeErrorReply
		if err := DecodeStrict(body, NodeMaxErrorReply, &e); err != nil {
			return err
		}
		if sentinel, ok := remoteErrors[e.Code]; ok {
			if limit.status != 0 && sentinelStatus(sentinel) != res.StatusCode {
				return fmt.Errorf("%w: an error code with the wrong status", ErrBadReply)
			}
			return sentinel
		}
		if res.StatusCode == http.StatusNotFound {
			return ErrNotFound
		}
		return fmt.Errorf("the computer answered with status %d", res.StatusCode)
	case limit.status != 0 && res.StatusCode != limit.status:
		return fmt.Errorf("%w: status %d", ErrBadReply, res.StatusCode)
	case out == nil:
		return refuseBody(body)
	}
	return DecodeStrict(body, limit.bytes, out)
}

func (c *Remote) NodeHealth(ctx context.Context) (NodeHealth, error) {
	if !c.strict {
		return NodeHealth{}, ErrNotStrictRemote
	}
	var reply nodeHealthReply
	if err := c.doLimit(ctx, cliowner.Account{}, http.MethodGet, "/health", nil, &reply, replyLimit{bytes: NodeMaxHealthReply, timeout: NodeCallTimeout, status: http.StatusOK}, 0); err != nil {
		return NodeHealth{}, err
	}
	h, err := reply.health()
	if err != nil {
		return NodeHealth{}, fmt.Errorf("%w: %w", ErrBadReply, err)
	}
	return h, nil
}

type nodeHealthReply struct {
	Previous        *string         `json:"previous,omitempty"`
	Version         *string         `json:"version"`
	Protocol        *int            `json:"protocol"`
	OS              *string         `json:"os"`
	Arch            *string         `json:"arch"`
	Boot            *string         `json:"boot"`
	CLIs            map[CLI]NodeCLI `json:"clis"`
	AllowUnprompted *bool           `json:"allow_unprompted"`
}

func (r nodeHealthReply) health() (NodeHealth, error) {
	if r.Version == nil || r.Protocol == nil || r.OS == nil || r.Arch == nil || r.Boot == nil || r.AllowUnprompted == nil {
		return NodeHealth{}, errors.New("a missing health field")
	}
	if *r.Protocol != NodeProtocol {
		return NodeHealth{}, errors.New("an unknown protocol")
	}
	if *r.Arch == "" || *r.OS == "" || r.Previous != nil && *r.Previous == "" {
		return NodeHealth{}, errors.New("an empty health field")
	}
	h := NodeHealth{Version: *r.Version, Protocol: *r.Protocol, OS: *r.OS, Arch: *r.Arch, Boot: *r.Boot, CLIs: r.CLIs, AllowUnprompted: *r.AllowUnprompted}
	if r.Previous != nil {
		h.Previous = *r.Previous
	}
	return h, h.Check()
}

func (c *Remote) StartNodeTurn(ctx context.Context, spec NodeTurnSpec) (bool, error) {
	if !c.strict {
		return false, ErrNotStrictRemote
	}
	if err := spec.Check(); err != nil {
		return false, err
	}
	var out NodeStartReply
	acct := cliowner.Account{User: spec.User, Identity: spec.Identity}
	if err := c.doLimit(ctx, acct, http.MethodPost, "/turns", spec, &out, statusLimit(http.StatusOK), NodeMaxStartBody); err != nil {
		return false, err
	}
	if out.Attached == nil {
		return false, fmt.Errorf("%w: no answer to the start", ErrBadReply)
	}
	return *out.Attached, nil
}

func (c *Remote) NodeTurns(ctx context.Context, a cliowner.Account) ([]NodeTurnSummary, error) {
	if !c.strict {
		return nil, ErrNotStrictRemote
	}
	var out NodeTurnList
	path := "/turns?user=" + strconv.FormatInt(a.User, 10)
	if err := c.doLimit(ctx, a, http.MethodGet, path, nil, &out, statusLimit(http.StatusOK), 0); err != nil {
		return nil, err
	}
	if len(out.Turns) > NodeMaxListed {
		return nil, fmt.Errorf("%w: too many turns", ErrBadReply)
	}
	for _, t := range out.Turns {
		if !turnIDPattern.MatchString(t.ID) {
			return nil, fmt.Errorf("%w: a turn id", ErrBadReply)
		}
	}
	return out.Turns, nil
}

func (c *Remote) NodeTurn(ctx context.Context, a cliowner.Account, id string) (NodeTurnInfo, error) {
	if !c.strict {
		return NodeTurnInfo{}, ErrNotStrictRemote
	}
	var out NodeTurnInfo
	if err := c.doLimit(ctx, a, http.MethodGet, turnPath(a, id, ""), nil, &out, statusLimit(http.StatusOK), 0); err != nil {
		return NodeTurnInfo{}, err
	}
	if out.ID != id || out.User != a.User || out.Conversation <= 0 || !out.CLI.OnComputer() {
		return NodeTurnInfo{}, fmt.Errorf("%w: it describes another turn", ErrBadReply)
	}
	return out, nil
}

func (c *Remote) NodeEvents(ctx context.Context, a cliowner.Account, id string, after int, guard *NodeEventGuard) ([]Event, bool, error) {
	events, done, _, err := c.NodeEventsUpTo(ctx, a, id, after, guard)
	return events, done, err
}

func (c *Remote) NodeEventsUpTo(ctx context.Context, a cliowner.Account, id string, after int, guard *NodeEventGuard) ([]Event, bool, int, error) {
	if !c.strict {
		return nil, false, after, ErrNotStrictRemote
	}
	var page NodeEventsPage
	path := turnPath(a, id, "/events") + "&after=" + strconv.Itoa(after)
	if err := c.doLimit(ctx, a, http.MethodGet, path, nil, &page, replyLimit{bytes: NodeMaxEventsReply, timeout: NodePollTimeout, status: http.StatusOK}, 0); err != nil {
		return nil, false, after, err
	}
	events, err := guard.Page(after, page)
	if err != nil {
		return nil, false, after, err
	}
	upTo := after
	if n := len(page.Events); n > 0 {
		upTo = page.Events[n-1].Seq
	}
	return events, page.Done, upTo, nil
}

func (c *Remote) StopNodeTurn(ctx context.Context, a cliowner.Account, id string) (bool, error) {
	if !c.strict {
		return false, ErrNotStrictRemote
	}
	var out NodeStopReply
	if err := c.doLimit(ctx, a, http.MethodPost, turnPath(a, id, "/stop"), nil, &out, statusLimit(http.StatusOK), 0); err != nil {
		return false, err
	}
	if out.Over == nil {
		return false, fmt.Errorf("%w: no answer to the stop", ErrBadReply)
	}
	return *out.Over, nil
}

func (c *Remote) NodePermissions(ctx context.Context, a cliowner.Account, conversation int64) ([]PermissionRequest, error) {
	if !c.strict {
		return nil, ErrNotStrictRemote
	}
	var out NodePermissionList
	q := url.Values{"user": {strconv.FormatInt(a.User, 10)}, "conversation": {strconv.FormatInt(conversation, 10)}}
	if err := c.doLimit(ctx, a, http.MethodGet, "/permissions?"+q.Encode(), nil, &out, statusLimit(http.StatusOK), 0); err != nil {
		return nil, err
	}
	return CleanNodePermissions(out.Requests)
}

func (c *Remote) NodeAnswer(ctx context.Context, a cliowner.Account, conversation int64, id string, allow bool) error {
	if !c.strict {
		return ErrNotStrictRemote
	}
	return c.doLimit(ctx, a, http.MethodPost, "/permissions/answer", NodeAnswer{User: a.User, Conversation: conversation, ID: id, Allow: &allow}, nil, statusLimit(http.StatusNoContent), NodeMaxSmallBody)
}

func refuseBody(r io.Reader) error {
	data, err := io.ReadAll(io.LimitReader(r, 1))
	if err != nil {
		return err
	}
	if len(data) > 0 {
		return fmt.Errorf("%w: a body where there should be none", ErrBadReply)
	}
	return nil
}
