package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/linkpreview"
	"taskto.ai/taskto/internal/ratelimit"
)

const (
	linkPreviewPerMinute = 120
	linkPreviewRetry     = "5"
)

func orLinkPreview(svc *linkpreview.Service) *linkpreview.Service {
	if svc != nil {
		return svc
	}
	return linkpreview.New(linkpreview.Options{Policy: egress.MustParse("public")})
}

type linkPreviewRoutes struct {
	svc     *linkpreview.Service
	limiter *ratelimit.Limiter
}

func linkPreviewRoutesOn(mux *http.ServeMux, accounts *auth.Service, svc *linkpreview.Service, now func() time.Time) {
	r := &linkPreviewRoutes{svc: svc, limiter: ratelimit.New(linkPreviewPerMinute, time.Minute, now)}
	mux.Handle("GET /api/workspaces/{workspace}/link-preview", accounts.RequireMember(http.HandlerFunc(r.card)))
	mux.Handle("GET /api/workspaces/{workspace}/link-preview/image", accounts.RequireMember(http.HandlerFunc(r.image)))
}

func (r *linkPreviewRoutes) admit(w http.ResponseWriter, req *http.Request) (string, bool) {
	user, ok := auth.UserFrom(req.Context())
	if !ok {
		apierr.Internal(w)
		return "", false
	}
	if allowed, wait := r.limiter.Take(strconv.FormatInt(user.ID, 10)); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		apierr.Write(w, http.StatusTooManyRequests, apierr.CodeLinkPreviewRate, "too many previews: try again in a little while")
		return "", false
	}
	return req.URL.Query().Get("url"), true
}

func (r *linkPreviewRoutes) card(w http.ResponseWriter, req *http.Request) {
	raw, ok := r.admit(w, req)
	if !ok {
		return
	}
	card, err := r.svc.Card(req.Context(), raw)
	if err != nil {
		linkPreviewFail(w, req, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, max-age=600")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_ = json.NewEncoder(w).Encode(card)
}

func (r *linkPreviewRoutes) image(w http.ResponseWriter, req *http.Request) {
	raw, ok := r.admit(w, req)
	if !ok {
		return
	}
	image, err := r.svc.Image(req.Context(), raw)
	if err != nil {
		linkPreviewFail(w, req, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", image.ContentType)
	h.Set("Content-Length", strconv.Itoa(len(image.Data)))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(image.Data)
}

func linkPreviewFail(w http.ResponseWriter, req *http.Request, err error) {
	switch {
	case errors.Is(err, linkpreview.ErrBadURL):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeLinkPreviewURL, "this isn't a link that can be previewed")
	case errors.Is(err, linkpreview.ErrRefused):
		apierr.Write(w, http.StatusUnprocessableEntity, apierr.CodeLinkPreviewRefused, "the server isn't allowed to reach this address")
	case errors.Is(err, linkpreview.ErrTooLarge):
		apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodeLinkPreviewTooLarge, "the page or picture is too large to preview")
	case errors.Is(err, linkpreview.ErrNotPicture):
		apierr.Write(w, http.StatusUnsupportedMediaType, apierr.CodeLinkPreviewNotPicture, "this isn't a picture the server shows")
	case errors.Is(err, linkpreview.ErrBusy):
		w.Header().Set("Retry-After", linkPreviewRetry)
		apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeLinkPreviewBusy, "the server is busy with other previews: try again in a moment")
	case errors.Is(err, linkpreview.ErrUnavailable):
		apierr.Write(w, http.StatusBadGateway, apierr.CodeLinkPreviewUnavailable, "the page or picture can't be read")
	default:
		if req.Context().Err() == nil {
			slog.ErrorContext(req.Context(), "link preview: request failed", "path", req.URL.Path, "err", err)
		}
		apierr.Internal(w)
	}
}
