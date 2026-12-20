package serversettings

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
)

var sessionSettings = strings.Fields(`session_lifetime session_idle_timeout`)

func sessionPolicyOf(c config.Config) auth.SessionPolicy {
	return auth.SessionPolicy{Lifetime: c.SessionLifetime(), Idle: c.SessionIdleTimeout()}
}

func endSessionsOver(ctx context.Context, tx *sql.Tx, p plan, now time.Time) error {
	if !slices.ContainsFunc(p.writes, func(w write) bool { return slices.Contains(sessionSettings, w.d.Name) }) {
		return nil
	}
	return auth.EndSessionsOutside(ctx, tx, sessionPolicyOf(p.after.cfg), now)
}

const tokenSetting = "access_token_max_days"

func endAccessTokensOver(ctx context.Context, tx *sql.Tx, p plan, now time.Time) error {
	if !slices.ContainsFunc(p.writes, func(w write) bool { return w.d.Name == tokenSetting }) {
		return nil
	}
	return auth.EndAccessTokensOutside(ctx, tx, []time.Duration{p.before.cfg.AccessTokenMaxAge(), p.after.cfg.AccessTokenMaxAge()}, now)
}
