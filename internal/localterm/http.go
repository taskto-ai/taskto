package localterm

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/deskterm"
	"taskto.ai/taskto/internal/shellterm"
)

const (
	maxBody = 16 << 10
	scheme  = "http"
	endWait = 15 * time.Second
)

var proxyHeaders = []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip", "Via"}

var (
	errHandled = errors.New("the request is answered")
	errUnread  = errors.New("the sign-in could not be read")
)

type List struct {
	Enabled        bool       `json:"enabled"`
	PasswordNeeded bool       `json:"password_needed"`
	Folders        []Folder   `json:"folders"`
	Terminals      []Terminal `json:"terminals"`
}

type Folder struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

type Terminal struct {
	ID     string    `json:"id"`
	Folder string    `json:"folder"`
	Opened time.Time `json:"opened"`
}

type Opened struct {
	ID string `json:"id"`
}

type openBody struct {
	Folder   string `json:"folder"`
	Cols     uint16 `json:"cols"`
	Rows     uint16 `json:"rows"`
	Password string `json:"password"`
	Code     string `json:"code"`
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const path = "/api/me/local-terminals"
	person := func(f func(http.ResponseWriter, *http.Request, deskterm.Owner)) http.Handler {
		return auth.CSRF(sessionOnly(accounts.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			login, err := accounts.SessionPublicID(r)
			if err != nil || login == "" {
				apierr.Write(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "session required")
				return
			}
			u, _ := auth.UserFrom(r.Context())
			f(w, r, deskterm.Owner{User: u.ID, Login: login, Target: thisServer})
		}))))
	}
	mux.Handle("GET "+path, person(s.list))
	mux.Handle("POST "+path, person(s.gated(func(w http.ResponseWriter, r *http.Request, o deskterm.Owner) {
		s.open(w, r, accounts, o)
	})))
	mux.Handle("DELETE "+path+"/{id}", person(s.gated(s.end)))
	mux.Handle("GET "+path+"/{id}/live", person(s.gated(s.live)))
}

func sessionOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("Authorization")) != 0 {
			apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "session required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func onThisMachine(r *http.Request) bool {
	for _, name := range proxyHeaders {
		if len(r.Header.Values(name)) != 0 {
			return false
		}
	}
	from, _, err := net.SplitHostPort(r.RemoteAddr)
	return err == nil && config.LoopbackHost(from) && config.LoopbackHost(hostOf(r.Host))
}

func hostOf(hostport string) string {
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return host
	}
	if n := len(hostport); n > 2 && hostport[0] == '[' && hostport[n-1] == ']' {
		return hostport[1 : n-1]
	}
	return hostport
}

func (s *Service) gated(next func(http.ResponseWriter, *http.Request, deskterm.Owner)) func(http.ResponseWriter, *http.Request, deskterm.Owner) {
	return func(w http.ResponseWriter, r *http.Request, o deskterm.Owner) {
		if s == nil {
			apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "local terminals are off")
			return
		}
		if !onThisMachine(r) {
			apierr.Write(w, http.StatusForbidden, apierr.CodeLocalTerminalElsewhere, "a local terminal opens only from a browser on this machine")
			return
		}
		if !deskterm.SameOrigin(r, scheme) {
			apierr.Write(w, http.StatusForbidden, apierr.CodeCrossOrigin, "cross-origin request refused")
			return
		}
		reason, err := alone(r.Context(), s.db)
		if err != nil {
			failed(w, r, err)
			return
		}
		if reason != "" {
			failed(w, r, errShared)
			return
		}
		next(w, r, o)
	}
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, o deskterm.Owner) {
	out := List{Folders: []Folder{}, Terminals: []Terminal{}}
	if s != nil && onThisMachine(r) {
		reason, err := alone(r.Context(), s.db)
		if err != nil {
			failed(w, r, err)
			return
		}
		out.Enabled = reason == ""
	}
	if out.Enabled {
		out.PasswordNeeded = !s.hub.Proved(o)
		for _, f := range s.folders {
			out.Folders = append(out.Folders, Folder{f.id, f.path})
		}
		for _, t := range s.hub.List(o.User, o.Target) {
			if t.Login == o.Login {
				out.Terminals = append(out.Terminals, Terminal{t.ID, t.Label, t.Opened.UTC()})
			}
		}
	}
	reply(w, http.StatusOK, out)
}

func (s *Service) open(w http.ResponseWriter, r *http.Request, accounts *auth.Service, o deskterm.Owner) {
	var body openBody
	if !apierr.ReadJSON(w, r, &body, maxBody) {
		return
	}
	size := deskterm.Size{Cols: body.Cols, Rows: body.Rows}
	if !size.Valid() {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, deskterm.ErrSize.Error())
		return
	}
	folder, err := s.openFolder(body.Folder)
	if err != nil {
		failed(w, r, err)
		return
	}
	defer func() { _ = folder.Close() }()
	id, err := s.hub.Open(deskterm.Request{
		Owner: o, Kind: kindShell, Label: body.Folder,
		Watch: func(ctx context.Context, every time.Duration) (context.Context, context.CancelFunc) {
			return accounts.WatchSession(r.WithContext(ctx), every)
		},
		Access: func(ctx context.Context) (deskterm.Reason, error) { return alone(ctx, s.db) },
		Record: func() error { return s.admit(w, r, accounts, o, body) },
		Start:  s.start(folder, size),
		Ended:  s.recordEnded(o.User),
	})
	if errors.Is(err, deskterm.ErrLogin) {
		err = lostLogin(accounts, r, o)
	}
	if err != nil {
		failed(w, r, err)
		return
	}
	reply(w, http.StatusCreated, Opened{id})
}

func lostLogin(accounts *auth.Service, r *http.Request, o deskterm.Owner) error {
	login, err := accounts.SessionPublicID(r)
	switch {
	case err != nil:
		return err
	case login == o.Login:
		return errUnread
	}
	return deskterm.ErrLogin
}

func (s *Service) admit(w http.ResponseWriter, r *http.Request, accounts *auth.Service, o deskterm.Owner, body openBody) error {
	if s.hub.Proved(o) {
		tx, err := s.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if err := recordOpened(r.Context(), tx, o.User); err != nil {
			return err
		}
		return tx.Commit()
	}
	if body.Password == "" {
		apierr.Write(w, http.StatusForbidden, apierr.CodeLocalTerminalPassword, "the password is needed for the first terminal of a sign-in")
		return errHandled
	}
	ok, err := accounts.Reauthenticate(w, r, body.Password, body.Code, func(ctx context.Context, tx *sql.Tx, user int64) error {
		return recordOpened(ctx, tx, user)
	})
	if err != nil {
		return err
	}
	if !ok {
		return errHandled
	}
	s.hub.Prove(o)
	return nil
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func failed(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errHandled):
	case errors.Is(err, errFolder), errors.Is(err, shellterm.ErrFolderGone):
		apierr.Write(w, http.StatusConflict, apierr.CodeLocalTerminalFolder, errFolder.Error())
	case errors.Is(err, errShared), errors.Is(err, deskterm.ErrAccess):
		apierr.Write(w, http.StatusConflict, apierr.CodeLocalTerminalShared, errShared.Error())
	case errors.Is(err, deskterm.ErrLimit), errors.Is(err, shellterm.ErrLimit):
		apierr.Write(w, http.StatusConflict, apierr.CodeLocalTerminalLimit, deskterm.ErrLimit.Error())
	case errors.Is(err, deskterm.ErrLogin):
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "session required")
	case errors.Is(err, deskterm.ErrStop):
		apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeLocalTerminalStart, deskterm.ErrStop.Error())
	default:
		slog.ErrorContext(r.Context(), "a local terminal could not be opened", "err", err)
		apierr.Write(w, http.StatusInternalServerError, apierr.CodeLocalTerminalStart, "the terminal didn't start")
	}
}

func (s *Service) end(w http.ResponseWriter, r *http.Request, o deskterm.Owner) {
	id := r.PathValue("id")
	mine := slices.ContainsFunc(s.hub.List(o.User, o.Target), func(t deskterm.Info) bool { return t.ID == id && t.Login == o.Login })
	ctx, cancel := context.WithTimeout(r.Context(), endWait)
	defer cancel()
	if !mine || !s.hub.End(ctx, o.User, o.Target, id, deskterm.Closed) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "there is no such terminal")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) live(w http.ResponseWriter, r *http.Request, o deskterm.Owner) {
	s.hub.Live(w, r, scheme, o, r.PathValue("id"))
}
