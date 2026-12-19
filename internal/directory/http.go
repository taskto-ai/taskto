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

var errCrossOrigin = errors.New("the request is cross-origin")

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
		apierr.Write(w, http.StatusTooManyRequests, apierr.CodeDirectoryBusy, "too many connection attempts; try again in a few minutes")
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
	setStateCookie(w, state, int(consentTTL.Seconds()))
	reply(w, http.StatusOK, Started{URL: consent})
}

func setStateCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: value, MaxAge: maxAge, Path: CallbackPath,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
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
<title>{{.Title}}</title><main data-code="{{.Code}}"><h1>{{.Title}}</h1>
{{if .Message}}<p>{{.Message}}</p>{{end}}
{{if .Authorization}}<form method="post" action="` + CallbackPath + `">
<input type="hidden" name="code" value="{{.Authorization}}">
<input type="hidden" name="state" value="{{.State}}">
<button type="submit">{{.Button}}</button></form>
{{else}}<p><a href="{{.Home}}">{{.Button}}</a></p>{{end}}
</main></html>`))

var pageLanguages = language.NewMatcher([]language.Tag{language.English, language.BrazilianPortuguese})

var crossOrigin = http.NewCrossOriginProtection()

type callbackView struct{ Lang, Title, Message, Button, Code, Authorization, State, Home string }

type pageText struct{ en, pt string }

func (t pageText) in(pt bool) string {
	if pt {
		return t.pt
	}
	return t.en
}

var (
	textConnectTitle = pageText{"Connect the directory", "Conectar o diretório"}
	textConnectGo    = pageText{"Finish connecting", "Concluir conexão"}
	textDoneTitle    = pageText{"Directory connected", "Diretório conectado"}
	textDoneGo       = pageText{"Return to the workspace", "Voltar ao espaço de trabalho"}
	textFailedTitle  = pageText{"The directory was not connected", "O diretório não foi conectado"}
	textFailedGo     = pageText{"Back to taskto.ai", "Voltar ao taskto.ai"}
)

var failureTexts = map[apierr.Code]pageText{
	apierr.CodeDirectoryConsentState: {"This connection attempt expired, isn’t yours or was already used. Start again from Settings, Members.",
		"Esta tentativa de conexão expirou, não é sua ou já foi usada. Comece de novo em Configurações, Membros."},
	apierr.CodeDirectoryConsentRefused: {"Google didn’t connect the workspace. Check the client, its consent screen and that the Admin SDK API is enabled, then start again.",
		"O Google não conectou o espaço de trabalho. Confira o cliente, a tela de consentimento e se a API Admin SDK está ativada, e comece de novo."},
	apierr.CodeDirectoryNeedsPublicURL: {"Connecting needs this server’s public https address to be set, so Google can send you back.",
		"Conectar exige que o endereço público https deste servidor esteja definido, para o Google poder trazer você de volta."},
	apierr.CodeDirectoryChanged: {"The directory connection changed while you were connecting. Check Settings, Members and start again.",
		"A conexão do diretório mudou enquanto você conectava. Confira Configurações, Membros e comece de novo."},
	apierr.CodeDirectoryBusy: {"Too many connection attempts are in progress. Wait a few minutes and start again.",
		"Há tentativas de conexão demais em andamento. Espere alguns minutos e comece de novo."},
	apierr.CodeAdminOnly: {"Only an admin of the workspace can connect its directory.",
		"Só um administrador do espaço de trabalho pode conectar o diretório."},
	apierr.CodeCrossOrigin: {"This request didn’t come from this site. Start again from Settings, Members.",
		"Esta solicitação não veio deste site. Comece de novo em Configurações, Membros."},
	apierr.CodeInternal: {"Something went wrong on the server. Start again, and tell the server’s operator if it happens again.",
		"Algo deu errado no servidor. Comece de novo e avise quem administra o servidor se acontecer outra vez."},
}

func failureOf(err error) (int, apierr.Code) {
	switch {
	case errors.Is(err, ErrNotAdmin):
		return http.StatusForbidden, apierr.CodeAdminOnly
	case errors.Is(err, ErrChanged):
		return http.StatusConflict, apierr.CodeDirectoryChanged
	case errors.Is(err, ErrNeedsPublicURL):
		return http.StatusConflict, apierr.CodeDirectoryNeedsPublicURL
	case errors.Is(err, ErrConsentState):
		return http.StatusBadRequest, apierr.CodeDirectoryConsentState
	case errors.Is(err, ErrConsentRefused), errors.Is(err, ErrInvalid):
		return http.StatusBadGateway, apierr.CodeDirectoryConsentRefused
	case errors.Is(err, ErrBusy):
		return http.StatusTooManyRequests, apierr.CodeDirectoryBusy
	case errors.Is(err, errCrossOrigin):
		return http.StatusForbidden, apierr.CodeCrossOrigin
	}
	return http.StatusInternalServerError, apierr.CodeInternal
}

func (s *Service) callbackLanguage(r *http.Request, accounts *auth.Service, userID int64) bool {
	locale := ""
	if userID != 0 {
		locale, _ = accounts.UserLocale(r.Context(), userID)
	}
	_, index := language.MatchStrings(pageLanguages, locale, r.Header.Get("Accept-Language"))
	return index == 1
}

func (s *Service) callbackFailure(w http.ResponseWriter, r *http.Request, accounts *auth.Service, userID int64, err error) {
	status, code := failureOf(err)
	if status == http.StatusInternalServerError && r.Context().Err() == nil {
		slog.ErrorContext(r.Context(), "directory: the callback failed", "method", r.Method, "err", err)
	}
	pt := s.callbackLanguage(r, accounts, userID)
	view := callbackView{Lang: "en", Title: textFailedTitle.in(pt), Message: failureTexts[code].in(pt), Button: textFailedGo.in(pt), Code: string(code), Home: "/"}
	if pt {
		view.Lang = "pt-BR"
	}
	if !errors.Is(err, errCrossOrigin) {
		setStateCookie(w, "", -1)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = callbackPage.Execute(w, view)
}

func (s *Service) callback(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	finish := r.Method == http.MethodPost
	values := r.URL.Query()
	var userID int64
	if user, ok, err := accounts.PublicationUser(r); err == nil && ok {
		userID = user.ID
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		if crossOrigin.Check(r) != nil {
			s.callbackFailure(w, r, accounts, userID, errCrossOrigin)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, formLimit)
		if err := r.ParseForm(); err != nil {
			s.callbackFailure(w, r, accounts, userID, ErrConsentState)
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
		s.callbackFailure(w, r, accounts, userID, ErrConsentState)
		return
	}
	if userID == 0 {
		s.callbackFailure(w, r, accounts, userID, ErrConsentState)
		return
	}
	session, ok, err := accounts.SessionID(r)
	if err != nil || !ok {
		s.callbackFailure(w, r, accounts, userID, ErrConsentState)
		return
	}
	workspace, ok := s.Pending(state, userID, session)
	if !ok {
		s.callbackFailure(w, r, accounts, userID, ErrConsentState)
		return
	}
	if code == "" || len(code) > 4096 || values.Has("error") {
		s.callbackFailure(w, r, accounts, userID, ErrConsentRefused)
		return
	}
	pt := s.callbackLanguage(r, accounts, userID)
	view := callbackView{Lang: "en", Title: textConnectTitle.in(pt), Button: textConnectGo.in(pt), Authorization: code, State: state}
	if pt {
		view.Lang = "pt-BR"
	}
	if finish {
		if workspace, err = s.Finish(r.Context(), state, userID, session, code); err != nil {
			s.callbackFailure(w, r, accounts, userID, err)
			return
		}
		view.Authorization, view.State = "", ""
		view.Home = "/w/" + strconv.FormatInt(workspace, 10) + "/admin/members"
		view.Title, view.Button = textDoneTitle.in(pt), textDoneGo.in(pt)
		setStateCookie(w, "", -1)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = callbackPage.Execute(w, view)
}
