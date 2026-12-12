package providers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/ratelimit"
)

const (
	listingsPerWindow = 20
	listingWindow     = time.Minute
)

type lister struct {
	limit   *ratelimit.Limiter
	pending atomic.Bool
}

func newLister(now func() time.Time) *lister {
	return &lister{limit: ratelimit.New(listingsPerWindow, listingWindow, now)}
}

func (s *Service) allowListing(w http.ResponseWriter, r *http.Request) bool {
	u, _ := auth.UserFrom(r.Context())
	ok, wait := s.lister.limit.Take(strconv.FormatInt(u.ID, 10))
	if !ok {
		seconds := int(wait.Seconds()) + 1
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		apierr.Write(w, http.StatusTooManyRequests, apierr.CodeProviderModelsRateLimited,
			"too many model listings: try again in a moment", apierr.Params{"seconds": seconds})
	}
	return ok
}

func (s *Service) handleListed(ownerOf func(*http.Request) owner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := accountID(w, r)
		if !ok {
			return
		}
		if _, err := s.store.account(r.Context(), ownerOf(r), id); err != nil {
			fail(w, r, err)
			return
		}
		list, err := s.store.listed(r.Context(), id)
		if err != nil {
			serverError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	}
}

func (s *Service) handleRefreshListed(ownerOf func(*http.Request) owner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := accountID(w, r)
		if !ok || !s.allowListing(w, r) {
			return
		}
		rec, ep, err := s.store.endpoint(r.Context(), ownerOf(r), id)
		if err != nil {
			fail(w, r, err)
			return
		}
		list, err := s.refreshListed(r.Context(), rec, ep)
		if err != nil {
			fail(w, r, err)
			return
		}
		s.changed(r)
		writeJSON(w, http.StatusOK, list)
	}
}

type previewRequest struct {
	BaseURL string  `json:"base_url"`
	APIKey  *string `json:"api_key"`
}

func (s *Service) handlePreviewListed(ownerOf func(*http.Request) owner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req previewRequest
		if !apierr.ReadJSON(w, r, &req, maxBody) || !s.allowListing(w, r) {
			return
		}
		baseURL, key, err := CheckEndpoint(req.BaseURL, req.APIKey, req.APIKey != nil)
		if err != nil {
			fail(w, r, err)
			return
		}
		o := ownerOf(r)
		if err := s.checkEgress(r.Context(), o, baseURL); err != nil {
			fail(w, r, err)
			return
		}
		models, bad := fetchModels(r.Context(), s.client(o), Endpoint{BaseURL: baseURL, APIKey: deref(key)})
		if bad != nil {
			apierr.WriteError(w, bad)
			return
		}
		writeJSON(w, http.StatusOK, ModelList{Models: capped(models)})
	}
}

func (s *Service) refreshListed(ctx context.Context, rec record, ep Endpoint) (ModelList, error) {
	models, bad := fetchModels(ctx, s.client(rec.owner), ep)
	if bad != nil {
		slog.InfoContext(ctx, "provider account's models not listed", "account", rec.ID, "provider", rec.Provider, "code", bad.Code)
		return ModelList{}, errors.Join(bad, s.store.triedListing(ctx, rec))
	}
	return s.store.saveListed(ctx, rec, capped(models))
}

func (s *Service) listFresh(ctx context.Context, o owner, id int64) error {
	rec, ep, err := s.store.endpoint(ctx, o, id)
	if err != nil {
		return err
	}
	_, err = s.refreshListed(ctx, rec, ep)
	return err
}

func (s *Service) listOnSave(r *http.Request, rec record) {
	if err := s.listFresh(r.Context(), rec.owner, rec.ID); err != nil {
		var bad *apierr.Error
		if !errors.As(err, &bad) {
			slog.InfoContext(r.Context(), "providers: listing a saved account's models", "account", rec.ID, "err", err)
		}
		return
	}
	s.changed(r)
}

func (s *Service) RefreshStale(ctx context.Context) error {
	recs, err := s.store.staleListed(ctx, s.store.now().Add(-listedMaxAge))
	if err != nil {
		return err
	}
	for _, rec := range recs {
		if err := s.listFresh(ctx, rec.owner, rec.ID); err == nil {
			s.lister.pending.Store(true)
		}
	}
	if s.feed == nil || !s.lister.pending.Swap(false) {
		return nil
	}
	if err := s.feed.Sync(ctx); err != nil {
		s.lister.pending.Store(true)
		return err
	}
	return nil
}

func (s *Service) Start(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(refreshPeriod)
		defer t.Stop()
		for {
			if err := s.RefreshStale(ctx); err != nil && ctx.Err() == nil {
				slog.ErrorContext(ctx, "providers: refreshing the endpoints' model lists", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
