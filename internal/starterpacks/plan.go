package starterpacks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/dictation"
)

type Kind string

const (
	KindSpace    Kind = "space"
	KindBoard    Kind = "board"
	KindGlossary Kind = "glossary"
	KindSkill    Kind = "skill"
	KindApp      Kind = "app"
)

type State string

const (
	StateCreate        State = "create"
	StateCreated       State = "created"
	StateAdopted       State = "adopted"
	StateApplied       State = "applied"
	StateRemoved       State = "removed"
	StateNotSelected   State = "not_selected"
	StateNameInUse     State = "name_in_use"
	StateSkippedExists State = "skipped_exists"
	StateRefused       State = "refused"
)

type Reason string

const (
	ReasonNotWritable      Reason = "not_writable"
	ReasonLimit            Reason = "limit"
	ReasonQuota            Reason = "quota"
	ReasonWorkspaceClosing Reason = "workspace_closing"
	ReasonTemplateMissing  Reason = "template_missing"
	ReasonNeedsItem        Reason = "needs_item"
	ReasonNotSupportedYet  Reason = "not_supported_yet"
	ReasonWriteRefused     Reason = "write_refused"
	ReasonWriteFailed      Reason = "write_failed"
	ReasonTemplateNotSafe  Reason = "template_not_allowed"
	ReasonTemplateNoRoles  Reason = "template_without_roles"
	ReasonNeedsBoard       Reason = "needs_board"
)

type Item struct {
	Key             string             `json:"key"`
	Kind            Kind               `json:"kind"`
	Parent          string             `json:"parent,omitempty"`
	Name            string             `json:"name"`
	Title           string             `json:"title,omitempty"`
	Description     string             `json:"description,omitempty"`
	Body            string             `json:"body,omitempty"`
	Terms           []string           `json:"terms,omitempty"`
	StartsDisabled  bool               `json:"starts_disabled,omitempty"`
	Template        string             `json:"template,omitempty"`
	TemplateVersion int                `json:"template_version,omitempty"`
	App             *apps.TemplateInfo `json:"app,omitempty"`
	State           State              `json:"state"`
	Reason          Reason             `json:"reason,omitempty"`
	Selected        bool               `json:"selected"`
	Needs           []string           `json:"needs" apitypes:"nonnull"`
	Missing         []string           `json:"missing" apitypes:"nonnull"`
}

type Plan struct {
	PackID      string `json:"pack_id"`
	PackVersion int    `json:"pack_version"`
	Locale      string `json:"locale"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Items       []Item `json:"items" apitypes:"nonnull"`
	Digest      string `json:"digest"`
}

func (p Plan) digest() string {
	p.Digest = ""
	raw, _ := json.Marshal(p)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func GlossaryKey(space string) string { return space + ":glossary" }

func (p Pack) items(locale string, templates []apps.Template) []Item {
	var items []Item
	for _, sp := range p.Spaces {
		name, _ := sp.Name.In(locale)
		items = append(items, newItem(sp.Key, KindSpace, "", strings.TrimSpace(name)))
		for _, b := range sp.Boards {
			name, _ := b.Name.In(locale)
			items = append(items, newItem(b.Key, KindBoard, sp.Key, strings.TrimSpace(name), sp.Key))
		}
		if sp.Glossary != nil {
			body, _ := sp.Glossary.In(locale)
			g := newItem(GlossaryKey(sp.Key), KindGlossary, sp.Key, "glossary.md", sp.Key)
			g.Body = body
			g.Terms = dictation.ParseGlossary([]byte(body))
			items = append(items, g)
		}
		for _, a := range sp.Apps {
			needs := []string{sp.Key}
			if a.Board != "" {
				needs = append(needs, a.Board)
			}
			it := newItem(a.Key, KindApp, sp.Key, a.Template, needs...)
			it.Template, it.TemplateVersion = a.Template, a.TemplateVersion
			if t, ok := findTemplate(templates, a); ok {
				t = t.In(locale)
				it.Name, it.Description = t.Name, t.Description
				info := t.Info()
				it.App = &info
				it.State, it.Reason = refuseTemplate(t, info, a)
			} else {
				it.State, it.Reason = StateRefused, ReasonTemplateMissing
			}
			items = append(items, it)
		}
	}
	for _, sk := range p.Skills {
		it := newItem(sk.Key, KindSkill, "", sk.Name)
		it.Title, _ = sk.Title.In(locale)
		it.Description, _ = sk.Description.In(locale)
		it.Body, _ = sk.Body.In(locale)
		it.StartsDisabled = true
		items = append(items, it)
	}
	return items
}

func newItem(key string, kind Kind, parent, name string, needs ...string) Item {
	return Item{Key: key, Kind: kind, Parent: parent, Name: name, Needs: append([]string{}, needs...), Missing: []string{}}
}

func findTemplate(templates []apps.Template, a App) (apps.Template, bool) {
	for _, t := range templates {
		if t.ID == a.Template && t.Version == a.TemplateVersion {
			return t, true
		}
	}
	return apps.Template{}, false
}

func refuseTemplate(t apps.Template, info apps.TemplateInfo, a App) (State, Reason) {
	switch {
	case len(t.Definition.Integrations) > 0 || len(t.Definition.DataSources) > 0:
		return StateRefused, ReasonTemplateNotSafe
	case t.Roles == nil:
		return StateRefused, ReasonTemplateNoRoles
	case info.NeedsBoard && a.Board == "":
		return StateRefused, ReasonNeedsBoard
	}
	return "", ""
}
