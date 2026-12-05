package browser

import (
	"context"
	"crypto/sha256"
	"errors"
)

var (
	ErrRouteNodeGone    = errors.New("the computer the browser is set to browse through is no longer available")
	ErrRouteNodeOffline = errors.New("the computer the browser browses through isn't connected")
)

type RouteChoice struct {
	Chosen bool
	NodeID int64
	Name   string
	Live   bool
	Online bool

	HomeConnection bool
}

type RouteState string

const (
	RouteDirect  RouteState = "direct"
	RouteRouted  RouteState = "routed"
	RouteOffline RouteState = "offline"
	RouteGone    RouteState = "gone"
)

type RouteStatus struct {
	NodeID    int64      `json:"node_id,omitempty"`
	Name      string     `json:"name,omitempty"`
	State     RouteState `json:"state"`
	Available bool       `json:"available"`
}

type RouteGrant struct {
	Secret      []byte
	Fingerprint [sha256.Size]byte
}

type routeSupport interface {
	RouteSupported(ctx context.Context) bool
}

func (m *Manager) RouteSupported(context.Context) bool { return m.RouteAvailable() }

func (c *Remote) RouteSupported(ctx context.Context) bool { return c.requireRoute(ctx) == nil }

func RouteSupported(ctx context.Context, b Browsers) bool {
	s, ok := b.(routeSupport)
	return ok && s.RouteSupported(ctx)
}
