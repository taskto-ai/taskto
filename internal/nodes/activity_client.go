package nodes

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodeactivity"
)

const (
	ActivityReported    = "reported"
	ActivityNotReported = "not_reported"
	ActivityOffline     = "offline"
	ActivityUnanswered  = "unanswered"

	activityWait       = 5 * time.Second
	activityReplyLimit = 4 << 10

	activityHeader      = "X-Taskto-Activity"
	activityWithRefusal = "refuses"
	activityWithModel   = "model"
)

var (
	errActivityUnsupported = errors.New("the computer does not report what it runs")
	errActivityBadReply    = errors.New("the computer's answer was not valid")

	latestActivityTime = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC).UnixMilli()
)

type activityReply struct {
	Paused  *bool                `json:"paused"`
	Running *[]nodeactivity.Item `json:"running"`
	App     *bool                `json:"app"`
	Version string               `json:"version"`
	Refuses *bool                `json:"refuses,omitempty"`
}

func (r activityReply) valid() bool {
	return r.Paused != nil && r.Running != nil && *r.Running != nil && r.App != nil && reportedVersion.MatchString(r.Version) &&
		len(*r.Running) <= nodeactivity.MaxItems &&
		!slices.ContainsFunc(*r.Running, func(i nodeactivity.Item) bool { return !i.Valid() || i.Since > latestActivityTime })
}

type NodeActivity struct {
	State  string              `json:"state"`
	Report *NodeActivityReport `json:"report"`
}

type NodeActivityReport struct {
	Paused     bool              `json:"paused"`
	Refuses    bool              `json:"refuses"`
	Restricted bool              `json:"restricted"`
	App        bool              `json:"app"`
	Version    string            `json:"version"`
	Running    []NodeRunningItem `json:"running" apitypes:"nonnull"`
}

type NodeRunningItem struct {
	Kind  string  `json:"kind"`
	Name  string  `json:"name"`
	Since *string `json:"since"`
}

func askActivity(ctx context.Context, to http.RoundTripper, user int64, wait time.Duration) (*NodeActivityReport, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/activity/users/"+strconv.FormatInt(user, 10), nil)
	if err != nil {
		return nil, err
	}
	req.Header[activityHeader] = []string{activityWithRefusal, activityWithModel}
	res, err := to.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errActivityUnsupported
	default:
		return nil, errActivityBadReply
	}
	var reply activityReply
	if err := cliworker.DecodeStrict(res.Body, activityReplyLimit, &reply); err != nil {
		return nil, err
	}
	if !reply.valid() {
		return nil, errActivityBadReply
	}
	report := &NodeActivityReport{Paused: *reply.Paused, Refuses: reply.Refuses != nil && *reply.Refuses, App: *reply.App, Version: reply.Version, Running: []NodeRunningItem{}}
	for _, item := range *reply.Running {
		running := NodeRunningItem{Kind: string(item.Kind), Name: item.Name}
		if item.Since > 0 {
			at := time.UnixMilli(item.Since).UTC().Format(time.RFC3339)
			running.Since = &at
		}
		report.Running = append(report.Running, running)
	}
	return report, nil
}

func (s *Service) Activity(ctx context.Context, user, node int64) (NodeActivity, error) {
	if err := chooseCheck(ctx, s.db, user, node); err != nil {
		return NodeActivity{}, err
	}
	to := s.reg.Client(user, node)
	if to == nil {
		return NodeActivity{State: ActivityOffline}, nil
	}
	report, err := askActivity(ctx, to, user, activityWait)
	switch {
	case err == nil:
		report.Restricted = s.reg.AsksAlways(node)
		return NodeActivity{State: ActivityReported, Report: report}, nil
	case errors.Is(err, errActivityUnsupported):
		return NodeActivity{State: ActivityNotReported}, nil
	case s.reg.Client(user, node) == nil:
		return NodeActivity{State: ActivityOffline}, nil
	}
	return NodeActivity{State: ActivityUnanswered}, nil
}

func (s *Service) Holding(ctx context.Context, user, node int64) (paused, refuses bool, err error) {
	activity, err := s.Activity(ctx, user, node)
	switch {
	case err != nil:
		return false, false, err
	case activity.State == ActivityReported:
		return activity.Report.Paused, activity.Report.Refuses, nil
	case activity.State == ActivityNotReported:
		return false, false, nil
	}
	return false, false, cliworker.ErrUnreachable
}

func (s *Service) activityRoute(mux *http.ServeMux, manage func(http.HandlerFunc) http.Handler) {
	mux.Handle("GET /api/me/nodes/{node}/activity", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id := s.ownNode(w, r, u.ID)
		if id == 0 {
			return
		}
		activity, err := s.Activity(r.Context(), u.ID, id)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusOK, activity)
	}))
}
