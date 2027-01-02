package waiting

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const (
	KindPermission        = "permission"
	KindChildQuestion     = "child_question"
	KindAssistantRequest  = "assistant_request"
	KindRoutineAcceptance = "routine_acceptance"
	KindSuggestion        = "suggestion"
	KindBrowser           = "browser"
	KindRoutinePermission = "routine_permission"
	KindRoutineContinue   = "routine_continue"
	KindMemory            = "memory"
)

type Target struct {
	Section string `json:"section"`
	Item    string `json:"item,omitempty"`
}

type Item struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Title     string     `json:"title"`
	CreatedAt string     `json:"created_at,omitempty"`
	Count     int        `json:"count"`
	Since     *time.Time `json:"since"`
	Until     *time.Time `json:"until"`
	Target    Target     `json:"target"`
}

type Unread struct {
	Kind      string  `json:"kind"`
	Title     string  `json:"title,omitempty"`
	CreatedAt string  `json:"created_at,omitempty"`
	Computer  string  `json:"computer,omitempty"`
	Target    *Target `json:"target,omitempty"`
}

type List struct {
	Items  []Item   `json:"items" apitypes:"nonnull"`
	Unread []Unread `json:"unread" apitypes:"nonnull"`
}

type Source struct {
	Kind string
	Read func(ctx context.Context, workspace, user int64) (List, error)
}

const sourceWait = 5 * time.Second

type Service struct {
	sources    []Source
	sourceWait time.Duration
}

func New(sources ...Source) *Service { return &Service{sources: sources, sourceWait: sourceWait} }

func Chat(id int64) Target {
	return Target{Section: "conversations", Item: strconv.FormatInt(id, 10)}
}

func Routine(id int64) Target {
	return Target{Section: "conversations", Item: "routines:" + strconv.FormatInt(id, 10)}
}

func ItemID(kind string, id int64) string { return kind + ":" + strconv.FormatInt(id, 10) }

func Milliseconds(at int64) *time.Time {
	if at <= 0 {
		return nil
	}
	t := time.UnixMilli(at).UTC()
	return &t
}

func (s *Service) List(ctx context.Context, workspace, user int64) (List, error) {
	found := make([]List, len(s.sources))
	var wg sync.WaitGroup
	for i, source := range s.sources {
		wg.Go(func() { found[i] = s.read(ctx, source, workspace, user) })
	}
	wg.Wait()
	if ctx.Err() != nil {
		return List{}, ctx.Err()
	}
	out := List{Items: []Item{}, Unread: []Unread{}}
	for _, part := range found {
		out.Items = append(out.Items, part.Items...)
		out.Unread = append(out.Unread, part.Unread...)
	}
	slices.SortStableFunc(out.Items, soonestFirst)
	return out, nil
}

func (s *Service) read(ctx context.Context, source Source, workspace, user int64) List {
	ctx, cancel := context.WithTimeout(ctx, s.sourceWait)
	defer cancel()
	found, err := source.Read(ctx, workspace, user)
	if err != nil {
		slog.WarnContext(ctx, "waiting: a source could not be read", "kind", source.Kind, "workspace", workspace, "err", err)
		return List{Unread: []Unread{{Kind: source.Kind}}}
	}
	return found
}

func soonestFirst(a, b Item) int {
	return cmp.Or(compareTimes(a.Until, b.Until), compareTimes(a.Since, b.Since), cmp.Compare(a.ID, b.ID))
}

func compareTimes(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return a.Compare(*b)
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	mux.Handle("GET /api/workspaces/{workspace}/waiting", accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		m, _ := auth.MembershipFrom(r.Context())
		list, err := s.List(r.Context(), m.WorkspaceID, u.ID)
		if err != nil {
			apierr.Internal(w)
			return
		}
		stillMember := accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { write(w, list) }))
		stillMember.ServeHTTP(w, r)
	})))
}

func write(w http.ResponseWriter, list List) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(list)
}
