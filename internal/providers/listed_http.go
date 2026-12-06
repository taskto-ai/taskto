package providers

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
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
	limit *ratelimit.Limiter

	mu        sync.Mutex
	attempted map[int64]time.Time
}

func newLister(now func() time.Time) *lister {
	return &lister{limit: ratelimit.New(listingsPerWindow, listingWindow, now), attempted: map[int64]time.Time{}}
}

func (s *Service) allowListing(w http.ResponseWriter, r *http.Request) bool {
	u, _ := auth.UserFrom(r.Context())
	ok, wait := s.lister.limit.Take(strconv.FormatInt(u.ID, 10))
	if !ok {
		seconds := int(wait.Seconds()) + 1
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		writeError(w, http.StatusTooManyRequests, apierr.CodeProviderModelsRateLimited,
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
		if !readJSON(w, r, &req) || !s.allowListing(w, r) {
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
		writeJSON(w, http.StatusOK, ModelList{Models: models})
	}
}

func (s *Service) refreshListed(ctx context.Context, rec record, ep Endpoint) (ModelList, error) {
	s.lister.mu.Lock()
	s.lister.attempted[rec.ID] = s.store.now()
	s.lister.mu.Unlock()
	models, bad := fetchModels(ctx, s.client(rec.owner), ep)
	if bad != nil {
		slog.InfoContext(ctx, "provider account's models not listed", "account", rec.ID, "provider", rec.Provider, "code", bad.Code)
		return ModelList{}, bad
	}
	return s.store.saveListed(ctx, rec, models)
}

func (s *Service) listOnSave(ctx context.Context, rec record) {
	_, ep, err := s.store.endpoint(ctx, rec.owner, rec.ID)
	if err == nil {
		_, err = s.refreshListed(ctx, rec, ep)
	}
	if err != nil {
		slog.InfoContext(ctx, "providers: listing a saved account's models", "account", rec.ID, "err", err)
	}
}

func (s *Service) RefreshStale(ctx context.Context) error {
	now := s.store.now()
	recs, err := s.store.staleListed(ctx, now.Add(-listedMaxAge))
	if err != nil {
		return err
	}
	saved := false
	for _, rec := range recs {
		s.lister.mu.Lock()
		last, tried := s.lister.attempted[rec.ID]
		s.lister.mu.Unlock()
		if tried && now.Sub(last) < listedMaxAge {
			continue
		}
		_, ep, err := s.store.endpoint(ctx, rec.owner, rec.ID)
		if err != nil {
			continue
		}
		if _, err := s.refreshListed(ctx, rec, ep); err == nil {
			saved = true
		}
	}
	if saved && s.feed != nil {
		return s.feed.Sync(ctx)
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
