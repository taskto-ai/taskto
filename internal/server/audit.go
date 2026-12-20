package server

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/ratelimit"
)

const (
	auditExportsPerHour = 60
	auditExportFlush    = 200
)

func auditRoutes(mux *http.ServeMux, accounts *auth.Service, sqlDB *sql.DB) {
	mux.Handle("GET /api/workspaces/{workspace}/audit", accounts.RequireAdmin(auditList(sqlDB)))
	limiter := ratelimit.New(auditExportsPerHour, time.Hour, time.Now)
	mux.Handle("GET /api/workspaces/{workspace}/audit/export", auth.AcceptAuditTokens(accounts.RequireAdmin(auditExport(sqlDB, limiter))))
}

func auditExport(sqlDB *sql.DB, limiter *ratelimit.Limiter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, ok := auth.MembershipFrom(r.Context())
		if !ok {
			apierr.Write(w, http.StatusInternalServerError, apierr.CodeInternal, "internal error")
			return
		}
		v := r.URL.Query()
		if v.Has("cursor") || v.Has("limit") {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "an export resumes with after, the id of the last event received, not cursor or limit")
			return
		}
		q, code, msg := auditQuery(v)
		if msg != "" {
			apierr.Write(w, http.StatusBadRequest, code, msg)
			return
		}
		var after int64
		if s := v.Get("after"); s != "" {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil || n < 0 {
				apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "after isn't an event id")
				return
			}
			after = n
		}
		if ok, wait := limiter.Take(strconv.FormatInt(m.WorkspaceID, 10)); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			apierr.Write(w, http.StatusTooManyRequests, apierr.CodeAuditExportRateLimited, "too many exports of this log: try again in a little while")
			return
		}
		plan, err := recordAuditExport(r, sqlDB, m.WorkspaceID, q, after)
		if err != nil {
			if r.Context().Err() == nil {
				slog.ErrorContext(r.Context(), "audit: preparing an export", "err", err)
			}
			apierr.Write(w, http.StatusInternalServerError, apierr.CodeInternal, "internal error")
			return
		}
		streamAuditExport(w, r, sqlDB, plan)
	})
}

func recordAuditExport(r *http.Request, sqlDB *sql.DB, workspace int64, q audit.Query, after int64) (audit.ExportPlan, error) {
	ctx := r.Context()
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return audit.ExportPlan{}, err
	}
	defer func() { _ = tx.Rollback() }()
	plan, err := audit.PlanExport(ctx, tx, workspace, q, after)
	if err != nil {
		return audit.ExportPlan{}, err
	}
	_, viaToken := auth.TokenFrom(ctx)
	if err := audit.Record(ctx, tx, audit.Event{Workspace: workspace, Action: audit.AuditExported,
		TargetType: audit.TargetWorkspace, Target: workspace, Details: plan.Details(viaToken)}); err != nil {
		return audit.ExportPlan{}, err
	}
	return plan, tx.Commit()
}

func streamAuditExport(w http.ResponseWriter, r *http.Request, sqlDB *sql.DB, plan audit.ExportPlan) {
	h := w.Header()
	h.Set("Content-Type", "application/x-ndjson")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Trailer", "X-Audit-Last-Id, X-Audit-More")
	out := bufio.NewWriter(w)
	enc := json.NewEncoder(out)
	flusher := http.NewResponseController(w)
	sent := 0
	err := audit.StreamExport(r.Context(), sqlDB, plan, func(e audit.Entry) error {
		if err := enc.Encode(e); err != nil {
			return err
		}
		if sent++; sent%auditExportFlush == 0 {
			if err := out.Flush(); err != nil {
				return err
			}
			_ = flusher.Flush()
		}
		return nil
	})
	if err != nil {
		if r.Context().Err() == nil {
			slog.ErrorContext(r.Context(), "audit: streaming an export", "err", err)
		}
		_ = out.Flush()
		return
	}
	if err := out.Flush(); err != nil {
		return
	}
	last := plan.After
	if plan.Events > 0 {
		last = plan.LastID
	}
	h.Set("X-Audit-Last-Id", strconv.FormatInt(last, 10))
	h.Set("X-Audit-More", strconv.FormatBool(plan.More))
}

func auditList(sqlDB *sql.DB) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, ok := auth.MembershipFrom(r.Context())
		if !ok {
			apierr.Write(w, http.StatusInternalServerError, apierr.CodeInternal, "internal error")
			return
		}
		q, code, msg := auditQuery(r.URL.Query())
		if msg != "" {
			apierr.Write(w, http.StatusBadRequest, code, msg)
			return
		}
		page, err := audit.ListWorkspace(r.Context(), sqlDB, m.WorkspaceID, q)
		if errors.Is(err, audit.ErrBadCursor) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "cursor isn't one this log gave out")
			return
		}
		if err != nil {
			if r.Context().Err() == nil {
				slog.ErrorContext(r.Context(), "audit: reading the log", "err", err)
			}
			apierr.Write(w, http.StatusInternalServerError, apierr.CodeInternal, "internal error")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(page)
	})
}

func auditQuery(v url.Values) (q audit.Query, code apierr.Code, msg string) {
	code = apierr.CodeBadRequest
	q.Action, q.TargetType, q.Cursor = v.Get("action"), v.Get("target_type"), v.Get("cursor")
	if q.Action != "" && !audit.KnownAction(q.Action) {
		return q, code, "action isn't an action of the log"
	}
	if q.TargetType != "" && !audit.KnownTarget(q.TargetType) {
		return q, code, "target_type isn't a kind of object the log records"
	}
	if s := v.Get("actor"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n <= 0 {
			return q, code, "actor isn't a user id"
		}
		q.Actor = n
	}
	if s := v.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > audit.MaxPage {
			return q, code, "limit is a number from 1 to " + strconv.Itoa(audit.MaxPage)
		}
		q.Limit = n
	}
	var err error
	if q.From, err = optionalTime(v.Get("from")); errors.Is(err, errTimeRange) {
		return q, apierr.CodeAuditTimeInvalid, "from is outside the years 1000 to 9999"
	} else if err != nil {
		return q, code, "from isn't a time in RFC 3339"
	}
	if q.To, err = optionalTime(v.Get("to")); errors.Is(err, errTimeRange) {
		return q, apierr.CodeAuditTimeInvalid, "to is outside the years 1000 to 9999"
	} else if err != nil {
		return q, code, "to isn't a time in RFC 3339"
	}
	return q, code, ""
}

var errTimeRange = errors.New("audit: a time bound outside the years 1000 to 9999")

func optionalTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, err
	}
	if y := t.UTC().Year(); y < 1000 || y > 9999 {
		return time.Time{}, errTimeRange
	}
	return t, nil
}
