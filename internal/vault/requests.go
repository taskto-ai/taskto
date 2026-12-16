package vault

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/integrations"
	"taskto.ai/taskto/internal/serverkey"
)

type Prompt struct {
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	Where   string `json:"where_to_get"`
}

type Card struct {
	Prompt
	ID string `json:"id"`
}

type pending struct {
	card     Card
	owner    conversations.Principal
	ctx      context.Context
	done     chan struct{}
	mu       sync.Mutex
	answered bool
	saved    bool
}

type Requests struct{ active sync.Map }

func hint(text string) bool {
	return len(text) <= 240 && strings.TrimSpace(text) != "" && strings.IndexFunc(text, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func (requests *Requests) Ask(ctx context.Context, db *sql.DB, workspace, user, id int64, prompt Prompt) bool {
	if !validLabel(prompt.Name) || !hint(prompt.Purpose) || !hint(prompt.Where) {
		return false
	}
	owner, err := conversations.PrivatePrincipalOf(ctx, db, id)
	if err != nil || owner.Workspace != workspace || owner.User != user {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	p := &pending{card: Card{Prompt: prompt, ID: rand.Text()}, owner: owner, ctx: ctx, done: make(chan struct{})}
	if _, loaded := requests.active.LoadOrStore(id, p); loaded {
		return false
	}
	defer requests.active.Delete(id)
	return p.wait()
}

func (p *pending) wait() bool {
	select {
	case <-p.done:
	case <-p.ctx.Done():
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answered = true
	return p.saved
}

func (p *pending) current(ctx context.Context, q conversations.Querier) bool {
	owner, err := conversations.PrivatePrincipalOf(ctx, q, p.owner.Conversation)
	return err == nil && owner == p.owner && p.ctx.Err() == nil
}

func (requests *Requests) Routes(mux *http.ServeMux, accounts *auth.Service, db *sql.DB, key *serverkey.Key) {
	const path = "/api/workspaces/{workspace}/conversations/{conversation}/key-request"
	s := store{db: db, accounts: accounts, key: key}
	handle := accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id, _ := strconv.ParseInt(r.PathValue("conversation"), 10, 64)
		m, _ := auth.MembershipFrom(r.Context())
		u, _ := auth.UserFrom(r.Context())
		v, _ := requests.active.Load(id)
		p, _ := v.(*pending)
		if p == nil || p.owner.Workspace != m.WorkspaceID || p.owner.User != u.ID || !p.current(r.Context(), db) {
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusNoContent)
			} else {
				expired(w)
			}
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(p.card)
			return
		}
		var req struct {
			ID     string              `json:"id"`
			Cancel bool                `json:"cancel"`
			Value  integrations.Secret `json:"value"`
		}
		if !apierr.ReadJSON(w, r, &req, 100<<10) {
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.answered || req.ID != p.card.ID {
			expired(w)
			return
		}
		ok := s.write(w, r, func(ctx context.Context, tx *sql.Tx, workspace, user int64) error {
			if !p.current(ctx, tx) || user != p.owner.User || workspace != p.owner.Workspace {
				return apierr.New(http.StatusNotFound, apierr.CodeConversationNotFound, "request ended")
			}
			if req.Cancel {
				return nil
			}
			if s.key == nil || invalidKey(p.card.Name, req.Value) {
				return apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, "invalid key")
			}
			return s.save(ctx, tx, workspace, user, p.card.Name, req.Value)
		})
		if ok {
			p.answered = true
			p.saved = !req.Cancel
			close(p.done)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	mux.Handle("GET "+path, handle)
	mux.Handle("POST "+path, handle)
}

func expired(w http.ResponseWriter) {
	apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, "request ended")
}
