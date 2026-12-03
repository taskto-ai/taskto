package managedcred

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/brokercred"
)

const bodyLimit = 1 << 10

type Status struct {
	Credential string `json:"credential"`
}

func Routes(mux *http.ServeMux, accounts *auth.Service, s *Store) {
	const path = "/api/workspaces/{workspace}/managed-oauth/credential"
	mux.Handle("GET "+path, guarded(accounts, s.get))
	mux.Handle("PUT "+path, guarded(accounts, s.put))
	mux.Handle("DELETE "+path, guarded(accounts, s.clear))
}

func guarded(accounts *auth.Service, next http.HandlerFunc) http.Handler {
	operator := accounts.RequireOperator(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		operator.ServeHTTP(w, r)
	})
}

func (s *Store) reply(w http.ResponseWriter, r *http.Request) {
	state, err := s.State(r.Context())
	if err != nil {
		slog.Error("managed sign-in credential: reading its state", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(Status{Credential: state})
}

type onceString struct {
	value string
	seen  bool
}

func (o *onceString) UnmarshalJSON(data []byte) error {
	if o.seen {
		return errors.New("field given twice")
	}
	o.seen = true
	return json.Unmarshal(data, &o.value)
}

func (s *Store) get(w http.ResponseWriter, r *http.Request) { s.reply(w, r) }

func (s *Store) put(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var body struct {
		Credential onceString `json:"credential"`
	}
	if err := dec.Decode(&body); err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "the request body isn't valid")
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "the request body isn't valid")
		return
	}
	if _, _, ok := brokercred.Parse(body.Credential.value); !ok {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeManagedCredentialInvalid, "the credential isn't valid")
		return
	}
	u, _ := auth.UserFrom(r.Context())
	s.finish(w, r, s.Set(r.Context(), u.ID, body.Credential.value))
}

func (s *Store) clear(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	s.finish(w, r, s.Clear(r.Context(), u.ID))
}

func (s *Store) finish(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotOperator):
		apierr.Write(w, http.StatusForbidden, apierr.CodeOperatorOnly, "only the server's operator can do this")
	case err != nil:
		slog.Error("managed sign-in credential: changing it", "err", err)
		apierr.Internal(w)
	default:
		s.reply(w, r)
	}
}
