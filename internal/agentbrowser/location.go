package agentbrowser

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/browser"
)

type Locations interface {
	BrowserLocation(ctx context.Context, user int64) (browser.Location, error)
	CheckBrowserComputer(ctx context.Context, user, node int64) error
	ChooseBrowserComputer(ctx context.Context, tx *sql.Tx, user, node int64) error
	ChooseBrowserServer(ctx context.Context, user int64) error
}

func (s *Service) WithLocations(l Locations) *Service {
	s.locs = l
	return s
}

func (s *Service) onComputer(ctx context.Context, user int64) error {
	if s.locs == nil {
		return nil
	}
	loc, err := s.locs.BrowserLocation(ctx, user)
	if err != nil {
		return internalError(ctx, err)
	}
	return computerRefusal(loc)
}

func computerRefusal(loc browser.Location) error {
	switch {
	case loc.Kind != browser.OnComputer:
		return nil
	case loc.Gone:
		return apierr.New(http.StatusConflict, apierr.CodeBrowserNodeGone, "the computer the browser ran on was removed: choose where it runs again")
	}
	return apierr.New(http.StatusConflict, apierr.CodeBrowserOnComputer, "the agent browser runs on your computer: look at that computer")
}

func (s *Service) endLiveOnComputer(ctx context.Context, end context.CancelFunc, user int64, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if s.onComputer(ctx, user) != nil {
				end()
				return
			}
		}
	}
}

func (s *Service) writeChanged(w http.ResponseWriter, r *http.Request) {
	st, err := s.statusOf(r.Context(), caller(r), false, nil)
	if err != nil {
		slog.WarnContext(r.Context(), "agent browser: status after a location change failed", "err", err)
		st.Enabled, st.Reason, st.ReasonCode = false, "the agent browser can't be used now", apierr.CodeBrowserUnusable
	}
	writeJSON(w, http.StatusOK, st)
}

func internalError(ctx context.Context, err error) error {
	slog.ErrorContext(ctx, "agent browser: location failed", "err", err)
	return apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "internal error")
}

type locationRequest struct {
	node     *int64
	password string
	code     string
}

func readLocation(w http.ResponseWriter, r *http.Request) (locationRequest, bool) {
	var req locationRequest
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err == nil {
		err = parseLocation(body, &req)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return req, false
	}
	return req, true
}

var errLocationBody = errors.New("invalid location body")

func parseLocation(body []byte, req *locationRequest) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return errLocationBody
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, isKey := tok.(string)
		if err != nil || !isKey || seen[key] {
			return errLocationBody
		}
		seen[key] = true
		var raw json.RawMessage
		if err = dec.Decode(&raw); err != nil {
			return err
		}
		switch key {
		case "node_id":
			if string(raw) == "null" {
				continue
			}
			var id int64
			if err = json.Unmarshal(raw, &id); err != nil || id <= 0 {
				return errLocationBody
			}
			req.node = &id
		case "password":
			err = plainString(raw, &req.password)
		case "code":
			err = plainString(raw, &req.code)
		default:
			err = errLocationBody
		}
		if err != nil {
			return errLocationBody
		}
	}
	if _, err := dec.Token(); err != nil {
		return errLocationBody
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errLocationBody
	}
	if !seen["node_id"] || (req.node == nil && (seen["password"] || seen["code"])) {
		return errLocationBody
	}
	return nil
}

func plainString(raw json.RawMessage, into *string) error {
	if len(raw) == 0 || raw[0] != '"' {
		return errLocationBody
	}
	return json.Unmarshal(raw, into)
}

func (s *Service) handleLocation(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, ok := readLocation(w, r)
		if !ok {
			return
		}
		ctx, user := r.Context(), caller(r)
		if req.node == nil {
			if err := s.locs.ChooseBrowserServer(ctx, user); err != nil {
				locationError(w, r, err)
				return
			}
			s.writeChanged(w, r)
			return
		}
		node := *req.node
		if err := s.locs.CheckBrowserComputer(ctx, user, node); err != nil {
			locationError(w, r, err)
			return
		}
		current, err := s.locs.BrowserLocation(ctx, user)
		if err != nil {
			locationError(w, r, err)
			return
		}
		if current.Kind == browser.OnComputer && current.NodeID == node {
			s.writeChanged(w, r)
			return
		}
		done, err := a.Reauthenticate(w, r, req.password, req.code, func(ctx context.Context, tx *sql.Tx, user int64) error {
			return s.locs.ChooseBrowserComputer(ctx, tx, user, node)
		})
		if err != nil {
			locationError(w, r, err)
			return
		}
		if done {
			s.writeChanged(w, r)
		}
	}
}

func locationError(w http.ResponseWriter, r *http.Request, err error) {
	var e *apierr.Error
	if errors.As(err, &e) {
		apierr.WriteError(w, e)
		return
	}
	serverError(w, r, err)
}
