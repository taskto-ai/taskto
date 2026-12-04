package cliworker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"taskto.ai/taskto/internal/cliowner"
)

func (c *Remote) strictReply(res *http.Response, limit replyLimit, out any) error {
	switch {
	case res.StatusCode >= 300 && res.StatusCode < 400:
		return ErrRedirect
	case res.StatusCode >= 300:
		var e struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if err := DecodeStrict(res.Body, NodeMaxErrorReply, &e); err != nil {
			return err
		}
		if sentinel, ok := remoteErrors[e.Code]; ok {
			return sentinel
		}
		if res.StatusCode == http.StatusNotFound {
			return ErrNotFound
		}
		return fmt.Errorf("the computer answered with status %d", res.StatusCode)
	case out == nil:
		return refuseBody(res.Body)
	}
	return DecodeStrict(res.Body, limit.bytes, out)
}

func (c *Remote) NodeHealth(ctx context.Context) (NodeHealth, error) {
	var h NodeHealth
	err := c.doLimit(ctx, cliowner.Account{}, http.MethodGet, "/health", nil, &h, replyLimit{NodeMaxHealthReply, NodeCallTimeout}, 0)
	if err == nil {
		if cerr := h.Check(); cerr != nil {
			return NodeHealth{}, fmt.Errorf("%w: %w", ErrBadReply, cerr)
		}
	}
	return h, err
}

func (c *Remote) StartNodeTurn(ctx context.Context, spec NodeTurnSpec) (bool, error) {
	if err := spec.Check(); err != nil {
		return false, err
	}
	var out NodeStartReply
	acct := cliowner.Account{User: spec.User, Identity: spec.Identity}
	if err := c.doLimit(ctx, acct, http.MethodPost, "/turns", spec, &out, defaultLimit, NodeMaxStartBody); err != nil {
		return false, err
	}
	if out.Attached == nil {
		return false, fmt.Errorf("%w: no answer to the start", ErrBadReply)
	}
	return *out.Attached, nil
}

func (c *Remote) NodeTurns(ctx context.Context, a cliowner.Account) ([]NodeTurnSummary, error) {
	var out NodeTurnList
	path := "/turns?user=" + strconv.FormatInt(a.User, 10)
	if err := c.doLimit(ctx, a, http.MethodGet, path, nil, &out, defaultLimit, 0); err != nil {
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
	var out NodeTurnInfo
	if err := c.doLimit(ctx, a, http.MethodGet, turnPath(a, id, ""), nil, &out, defaultLimit, 0); err != nil {
		return NodeTurnInfo{}, err
	}
	if out.ID != id || out.User != a.User || out.Conversation <= 0 || !out.CLI.Valid() {
		return NodeTurnInfo{}, fmt.Errorf("%w: it describes another turn", ErrBadReply)
	}
	return out, nil
}

func (c *Remote) NodeEvents(ctx context.Context, a cliowner.Account, id string, after int, guard *NodeEventGuard) ([]Event, bool, error) {
	var page NodeEventsPage
	path := turnPath(a, id, "/events") + "&after=" + strconv.Itoa(after)
	if err := c.doLimit(ctx, a, http.MethodGet, path, nil, &page, replyLimit{NodeMaxEventsReply, NodePollTimeout}, 0); err != nil {
		return nil, false, err
	}
	events, err := guard.Page(after, page)
	if err != nil {
		return nil, false, err
	}
	return events, page.Done, nil
}

func (c *Remote) StopNodeTurn(ctx context.Context, a cliowner.Account, id string) (bool, error) {
	var out NodeStopReply
	if err := c.doLimit(ctx, a, http.MethodPost, turnPath(a, id, "/stop"), nil, &out, defaultLimit, 0); err != nil {
		return false, err
	}
	if out.Over == nil {
		return false, fmt.Errorf("%w: no answer to the stop", ErrBadReply)
	}
	return *out.Over, nil
}

func (c *Remote) SwapToolsToken(ctx context.Context, a cliowner.Account, id string, t NodeToolsToken) error {
	if err := t.Check(); err != nil {
		return err
	}
	path := "/turns/" + url.PathEscape(id) + "/tools-token?user=" + strconv.FormatInt(a.User, 10)
	return c.doLimit(ctx, a, http.MethodPost, path, t, nil, defaultLimit, NodeMaxSmallBody)
}

func (c *Remote) NodePermissions(ctx context.Context, a cliowner.Account, conversation int64) ([]PermissionRequest, error) {
	var out NodePermissionList
	q := url.Values{"user": {strconv.FormatInt(a.User, 10)}, "conversation": {strconv.FormatInt(conversation, 10)}}
	if err := c.doLimit(ctx, a, http.MethodGet, "/permissions?"+q.Encode(), nil, &out, defaultLimit, 0); err != nil {
		return nil, err
	}
	return CleanNodePermissions(out.Requests)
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
