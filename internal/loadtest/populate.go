package loadtest

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
)

type Actor struct {
	ID     int64
	Client *Client
}

type World struct {
	Admin     *Client
	Workspace int64
	Plan      Plan
	Users     []*Actor
	Spaces    []int64
	Probe     *Probe
	Docs      int
}

type me struct {
	User struct {
		ID int64 `json:"id"`
	} `json:"user"`
	Workspaces []struct {
		ID   int64  `json:"id"`
		Role string `json:"role"`
	} `json:"workspaces"`
}

type created struct {
	ID    int64  `json:"id"`
	Token string `json:"token"`
}

func syntheticName(name string) string {
	if strings.HasPrefix(name, "Load") {
		return name
	}
	return "Load " + name
}

func randomHex(n int) string {
	raw := make([]byte, n)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

func each(ctx context.Context, n, workers int, fn func(i int) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		first error
	)
	next := make(chan int)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				if err := fn(i); err != nil {
					mu.Lock()
					first = errors.Join(first, err)
					mu.Unlock()
					cancel()
				}
			}
		}()
	}
loop:
	for i := range n {
		select {
		case next <- i:
		case <-ctx.Done():
			break loop
		}
	}
	close(next)
	wg.Wait()
	return first
}

func SetupOwner(ctx context.Context, admin *Client, token string) (string, string, error) {
	email, password := "load-owner-"+randomHex(4)+"@load.invalid", randomHex(16)
	var owner me
	reply := admin.Do(ctx, "POST", "/api/setup", map[string]string{
		"email": email, "name": "Load Owner", "password": password, "workspace_name": "Load", "setup_token": token,
	}, &owner)
	if !reply.OK() {
		return "", "", reply.Err("setup")
	}
	return email, password, nil
}

func Login(ctx context.Context, admin *Client, email, password string, workspace int64) (int64, error) {
	var owner me
	if reply := admin.Do(ctx, "POST", "/api/login", map[string]string{"email": email, "password": password}, &owner); !reply.OK() {
		return 0, reply.Err("login")
	}
	for _, w := range owner.Workspaces {
		if w.Role == "admin" && (workspace == 0 || w.ID == workspace) {
			return w.ID, nil
		}
	}
	return 0, errors.New("the credential is not an admin of the workspace")
}

func (w *World) path(parts ...any) string {
	return fmt.Sprintf("/api/workspaces/%d%s", w.Workspace, fmt.Sprint(parts...))
}

func (w *World) addUser(ctx context.Context, name string) (*Actor, error) {
	email := "load-" + randomHex(6) + "@load.invalid"
	var invite created
	if reply := w.Admin.Do(ctx, "POST", w.path("/invites"), map[string]any{"email": email, "role": "member", "send_email": false}, &invite); !reply.OK() {
		return nil, reply.Err("invite")
	}
	client := w.Admin.Fork()
	var joined me
	body := map[string]string{"token": invite.Token, "name": syntheticName(name), "password": randomHex(16)}
	if reply := client.Do(ctx, "POST", "/api/invites/accept", body, &joined); !reply.OK() {
		return nil, reply.Err("accept")
	}
	return &Actor{ID: joined.User.ID, Client: client}, nil
}

func (w *World) addSpace(ctx context.Context, name string) (int64, error) {
	var space created
	if reply := w.Admin.Do(ctx, "POST", w.path("/spaces"), map[string]string{"name": syntheticName(name)}, &space); !reply.OK() {
		return 0, reply.Err("space")
	}
	return space.ID, nil
}

func (w *World) addMember(ctx context.Context, space, user int64, role string) error {
	reply := w.Admin.Do(ctx, "POST", w.path("/spaces/", space, "/members"), map[string]any{"user_id": user, "role": role}, nil)
	if !reply.OK() {
		return reply.Err("member")
	}
	return nil
}

func (w *World) putDoc(ctx context.Context, c *Client, space int64, path, content string) Reply {
	return c.Do(ctx, "PUT", w.path("/spaces/", space, "/docs/", path), map[string]string{"content": content}, nil)
}

func (w *World) putFile(ctx context.Context, c *Client, space int64, path string, content []byte) Reply {
	return c.Do(ctx, "PUT", w.path("/spaces/", space, "/docs/", path), map[string]string{"content_base64": base64.StdEncoding.EncodeToString(content)}, nil)
}

func Populate(ctx context.Context, admin *Client, workspace int64, plan Plan, seed uint64) (*World, error) {
	w := &World{Admin: admin, Workspace: workspace, Plan: plan, Users: make([]*Actor, len(plan.Users)), Spaces: make([]int64, len(plan.Spaces))}
	if err := each(ctx, len(plan.Users), 4, func(i int) (err error) {
		w.Users[i], err = w.addUser(ctx, plan.Users[i])
		return err
	}); err != nil {
		return nil, err
	}
	err := each(ctx, len(plan.Spaces), 8, func(i int) error {
		sp := plan.Spaces[i]
		id, err := w.addSpace(ctx, sp.Name)
		if err != nil {
			return err
		}
		w.Spaces[i] = id
		for _, m := range sp.Members {
			if err := w.addMember(ctx, id, w.Users[m.User].ID, m.Role); err != nil {
				return err
			}
		}
		for _, d := range sp.Docs {
			if reply := w.putDoc(ctx, admin, id, d.Path, d.Body()); !reply.OK() {
				return reply.Err("document")
			}
		}
		for _, b := range sp.Boards {
			var board created
			if reply := admin.Do(ctx, "POST", w.path("/spaces/", id, "/boards"), map[string]string{"name": syntheticName(b.Name)}, &board); !reply.OK() {
				return reply.Err("board")
			}
			for _, title := range b.Cards {
				if reply := admin.Do(ctx, "POST", w.path("/spaces/", id, "/boards/", board.ID, "/cards"), map[string]string{"title": title}, nil); !reply.OK() {
					return reply.Err("card")
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, sp := range plan.Spaces {
		w.Docs += len(sp.Docs)
	}
	return w, nil
}
