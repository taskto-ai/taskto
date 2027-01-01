package apps

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const TemplateVersion = 2

const calculationsTemplateVersion = 2

//go:embed templates/*.json templates/pt-BR/*.json
var templatesFS embed.FS

type TemplateRoles struct {
	Installer []access.AppRole `json:"installer" apitypes:"nonnull"`
	Members   []access.AppRole `json:"members,omitempty"`
}

type Template struct {
	icon             string
	translations     map[string]Template
	TemplateVersion  int            `json:"template_version"`
	ID               string         `json:"id"`
	Version          int            `json:"version"`
	Name             string         `json:"name"`
	Description      string         `json:"description"`
	RecommendedSpace string         `json:"recommended_space"`
	Roles            *TemplateRoles `json:"roles,omitempty"`
	Definition       Definition     `json:"definition"`
}

type TemplateInfo struct {
	Icon             string         `json:"icon,omitempty"`
	ID               string         `json:"id"`
	Version          int            `json:"version"`
	Name             string         `json:"name"`
	Description      string         `json:"description"`
	RecommendedSpace string         `json:"recommended_space"`
	NeedsBoard       bool           `json:"needs_board"`
	Captures         []string       `json:"captures" apitypes:"nonnull"`
	Roles            *TemplateRoles `json:"roles,omitempty"`
	Widgets          []string       `json:"widgets" apitypes:"nonnull"`
}

var (
	templatesOnce sync.Once
	templates     []Template
	templatesErr  error
)

var templateID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

func Templates() ([]Template, error) {
	templatesOnce.Do(func() { templates, templatesErr = loadTemplates() })
	return templates, templatesErr
}

var bundledTemplateIcons = map[string]string{
	"daily-report":       "📝",
	"equipment-checkout": "📦",
	"expense-tracker":    "🧾",
	"inbox":              "📧",
	"inspection":         "📋",
	"invoicing":          "💰",
	"reminders":          "⏰",
	"sales-pipeline":     "📈",
	"server-monitor":     "🛠️",
	"team-tasks":         "✅",
	"usage-dashboard":    "📊",
}

func loadTemplates() ([]Template, error) {
	entries, err := templatesFS.ReadDir("templates")
	if err != nil {
		return nil, err
	}
	var all []Template
	seen := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		raw, err := templatesFS.ReadFile("templates/" + e.Name())
		if err != nil {
			return nil, err
		}
		t, err := ParseTemplate(raw)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", e.Name(), err)
		}
		if seen[t.ID] {
			return nil, fmt.Errorf("template %s: the id %q is used twice", e.Name(), t.ID)
		}
		seen[t.ID] = true
		t.icon = bundledTemplateIcons[t.ID]
		if t.translations, err = loadTranslations(t); err != nil {
			return nil, err
		}
		all = append(all, t)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	return all, nil
}

func loadTranslations(t Template) (map[string]Template, error) {
	out := map[string]Template{}
	for _, locale := range TemplateLocales {
		if locale == TemplateLocaleEN {
			continue
		}
		file := locale + "/" + t.ID + ".json"
		raw, err := templatesFS.ReadFile("templates/" + file)
		if err != nil {
			return nil, err
		}
		tt, err := parseTemplateText(raw)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", file, err)
		}
		if out[locale], err = t.translated(tt); err != nil {
			return nil, fmt.Errorf("template %s: %w", file, err)
		}
	}
	return out, nil
}

func ParseTemplate(raw []byte) (Template, error) {
	var t Template
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return Template{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Template{}, errors.New("the template has more than one JSON value")
	}
	if t.TemplateVersion < calculationsTemplateVersion && (t.Definition.DefinitionVersion >= calculationsVersion || t.Definition.Collection.calculates()) {
		return Template{}, fmt.Errorf("template_version is %d: a calculation, or definition_version %d, needs %d, so an older server leaves the app out", t.TemplateVersion, calculationsVersion, calculationsTemplateVersion)
	}
	if err := t.check(); err != nil {
		return Template{}, err
	}
	return t, nil
}

func SummarizeTemplate(raw []byte) (TemplateInfo, []string, error) {
	t, err := ParseTemplate(raw)
	if err != nil {
		return TemplateInfo{}, nil, err
	}
	kinds := []string{}
	for _, name := range sortedKeys(t.Definition.Integrations) {
		if kind := t.Definition.Integrations[name].Kind; !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	sort.Strings(kinds)
	return t.info(), kinds, nil
}

func (t *Template) check() error {
	if t.TemplateVersion < 1 || t.TemplateVersion > TemplateVersion {
		return fmt.Errorf("template_version is %d: this server reads up to %d", t.TemplateVersion, TemplateVersion)
	}
	if !templateID.MatchString(t.ID) || t.Version < 1 {
		return fmt.Errorf("an id is lowercase letters, digits and -, and a version is from 1")
	}
	if strings.TrimSpace(t.Name) == "" || strings.TrimSpace(t.Description) == "" {
		return fmt.Errorf("a name and a description are required")
	}
	if t.RecommendedSpace != "private" && t.RecommendedSpace != "shared" {
		return fmt.Errorf("recommended_space is private or shared")
	}
	if t.Roles != nil {
		if len(t.Roles.Installer) == 0 {
			return fmt.Errorf("roles: the installer needs at least one, or they couldn't manage the app")
		}
		for _, need := range []access.AppRole{access.AppBuilder, access.AppPublisher} {
			if !slices.Contains(t.Roles.Installer, need) {
				return fmt.Errorf("roles: the installer needs the %s role", need)
			}
		}
		if err := checkTemplateRoles("installer", t.Roles.Installer); err != nil {
			return err
		}
		if err := checkTemplateRoles("members", t.Roles.Members); err != nil {
			return err
		}
	}
	def, err := t.Definition.Check()
	if err != nil {
		return err
	}
	t.Definition = def
	return nil
}

func checkTemplateRoles(list string, roles []access.AppRole) error {
	for i, role := range roles {
		if !slices.Contains(access.AppRoles, role) {
			return fmt.Errorf("roles.%s: unknown role %q", list, role)
		}
		if slices.Contains(roles[:i], role) {
			return fmt.Errorf("roles.%s: role %q is repeated", list, role)
		}
	}
	return nil
}

func (t Template) Info() TemplateInfo { return t.info() }

func (t Template) info() TemplateInfo {
	info := TemplateInfo{
		ID: t.ID, Version: t.Version, Name: t.Name, Icon: t.icon, Description: t.Description, RecommendedSpace: t.RecommendedSpace,
		NeedsBoard: len(t.Definition.unsetTargets()) > 0, Roles: t.Roles, Captures: []string{}, Widgets: []string{},
	}
	for _, f := range t.Definition.Collection.Fields {
		switch f.Type {
		case TypeAttachment, TypeLocation, TypeSignature, TypeBarcode:
			if !slices.Contains(info.Captures, f.Type) {
				info.Captures = append(info.Captures, f.Type)
			}
		}
	}
	if c := t.Definition.Contributions; c != nil {
		for _, w := range c.Widgets {
			info.Widgets = append(info.Widgets, w.Title)
		}
	}
	return info
}

func TemplateInfos() ([]TemplateInfo, error) {
	all, err := Templates()
	if err != nil {
		return nil, err
	}
	out := make([]TemplateInfo, 0, len(all))
	for _, t := range all {
		out = append(out, t.info())
	}
	return out, nil
}

func cloneDefinition(d Definition) (Definition, error) {
	raw, err := json.Marshal(d)
	if err != nil {
		return Definition{}, err
	}
	var out Definition
	if err := json.Unmarshal(raw, &out); err != nil {
		return Definition{}, err
	}
	return out, nil
}

type BoardRef struct {
	SpaceID int64 `json:"space_id"`
	BoardID int64 `json:"board_id"`
}

type Install struct {
	Name   string    `json:"name"`
	Board  *BoardRef `json:"board"`
	Locale string    `json:"locale"`
}

func findBundledTemplate(id string) (Template, error) {
	all, err := Templates()
	if err != nil {
		return Template{}, err
	}
	for _, t := range all {
		if t.ID == id {
			return t, nil
		}
	}
	return Template{}, &statusError{http.StatusNotFound, apierr.CodeAppTemplateNotFound, "no such template", nil}
}

func (t Template) forInstall(locale string, gallery bool) (Template, error) {
	if locale == "" {
		return t, nil
	}
	if gallery {
		return Template{}, invalidf("a gallery app has one language: leave out locale")
	}
	if !slices.Contains(TemplateLocales, locale) {
		return Template{}, invalidf("locale is one of %s", strings.Join(TemplateLocales, ", "))
	}
	return t.In(locale), nil
}

func (s *Service) TemplateName(ctx context.Context, tx *sql.Tx, id, locale string, gallery bool) string {
	var t Template
	var err error
	if gallery {
		if s.gallery == nil {
			return ""
		}
		file, lookupErr := s.gallery.GalleryTemplate(ctx, id, tx)
		if lookupErr != nil || file.Source == "" {
			return ""
		}
		t, err = file.checked(id)
	} else {
		t, err = findBundledTemplate(id)
	}
	if err != nil {
		return ""
	}
	t, err = t.forInstall(locale, gallery)
	if err != nil {
		return ""
	}
	return t.Name
}

func (s *Service) installBundledTemplate(ctx context.Context, sp access.Space, a Actor, id string, in Install) (App, error) {
	if err := may(sp, access.Write); err != nil {
		return App{}, err
	}
	t, err := findBundledTemplate(id)
	if err != nil {
		return App{}, err
	}
	return s.installTemplate(ctx, sp, a, t, in, nil, nil)
}

func (s *Service) WithTemplates(list func() ([]Template, error)) *Service {
	s.templates = list
	return s
}

func (s *Service) InstallBundled(ctx context.Context, sp access.Space, userID int64, id string, version int, in Install, within CreatedHook) (App, error) {
	if err := may(sp, access.Write); err != nil {
		return App{}, err
	}
	list := Templates
	if s.templates != nil {
		list = s.templates
	}
	all, err := list()
	if err != nil {
		return App{}, err
	}
	for _, t := range all {
		if t.ID == id && t.Version == version {
			if t.Roles == nil || len(t.Definition.Integrations) > 0 || len(t.Definition.DataSources) > 0 {
				return App{}, invalidf("only a template with roles and no integration or data source is installed this way")
			}
			return s.installTemplate(ctx, sp, Actor{UserID: userID}, t, in, nil, within)
		}
	}
	return App{}, &statusError{http.StatusNotFound, apierr.CodeAppTemplateNotFound, "no such template", nil}
}

func (s *Service) installTemplate(ctx context.Context, sp access.Space, a Actor, t Template, in Install, gallery *GalleryFile, within CreatedHook) (App, error) {
	if err := may(sp, access.Write); err != nil {
		return App{}, err
	}
	t, err := t.forInstall(in.Locale, gallery != nil)
	if err != nil {
		return App{}, err
	}
	def, err := cloneDefinition(t.Definition)
	if err != nil {
		return App{}, err
	}
	needs := len(def.unsetTargets()) > 0
	switch {
	case needs && in.Board == nil:
		return App{}, invalidAs(apierr.CodeAppTemplateBoard, nil, "this template makes cards on a board: choose one you can write")
	case !needs && in.Board != nil:
		return App{}, invalidAs(apierr.CodeAppTemplateBoard, nil, "this template doesn't use a board")
	case needs:
		if err := s.chooseBoard(ctx, sp, a, *in.Board); err != nil {
			return App{}, err
		}
		def.setTargets(in.Board.SpaceID, in.Board.BoardID)
	}
	name := in.Name
	if strings.TrimSpace(name) == "" {
		name = t.Name
	}
	var grants []access.AppGrant
	if t.Roles != nil && sp.Kind == access.Shared {
		me := a.UserID
		grants = append(grants, access.AppGrant{UserID: &me, Roles: slices.Clone(t.Roles.Installer)})
		if len(t.Roles.Members) > 0 {
			grants = append(grants, access.AppGrant{Roles: slices.Clone(t.Roles.Members)})
		}
	}
	kind := "template"
	if gallery != nil {
		kind = "gallery"
	}
	return s.createAppWith(ctx, sp, a, NewApp{Name: name, Icon: t.icon, Definition: def}, grants, fmt.Sprintf("%s:%s@%d", kind, t.ID, t.Version), gallery, within)
}

func (s *Service) chooseBoard(ctx context.Context, sp access.Space, a Actor, ref BoardRef) error {
	if ref.SpaceID < 1 || ref.BoardID < 1 {
		return invalidAs(apierr.CodeAppTemplateBoard, nil, "space_id and board_id are IDs, from 1")
	}
	target, err := s.access.Check(ctx, a.UserID, ref.SpaceID)
	if errors.Is(err, access.ErrNotFound) {
		return s.refusedTarget(ref.SpaceID)
	}
	if err != nil {
		return err
	}
	if target.WorkspaceID != sp.WorkspaceID {
		return s.refusedTarget(ref.SpaceID)
	}
	return s.read(ctx, func(tx *sql.Tx) error {
		return s.targetOfDefinition(ctx, tx, sp.WorkspaceID, a, ref.SpaceID, ref.BoardID, true)
	})
}

func (s *Service) refusedTarget(spaceID int64) error {
	return invalidAs(apierr.CodeAppEffectTarget, apierr.Params{"space_id": spaceID},
		"an effect targets space %d, which you can't write: choose a space and board you can", spaceID)
}

type DuplicateRequest struct {
	Name    string `json:"name"`
	SpaceID int64  `json:"space_id"`
	Source  string `json:"source"`
}

func (s *Service) duplicateApp(ctx context.Context, sp access.Space, a Actor, appID int64, req DuplicateRequest) (App, error) {
	if err := may(sp, access.Read); err != nil {
		return App{}, err
	}
	dest := sp
	if req.SpaceID != 0 && req.SpaceID != sp.ID {
		var err error
		if dest, err = s.access.Check(ctx, a.UserID, req.SpaceID); errors.Is(err, access.ErrNotFound) {
			return App{}, ErrNotFound
		} else if err != nil {
			return App{}, err
		}
		if dest.WorkspaceID != sp.WorkspaceID {
			return App{}, ErrNotFound
		}
	}
	if err := may(dest, access.Write); err != nil {
		return App{}, err
	}
	acc, err := s.appAccess(ctx, a, sp.ID, appID)
	if err != nil {
		return App{}, err
	}
	src, err := app(ctx, s.db, sp.ID, appID)
	if err != nil {
		return App{}, err
	}
	var from Definition
	switch req.Source {
	case "", "draft", "live":
		which := req.Source
		if which == "" {
			which = "live"
			if reviews(acc) {
				which = "draft"
			}
		}
		if which == "draft" {
			if !reviews(acc) {
				return App{}, forbidden(string(access.CapDesign))
			}
			from = src.draftDef
		} else {
			if src.liveDef == nil {
				return App{}, ErrNotPublished
			}
			from = *src.liveDef
		}
	default:
		return App{}, invalidf(`source must be "live" or "draft"`)
	}
	def, err := cloneDefinition(from)
	if err != nil {
		return App{}, err
	}
	if err := s.clearForeignTargets(ctx, dest.WorkspaceID, a, &def); err != nil {
		return App{}, err
	}
	def.copied = true
	name := req.Name
	if strings.TrimSpace(name) == "" {
		name = src.Name
	}
	return s.createWithRoles(ctx, dest, a, NewApp{Name: name, Icon: src.Icon, Definition: def}, nil)
}

func (s *Service) clearForeignTargets(ctx context.Context, workspaceID int64, a Actor, def *Definition) error {
	for name, act := range def.Actions {
		effects := slices.Clone(act.Effects)
		for i, e := range effects {
			if e.SpaceID == 0 {
				continue
			}
			write := e.Kind == EffectCreateCard || e.Kind == EffectCreateDocument
			err := s.read(ctx, func(tx *sql.Tx) error {
				return s.targetOfDefinition(ctx, tx, workspaceID, a, e.SpaceID, e.BoardID, write)
			})
			if err == nil {
				continue
			}
			if !errors.Is(err, ErrInvalid) {
				return err
			}
			effects[i].SpaceID, effects[i].BoardID = 0, 0
		}
		act.Effects = effects
		def.Actions[name] = act
	}
	return nil
}

func (s *Service) createWithRoles(ctx context.Context, sp access.Space, a Actor, na NewApp, grants []access.AppGrant) (App, error) {
	return s.createAppWith(ctx, sp, a, na, grants, "", nil, nil)
}

func unsetError(actions []string) error {
	return invalidAs(apierr.CodeAppEffectTargetUnset, apierr.Params{"action": actions[0]},
		"the effect of %q has no board chosen yet: choose one you can write before publishing", actions[0])
}

func (s *Service) chooseTargets(ctx context.Context, sp access.Space, a Actor, appID, version int64, ref BoardRef) (App, error) {
	if err := may(sp, access.Write); err != nil {
		return App{}, err
	}
	acc, err := s.appAccess(ctx, a, sp.ID, appID)
	if err != nil {
		return App{}, err
	}
	if err := need(acc, access.CapDesign); err != nil {
		return App{}, err
	}
	if err := s.chooseBoard(ctx, sp, a, ref); err != nil {
		return App{}, err
	}
	cur, err := app(ctx, s.db, sp.ID, appID)
	if err != nil {
		return App{}, err
	}
	def, err := cloneDefinition(cur.draftDef)
	if err != nil {
		return App{}, err
	}
	if def.setTargets(ref.SpaceID, ref.BoardID) == 0 {
		return App{}, invalidf("no effect of this app is waiting for a board")
	}
	return s.updateApp(ctx, sp, a, appID, Changes{Version: version, Definition: &def})
}

func (s *Service) TemplateRoutes(mux *http.ServeMux, a *auth.Service) {
	const reviews = "/api/workspaces/{workspace}/gallery-reviews"
	mux.Handle("GET "+reviews, a.RequireMember(http.HandlerFunc(s.handleGalleryReviews)))
	mux.Handle("GET "+reviews+"/{review}/package", a.RequireOperator(http.HandlerFunc(s.handleGalleryExport)))
	mux.Handle("POST "+reviews+"/{review}", a.RequireOperator(http.HandlerFunc(s.handleGalleryDecision)))
	mux.Handle("GET /api/workspaces/{workspace}/app-templates", a.RequireMember(http.HandlerFunc(s.handleTemplates)))
}

func (s *Service) handleTemplates(w http.ResponseWriter, r *http.Request) {
	list, err := TemplateInfos()
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]TemplateInfo{"templates": list})
}

func (s *Service) handleInstall(w http.ResponseWriter, r *http.Request) {
	req, _ := parse(w, r, false)
	var in Install
	if !readJSON(w, r, &in) {
		return
	}
	a, err := s.installBundledTemplate(r.Context(), req.space, req.actor, r.PathValue("template"), in)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

func (s *Service) handleDuplicate(w http.ResponseWriter, r *http.Request) {
	req, ok := parse(w, r, true)
	if !ok {
		return
	}
	var in DuplicateRequest
	if !readJSON(w, r, &in) {
		return
	}
	a, err := s.duplicateApp(r.Context(), req.space, req.actor, req.app, in)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

func (s *Service) handleChooseBoard(w http.ResponseWriter, r *http.Request) {
	req, ok := parse(w, r, true)
	if !ok {
		return
	}
	var in struct {
		Version int64 `json:"version"`
		BoardRef
	}
	if !readJSON(w, r, &in) {
		return
	}
	a, err := s.chooseTargets(r.Context(), req.space, req.actor, req.app, in.Version, in.BoardRef)
	s.result(w, r, req, a, err)
}
