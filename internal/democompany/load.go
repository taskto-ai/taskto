package democompany

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

const signHere = "{{signature}}"

type Options struct {
	Base          string
	Today         time.Time
	SetupToken    string
	Invite        string
	RemoveInviter bool
	Passwords     map[string]string
	Gallery       fs.FS
	Progress      io.Writer
}

type Result struct {
	Workspace int64
	Docs      int
	Cards     int
	Records   int
}

type member struct {
	Person
	id     int64
	client *Client
}

type loader struct {
	*Company
	opts      Options
	base      string
	members   map[string]*member
	words     words
	spaceIDs  map[string]int64
	boards    map[string]int64
	appIDs    map[string]int64
	appSpaces map[string]int64
	inviter   int64
	result    Result
}

type identified struct {
	ID      int64 `json:"id"`
	Version int64 `json:"version"`
}

type account struct {
	User struct {
		ID int64 `json:"id"`
	} `json:"user"`
	Workspaces []workspace `json:"workspaces"`
}

type workspace struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

func Load(ctx context.Context, company *Company, opts Options) (Result, error) {
	l := &loader{
		Company: company, opts: opts,
		members:  map[string]*member{},
		spaceIDs: map[string]int64{}, boards: map[string]int64{}, appIDs: map[string]int64{}, appSpaces: map[string]int64{},
		words: words{today: opts.Today, people: map[string]person{}},
	}
	for _, p := range company.People {
		if opts.Passwords[p.Email] == "" {
			return Result{}, fmt.Errorf("no password for %s", p.Email)
		}
	}
	steps := []struct {
		name string
		run  func(context.Context) error
	}{
		{"the workspace", l.enter},
		{"the people", l.addPeople},
		{"the spaces", l.addSpaces},
		{"the documents", l.addDocs},
		{"the boards", l.addBoards},
		{"the apps", l.addApps},
		{"the skills", l.addSkills},
		{"the Home pages and routines", l.addPersonal},
		{"the first-run notices", l.clearNotices},
		{"a check of who can read what", l.checkHidden},
		{"the inviter's membership", l.removeInviter},
	}
	for _, step := range steps {
		if err := step.run(ctx); err != nil {
			return l.result, fmt.Errorf("%s: %w", step.name, err)
		}
		fmt.Fprintf(opts.Progress, "done: %s\n", step.name)
	}
	return l.result, nil
}

func (l *loader) presenter() *member { return l.members[l.Presenter] }

func (l *loader) space(key string) string {
	return fmt.Sprintf("%s/spaces/%d", l.base, l.spaceIDs[key])
}

func (l *loader) join(m *member, me account) {
	m.id = me.User.ID
	l.members[m.Key] = m
	l.words.people[m.Key] = person{id: m.id, name: m.Name}
}

func (l *loader) enter(ctx context.Context) error {
	client, err := NewClient(l.opts.Base)
	if err != nil {
		return err
	}
	p, _ := l.person(l.Presenter)
	m := &member{Person: p, client: client}
	if (l.opts.SetupToken == "") == (l.opts.Invite == "") {
		return errors.New("give a setup token for a new server, or an invitation for one that is in use, and not both")
	}
	var me account
	if l.opts.SetupToken != "" {
		err := client.call(ctx, "set up the server", http.MethodPost, "/api/setup", map[string]string{
			"email": p.Email, "name": p.Name, "password": l.opts.Passwords[p.Email],
			"workspace_name": l.Name, "setup_token": l.opts.SetupToken,
		}, &me)
		if err != nil {
			return err
		}
		l.join(m, me)
		l.enterWorkspace(me.Workspaces[0].ID)
		l.result.Workspace = me.Workspaces[0].ID
		return nil
	}
	me, joined, err := l.accept(ctx, client, p, l.opts.Invite)
	if err != nil {
		return err
	}
	l.join(m, me)
	l.enterWorkspace(joined.ID)
	if err := l.checkNew(ctx, joined); err != nil {
		return l.leave(ctx, joined, err)
	}
	l.result.Workspace = joined.ID
	return nil
}

func (l *loader) enterWorkspace(id int64) {
	l.base = fmt.Sprintf("/api/workspaces/%d", id)
}

func (l *loader) leave(ctx context.Context, joined workspace, reason error) error {
	m := l.presenter()
	path := fmt.Sprintf("%s/members/%d", l.base, m.id)
	if err := m.client.call(context.WithoutCancel(ctx), "leave the workspace", http.MethodDelete, path, nil, nil); err != nil {
		return fmt.Errorf("%w\nnothing was added to the workspace %q, but %s is still a member: remove them in its settings (%w)", reason, joined.Name, m.Email, err)
	}
	return fmt.Errorf("%w\nnothing was added to the workspace %q, and %s has left it again", reason, joined.Name, m.Email)
}

func (l *loader) accept(ctx context.Context, client *Client, p Person, token string) (account, workspace, error) {
	var before, after account
	login := map[string]string{"email": p.Email, "password": l.opts.Passwords[p.Email]}
	err := client.call(ctx, "sign in", http.MethodPost, "/api/login", login, &before)
	body := map[string]string{"token": token}
	if refused := (*APIError)(nil); errors.As(err, &refused) && refused.Status == http.StatusUnauthorized {
		body["name"], body["password"] = p.Name, l.opts.Passwords[p.Email]
	} else if err != nil {
		return after, workspace{}, fmt.Errorf("%s: %w", p.Email, err)
	}
	if err := client.call(ctx, "accept the invitation", http.MethodPost, "/api/invites/accept", body, &after); err != nil {
		return after, workspace{}, fmt.Errorf("%s: %w", p.Email, err)
	}
	old := map[int64]bool{}
	for _, w := range before.Workspaces {
		old[w.ID] = true
	}
	for _, w := range after.Workspaces {
		if !old[w.ID] {
			return after, w, nil
		}
	}
	return after, workspace{}, fmt.Errorf("%s: the invitation led to no new workspace", p.Email)
}

func (l *loader) checkNew(ctx context.Context, joined workspace) error {
	if joined.Name != l.Name {
		return fmt.Errorf("the invitation is to another workspace: make a new one named exactly %q", l.Name)
	}
	if joined.Role != "admin" {
		return errors.New("invite the presenter as an admin of the new workspace")
	}
	var found struct {
		Spaces []struct {
			Kind string `json:"kind"`
		} `json:"spaces"`
		Members []identified `json:"members"`
	}
	c := l.presenter().client
	if err := c.call(ctx, "list the spaces", http.MethodGet, l.base+"/spaces?all=true", nil, &found); err != nil {
		return err
	}
	for _, s := range found.Spaces {
		if s.Kind == "shared" {
			return errors.New("this workspace already has shared spaces: make a new, empty one for the demo company")
		}
	}
	if err := c.call(ctx, "list the members", http.MethodGet, l.base+"/members", nil, &found); err != nil {
		return err
	}
	if len(found.Members) > 2 {
		return errors.New("this workspace already has other members: make a new, empty one for the demo company")
	}
	for _, m := range found.Members {
		if m.ID != l.presenter().id {
			l.inviter = m.ID
		}
	}
	return nil
}

func (l *loader) addPeople(ctx context.Context) error {
	admin := l.presenter().client
	for _, p := range l.People {
		if p.Key != l.Presenter {
			var invite struct {
				Token string `json:"token"`
			}
			body := map[string]any{"email": p.Email, "role": p.Role, "send_email": false}
			if err := admin.call(ctx, "invite "+p.Email, http.MethodPost, l.base+"/invites", body, &invite); err != nil {
				return err
			}
			m := &member{Person: p, client: admin.fork()}
			me, _, err := l.accept(ctx, m.client, p, invite.Token)
			if err != nil {
				return err
			}
			l.join(m, me)
		}
		err := l.members[p.Key].client.call(ctx, "set the language of "+p.Email, http.MethodPatch, "/api/me", map[string]string{"locale": "en"}, nil)
		if err != nil {
			return err
		}
	}
	return nil
}

func (l *loader) addSpaces(ctx context.Context) error {
	c := l.presenter().client
	for _, s := range l.Spaces {
		var made identified
		if err := c.call(ctx, s.Name, http.MethodPost, l.base+"/spaces", map[string]string{"name": s.Name}, &made); err != nil {
			return err
		}
		l.spaceIDs[s.Key] = made.ID
		for _, p := range l.People {
			role, in := s.Members[p.Key]
			if !in || p.Key == l.Presenter {
				continue
			}
			body := map[string]any{"user_id": l.members[p.Key].id, "role": role}
			if err := c.call(ctx, s.Name+": add "+p.Key, http.MethodPost, l.space(s.Key)+"/members", body, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *loader) addDocs(ctx context.Context) error {
	for _, s := range l.Spaces {
		for _, d := range s.Docs {
			if err := l.addDoc(ctx, s, d); err != nil {
				return fmt.Errorf("%s/%s: %w", s.Key, d.File, err)
			}
			l.result.Docs++
		}
	}
	return nil
}

func (l *loader) addDoc(ctx context.Context, s Space, d Doc) error {
	raw, err := fs.ReadFile(l.files, path.Join(s.Key, "docs", d.File))
	if err != nil {
		return err
	}
	text, err := l.words.expand(string(raw))
	if err != nil {
		return err
	}
	name := d.Path
	if name == "" {
		name = d.File
	}
	if name, err = l.words.expand(name); err != nil {
		return err
	}
	body := map[string]string{"content": text}
	if !strings.HasSuffix(name, ".md") {
		body = map[string]string{"content_base64": base64.StdEncoding.EncodeToString([]byte(text))}
	}
	c := l.members[s.by(d.By)].client
	address := l.space(s.Key) + "/docs/" + docPath(name)
	if err := c.call(ctx, "save", http.MethodPut, address, body, nil); err != nil || !d.Pinned {
		return err
	}
	var saved struct {
		Identity string `json:"identity"`
	}
	if err := c.call(ctx, "read", http.MethodGet, address, nil, &saved); err != nil {
		return err
	}
	pin := url.Values{"path": {name}, "identity": {saved.Identity}}
	return c.call(ctx, "pin", http.MethodPut, l.space(s.Key)+"/document-pins?"+pin.Encode(), struct{}{}, nil)
}

func (l *loader) addBoards(ctx context.Context) error {
	for _, s := range l.Spaces {
		for _, b := range s.Boards {
			var made identified
			c := l.members[s.Author].client
			if err := c.call(ctx, b.Name, http.MethodPost, l.space(s.Key)+"/boards", map[string]string{"name": b.Name}, &made); err != nil {
				return err
			}
			l.boards[s.Key+"/"+b.Key] = made.ID
			for _, card := range b.Cards {
				if err := l.addCard(ctx, s, made.ID, card); err != nil {
					return fmt.Errorf("%s: %s: %w", b.Name, card.Title, err)
				}
				l.result.Cards++
			}
		}
	}
	return nil
}

func (l *loader) addCard(ctx context.Context, s Space, board int64, card Card) error {
	for _, text := range []*string{&card.Title, &card.Body, &card.Due, &card.Blocked} {
		expanded, err := l.words.expand(*text)
		if err != nil {
			return err
		}
		*text = expanded
	}
	docs := make([]string, len(card.Docs))
	for i, d := range card.Docs {
		expanded, err := l.words.expand(d)
		if err != nil {
			return err
		}
		docs[i] = expanded
	}
	body := map[string]any{"title": card.Title, "body": card.Body, "column": card.Column, "labels": card.Labels, "docs": docs}
	if card.Due != "" {
		body["due"] = card.Due
	}
	if card.Blocked != "" {
		body["blocked_reason"] = card.Blocked
	}
	if card.Assignee != "" {
		m, ok := l.members[card.Assignee]
		if !ok {
			return fmt.Errorf("%q is nobody in the company", card.Assignee)
		}
		body["assignee"] = map[string]any{"kind": "user", "id": m.id}
	}
	var made identified
	cards := fmt.Sprintf("%s/boards/%d/cards", l.space(s.Key), board)
	if err := l.members[s.by(card.By)].client.call(ctx, "add", http.MethodPost, cards, body, &made); err != nil {
		return err
	}
	for _, comment := range card.Comments {
		text, err := l.words.expand(comment.Body)
		if err != nil {
			return err
		}
		address := fmt.Sprintf("%s/%d/comments", cards, made.ID)
		if err := l.members[comment.By].client.call(ctx, "comment", http.MethodPost, address, map[string]string{"body": text}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (l *loader) addSkills(ctx context.Context) error {
	var manifest struct {
		Skills []struct {
			ID          string `json:"id"`
			Version     int    `json:"version"`
			Title       string `json:"title"`
			Description string `json:"description"`
		} `json:"skills"`
	}
	raw, err := fs.ReadFile(l.opts.Gallery, "manifest.json")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return err
	}
	added := 0
	for _, entry := range manifest.Skills {
		for _, wanted := range l.Skills {
			if entry.ID != wanted {
				continue
			}
			text, err := fs.ReadFile(l.opts.Gallery, fmt.Sprintf("skills/%s-%d.md", entry.ID, entry.Version))
			if err != nil {
				return err
			}
			body := map[string]any{
				"name": strings.TrimSuffix(entry.ID, "-en"), "title": entry.Title, "description": entry.Description,
				"body": string(text), "enabled": true,
			}
			if err := l.presenter().client.call(ctx, entry.ID, http.MethodPost, l.base+"/skills", body, nil); err != nil {
				return err
			}
			added++
		}
	}
	if added != len(l.Skills) {
		return fmt.Errorf("found %d of the %d skills in the gallery", added, len(l.Skills))
	}
	return nil
}

func (l *loader) addPersonal(ctx context.Context) error {
	for _, p := range l.People {
		for _, w := range p.Home {
			id, ok := l.appIDs[w.App]
			if !ok {
				return fmt.Errorf("%s: no app %q for Home", p.Key, w.App)
			}
			item := map[string]any{"kind": "widget", "space_id": l.appSpaces[w.App], "app_id": id, "widget": w.Widget}
			if w.Pin {
				item = map[string]any{"kind": "pin", "space_id": l.appSpaces[w.App], "app_id": id}
			}
			if err := l.members[p.Key].client.call(ctx, p.Key+": "+w.App, http.MethodPost, l.base+"/home/items", item, nil); err != nil {
				return err
			}
		}
	}
	for _, r := range l.Routines {
		c := l.members[r.By].client
		var made identified
		body := map[string]any{"title": r.Title, "prompt": r.Prompt, "calendar": r.Calendar, "notify": "always"}
		if err := c.call(ctx, r.Title, http.MethodPost, l.base+"/routines", body, &made); err != nil {
			return err
		}
		address := fmt.Sprintf("%s/routines/%d", l.base, made.ID)
		if err := c.call(ctx, r.Title+": pause", http.MethodPatch, address, map[string]bool{"paused": true}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (l *loader) clearNotices(ctx context.Context) error {
	address := l.base + "/agent-activity/notice"
	for _, p := range l.People {
		var notice struct {
			Version int64 `json:"version"`
		}
		c := l.members[p.Key].client
		if err := c.call(ctx, p.Key+": read", http.MethodGet, address, nil, &notice); err != nil {
			return err
		}
		if err := c.call(ctx, p.Key+": confirm", http.MethodPost, address, notice, nil); err != nil {
			return err
		}
	}
	return l.presenter().client.call(ctx, "dismiss the setup checklist", http.MethodPut, l.base+"/checklist/dismissed", struct{}{}, nil)
}

func (l *loader) checkHidden(ctx context.Context) error {
	for _, h := range l.Hidden {
		s, _ := l.Company.space(h.Space)
		err := l.members[h.Person].client.call(ctx, "read", http.MethodGet, l.space(s.Key)+"/docs", nil, nil)
		if refused := (*APIError)(nil); !errors.As(err, &refused) || refused.Status != http.StatusNotFound {
			return errors.Join(fmt.Errorf("%s should not find the space %s", h.Person, s.Name), err)
		}
	}
	return nil
}

func (l *loader) removeInviter(ctx context.Context) error {
	if !l.opts.RemoveInviter || l.inviter == 0 {
		return nil
	}
	path := fmt.Sprintf("%s/members/%d", l.base, l.inviter)
	return l.presenter().client.call(ctx, "remove", http.MethodDelete, path, nil, nil)
}
