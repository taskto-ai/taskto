package democompany

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"time"
)

type grant struct {
	UserID *int64   `json:"user_id"`
	Roles  []string `json:"roles"`
}

type galleryFile struct {
	Name  string `json:"name"`
	Roles struct {
		Installer []string `json:"installer"`
		Members   []string `json:"members"`
	} `json:"roles"`
	Definition json.RawMessage `json:"definition"`
}

func (l *loader) addApps(ctx context.Context) error {
	for _, s := range l.Spaces {
		for _, a := range s.Apps {
			if err := l.addApp(ctx, s, a); err != nil {
				return fmt.Errorf("%s: %w", a.Key, err)
			}
		}
	}
	return nil
}

func (l *loader) addApp(ctx context.Context, s Space, a App) error {
	installer := l.members[s.by(a.By)]
	made, grants, err := l.install(ctx, s, a, installer)
	if err != nil {
		return err
	}
	l.appIDs[a.Key], l.appSpaces[a.Key] = made.ID, l.spaceIDs[s.Key]
	address := fmt.Sprintf("%s/apps/%d", l.space(s.Key), made.ID)
	if err := l.grant(ctx, a, installer, address, grants); err != nil {
		return err
	}
	publish := map[string]any{"version": made.Version, "acknowledge": []any{}}
	if err := installer.client.call(ctx, "publish", http.MethodPost, address+"/publish", publish, nil); err != nil {
		return err
	}
	for i, r := range a.Records {
		if err := l.addRecord(ctx, l.members[r.by(installer.Key)], address, made.ID, a.Add, r); err != nil {
			return fmt.Errorf("record %d: %w", i+1, err)
		}
		l.result.Records++
	}
	return nil
}

func (l *loader) install(ctx context.Context, s Space, a App, installer *member) (identified, []grant, error) {
	var made identified
	if a.Template != "" {
		body := map[string]any{}
		if a.Board != "" {
			board, ok := l.boards[s.Key+"/"+a.Board]
			if !ok {
				return made, nil, fmt.Errorf("no board %q in this space", a.Board)
			}
			body["board"] = map[string]int64{"space_id": l.spaceIDs[s.Key], "board_id": board}
		}
		address := fmt.Sprintf("%s/app-templates/%s/install", l.space(s.Key), a.Template)
		return made, nil, installer.client.call(ctx, "install", http.MethodPost, address, body, &made)
	}
	var file galleryFile
	raw, err := fs.ReadFile(l.opts.Gallery, "apps/"+a.Gallery+".json")
	if err != nil {
		return made, nil, err
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return made, nil, err
	}
	body := map[string]any{"name": file.Name, "definition": file.Definition}
	err = installer.client.call(ctx, "create", http.MethodPost, l.space(s.Key)+"/apps", body, &made)
	return made, []grant{{UserID: &installer.id, Roles: file.Roles.Installer}, {Roles: file.Roles.Members}}, err
}

func (l *loader) grant(ctx context.Context, a App, installer *member, address string, grants []grant) error {
	if len(grants) == 0 && len(a.Roles) == 0 {
		return nil
	}
	if len(grants) == 0 {
		var current struct {
			Grants []grant `json:"grants"`
		}
		if err := installer.client.call(ctx, "read the roles", http.MethodGet, address+"/roles", nil, &current); err != nil {
			return err
		}
		grants = current.Grants
	}
	for _, p := range l.People {
		if roles := a.Roles[p.Key]; len(roles) > 0 {
			id := l.members[p.Key].id
			grants = slices.DeleteFunc(grants, func(g grant) bool { return g.UserID != nil && *g.UserID == id })
			grants = append(grants, grant{UserID: &id, Roles: roles})
		}
	}
	return installer.client.call(ctx, "give the roles", http.MethodPut, address+"/roles", map[string]any{"grants": grants}, nil)
}

func (l *loader) addRecord(ctx context.Context, by *member, address string, app int64, action string, r Record) error {
	if err := l.act(ctx, by, address, app, action, r.Fields, 0); err != nil || len(r.Then) == 0 {
		return err
	}
	var found struct {
		Records []identified `json:"records"`
	}
	if err := by.client.call(ctx, "find the record", http.MethodGet, address+"/records", nil, &found); err != nil {
		return err
	}
	newest := int64(0)
	for _, record := range found.Records {
		newest = max(newest, record.ID)
	}
	for _, step := range r.Then {
		if err := l.act(ctx, by, address, app, step.Action, step.Fields, newest); err != nil {
			return err
		}
	}
	return nil
}

func (l *loader) act(ctx context.Context, by *member, address string, app int64, action string, given map[string]any, record int64) error {
	fields := map[string]any{}
	if record != 0 {
		fields["id"] = record
	}
	for name, value := range given {
		if value == signHere {
			id, err := l.sign(ctx, by, address, name)
			if err != nil {
				return err
			}
			fields[name] = id
			continue
		}
		expanded, err := l.words.expandAll(value)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		fields[name] = expanded
	}
	body := map[string]any{
		"name": action, "surfaceId": fmt.Sprintf("app-%d", app), "sourceComponentId": "demo",
		"timestamp": time.Now().UTC().Format(time.RFC3339), "context": fields,
	}
	return by.client.call(ctx, action, http.MethodPost, address+"/actions", body, nil)
}

func (l *loader) sign(ctx context.Context, by *member, address, field string) (string, error) {
	picture, err := signature(by.Name)
	if err != nil {
		return "", err
	}
	var upload struct {
		ID string `json:"id"`
	}
	start := map[string]any{"field": field, "size": len(picture)}
	if err := by.client.call(ctx, "start the signature", http.MethodPost, address+"/uploads", start, &upload); err != nil {
		return "", err
	}
	place := address + "/uploads/" + upload.ID
	err = by.client.send(ctx, "send the signature", http.MethodPut, place+"?offset=0", "application/octet-stream", bytes.NewReader(picture), nil)
	if err != nil {
		return "", err
	}
	return upload.ID, by.client.call(ctx, "finish the signature", http.MethodPost, place+"/finalize", map[string]any{}, nil)
}
