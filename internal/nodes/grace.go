package nodes

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"net/http"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

const (
	MinTunnelGrace     = time.Minute
	MaxTunnelGrace     = 30 * time.Minute
	DefaultTunnelGrace = 10 * time.Minute
	graceReplyLimit    = 256
)

func graceReply(grace time.Duration) []byte {
	if grace <= 0 {
		grace = DefaultTunnelGrace
	}
	return []byte(`{"grace_seconds":` + strconv.FormatInt(int64(grace/time.Second), 10) + "}\n")
}

func graceMount(grace time.Duration) nodeMount {
	return func(mux *http.ServeMux) {
		mux.HandleFunc("/grace", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(graceReply(grace))
		})
	}
}

func fetchGrace(ctx context.Context, cc roundTripper, wait time.Duration) (time.Duration, bool) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/grace", nil)
	if err != nil {
		return 0, false
	}
	resp, err := cc.RoundTrip(req)
	if err != nil {
		return 0, false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, graceReplyLimit+1))
	if err != nil || resp.StatusCode != http.StatusOK || len(body) > graceReplyLimit {
		return 0, false
	}
	var reply struct {
		GraceSeconds *int64 `json:"grace_seconds"`
	}
	if cliworker.DecodeStrict(bytes.NewReader(body), graceReplyLimit, &reply) != nil || reply.GraceSeconds == nil {
		return 0, false
	}
	if *reply.GraceSeconds < int64(MinTunnelGrace/time.Second) || *reply.GraceSeconds > int64(MaxTunnelGrace/time.Second) {
		return 0, false
	}
	return time.Duration(*reply.GraceSeconds) * time.Second, true
}

func (s *Service) recordGrace(ctx context.Context, node, user int64, grace time.Duration, known bool) {
	var value any
	if known {
		value = int64(grace / time.Second)
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE nodes SET grace_seconds=? WHERE id=? AND user_id=?`, value, node, user)
}

func (s *Service) Grace(ctx context.Context, node int64) time.Duration {
	var seconds sql.NullInt64
	if s.db.QueryRowContext(ctx, `SELECT grace_seconds FROM nodes WHERE id=?`, node).Scan(&seconds) != nil || !seconds.Valid {
		return DefaultTunnelGrace
	}
	return time.Duration(seconds.Int64) * time.Second
}
