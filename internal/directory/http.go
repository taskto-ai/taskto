package directory

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"

	"golang.org/x/text/language"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const (
	cookieName  = "taskto_directory"
	formLimit   = 16 << 10
	bodyLimit   = 4 << 10
	maxIDLength = 64
)

type Started struct {
	URL string `json:"url"`
}

type startRequest struct {
	ClientID     *string `json:"client_id"`
	ClientSecret *string `json:"client_secret"`
	Current      *string `json:"current"`
}

type changeRequest struct {
	Current *string `json:"current"`
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const base = "/api/workspaces/{workspace}/directory"
	mux.Handle("GET "+base, guarded(accounts, s.status))
	mux.Handle("POST "+base+"/google/start", guarded(accounts, func(w http.ResponseWriter, r *http.Request) { s.start(w, r, accounts) }))
	mux.Handle("DELETE "+base, guarded(accounts, s.disconnect))
	mux.HandleFunc(CallbackPath, func(w http.ResponseWriter, r *http.Request) { s.callback(w, r, accounts) })
}

func guarded(accounts *auth.Service, next http.HandlerFunc) http.Handler {
	admin := accounts.RequireAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, bearer := auth.BearerToken(r); bearer {
			apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "change the directory connection with a browser session")
			return
		}
		next(w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		admin.ServeHTTP(w, r)
	})
}

func workspaceOf(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("workspace"), 10, 64)
	return id
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotAdmin):
		apierr.Write(w, http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	case errors.Is(err, ErrInvalid):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeDirectoryInvalid, "the client ID or secret isn't valid")
	case errors.Is(err, ErrChanged):
		apierr.Write(w, http.StatusConflict, apierr.CodeDirectoryChanged, "the directory connection changed since it was read")
	case errors.Is(err, ErrNeedsPublicURL):
		apierr.Write(w, http.StatusConflict, apierr.CodeDirectoryNeedsPublicURL, "connecting needs the server's public https address")
	case errors.Is(err, ErrConsentState):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeDirectoryConsentState, "this connection attempt expired or is invalid")
	case errors.Is(err, ErrConsentRefused):
		apierr.Write(w, http.StatusBadGateway, apierr.CodeDirectoryConsentRefused, "the provider did not connect the workspace")
	case errors.Is(err, ErrBusy):
		apierr.Write(w, http.StatusTooManyRequests, apierr.CodeDirectoryConsentState, "a connection attempt is already in progress or the server is busy; try again")
	default:
		if r.Context().Err() == nil {
			slog.ErrorContext(r.Context(), "directory: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		}
		apierr.Internal(w)
	}
}

func (s *Service) status(w http.ResponseWriter, r *http.Request) {
	st, err := s.Status(r.Context(), workspaceOf(r))
	if err != nil {
		fail(w, r, err)
		return
	}
	reply(w, http.StatusOK, st)
}

func (s *Service) start(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	var body startRequest
	if !apierr.ReadJSON(w, r, &body, bodyLimit) {
		return
	}
	if body.ClientID == nil || body.ClientSecret == nil || body.Current == nil || len(*body.Current) > maxIDLength {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "the client ID, the client secret and the current connection are required")
		return
	}
	session, ok, err := accounts.SessionID(r)
	if err != nil {
		fail(w, r, err)
		return
	}
	if !ok {
		fail(w, r, ErrConsentState)
		return
	}
	u, _ := auth.UserFrom(r.Context())
	actor := Actor{Workspace: workspaceOf(r), User: u.ID, Session: session}
	consent, state, err := s.Start(r.Context(), actor, Credentials{ClientID: *body.ClientID, ClientSecret: Secret(*body.ClientSecret)}, *body.Current)
	if err != nil {
		fail(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: state, MaxAge: int(consentTTL.Seconds()), Path: CallbackPath,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
	reply(w, http.StatusOK, Started{URL: consent})
}

func (s *Service) disconnect(w http.ResponseWriter, r *http.Request) {
	var body changeRequest
	if !apierr.ReadJSON(w, r, &body, bodyLimit) {
		return
	}
	if body.Current == nil || len(*body.Current) > maxIDLength {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "the current connection is required")
		return
	}
	u, _ := auth.UserFrom(r.Context())
	if err := s.Disconnect(r.Context(), workspaceOf(r), u.ID, *body.Current); err != nil {
		fail(w, r, err)
		return
	}
	st, err := s.Status(r.Context(), workspaceOf(r))
	if err != nil {
		fail(w, r, err)
		return
	}
	reply(w, http.StatusOK, st)
}

var callbackPage = template.Must(template.New("directory").Parse(`<!doctype html>
<html lang="{{.Lang}}"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title><main><h1>{{.Title}}</h1>
{{if .Code}}<form method="post" action="` + CallbackPath + `">
<input type="hidden" name="code" value="{{.Code}}">
<input type="hidden" name="state" value="{{.State}}">
<button type="submit">{{.Button}}</button></form>
{{else}}<p><a href="{{.Home}}">{{.Button}}</a></p>{{end}}
</main></html>`))

var pageLanguages = language.NewMatcher([]language.Tag{language.English, language.BrazilianPortuguese})

var crossOrigin = http.NewCrossOriginProtection()

type callbackView struct{ Lang, Title, Button, Code, State, Home string }

func (s *Service) callback(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	finish := r.Method == http.MethodPost
	values := r.URL.Query()
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		if crossOrigin.Check(r) != nil {
			apierr.Write(w, http.StatusForbidden, apierr.CodeCrossOrigin, "cross-origin request refused")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, formLimit)
		if err := r.ParseForm(); err != nil {
			fail(w, r, ErrConsentState)
			return
		}
		values = r.PostForm
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	state, code := values.Get("state"), values.Get("code")
	cookie, err := r.Cookie(cookieName)
	if err != nil || state == "" || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) != 1 {
		fail(w, r, ErrConsentState)
		return
	}
	user, ok, err := accounts.PublicationUser(r)
	if err != nil || !ok {
		fail(w, r, ErrConsentState)
		return
	}
	session, ok, err := accounts.SessionID(r)
	if err != nil || !ok {
		fail(w, r, ErrConsentState)
		return
	}
	workspace, ok := s.Pending(state, user.ID, session)
	if !ok {
		fail(w, r, ErrConsentState)
		return
	}
	if code == "" || len(code) > 4096 || values.Has("error") {
		fail(w, r, ErrConsentRefused)
		return
	}
	view := callbackView{Lang: "en", Title: "Connect the directory", Button: "Finish connecting", Code: code, State: state}
	locale, _ := accounts.UserLocale(r.Context(), user.ID)
	pt := false
	if _, index := language.MatchStrings(pageLanguages, locale, r.Header.Get("Accept-Language")); index == 1 {
		pt = true
		view.Lang, view.Title, view.Button = "pt-BR", "Conectar o diretório", "Concluir conexão"
	}
	if finish {
		if workspace, err = s.Finish(r.Context(), state, user.ID, session, code); err != nil {
			fail(w, r, err)
			return
		}
		view.Code, view.State = "", ""
		view.Home = "/w/" + strconv.FormatInt(workspace, 10) + "/admin/members"
		view.Title, view.Button = "Directory connected", "Return to the workspace"
		if pt {
			view.Title, view.Button = "Diretório conectado", "Voltar ao espaço de trabalho"
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = callbackPage.Execute(w, view)
}
