package apps

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
)

func (s *Service) space(ctx context.Context, a Actor, spaceID int64) (access.Space, error) {
	sp, err := s.access.Check(ctx, a.UserID, spaceID)
	if errors.Is(err, access.ErrNotFound) {
		return access.Space{}, ErrNotFound
	}
	return sp, err
}

func (s *Service) ListApps(ctx context.Context, a Actor, spaceID int64, withArchived bool) ([]App, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return nil, err
	}
	return s.listApps(ctx, sp, a, withArchived)
}

func (s *Service) ShowApp(ctx context.Context, a Actor, spaceID, appID int64) (App, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return App{}, err
	}
	ap, err := s.getApp(ctx, sp, a, appID)
	return forAgent(ap), err
}

func (s *Service) AppIntegrations(ctx context.Context, a Actor, spaceID, appID int64) (IntegrationStatus, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return IntegrationStatus{}, err
	}
	return s.integrationStatus(ctx, sp, a, appID)
}

func forAgent(ap App) App {
	if ap.Live != nil {
		live := *ap.Live
		live.Definition = nil
		ap.Live = &live
	}
	return ap
}

func (s *Service) CreateApp(ctx context.Context, a Actor, spaceID int64, na NewApp) (App, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return App{}, err
	}
	ap, err := s.createApp(ctx, sp, a, na)
	return forAgent(ap), err
}

func (s *Service) UpdateApp(ctx context.Context, a Actor, spaceID, appID int64, ch Changes) (App, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return App{}, err
	}
	ap, err := s.updateApp(ctx, sp, a, appID, ch)
	return forAgent(ap), err
}

func (s *Service) InstallTemplate(ctx context.Context, a Actor, spaceID int64, templateID string, in Install) (App, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return App{}, err
	}
	ap, err := s.installBundledTemplate(ctx, sp, a, templateID, in)
	var status *statusError
	if errors.As(err, &status) && status.code == apierr.CodeAppTemplateNotFound {
		return App{}, invalidf("no template %q: list_app_templates has the ids", templateID)
	}
	return forAgent(ap), err
}

func (s *Service) InstallGallery(ctx context.Context, a Actor, spaceID int64, galleryID string, in Install) (App, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return App{}, err
	}
	ap, err := s.installGallery(ctx, sp, a, galleryID, in)
	var status *statusError
	if errors.As(err, &status) && status.code == apierr.CodeAppGalleryNotFound {
		return App{}, ErrNotFound
	}
	return forAgent(ap), err
}

func (s *Service) DuplicateApp(ctx context.Context, a Actor, spaceID, appID int64, req DuplicateRequest) (App, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return App{}, err
	}
	ap, err := s.duplicateApp(ctx, sp, a, appID, req)
	if errors.Is(err, ErrNotPublished) {
		return App{}, invalidf(`the app has no live release to copy: ask for source "draft" if you may design it`)
	}
	return forAgent(ap), err
}

func (s *Service) ListEffects(ctx context.Context, a Actor, spaceID, appID int64, f EffectFilter) (EffectList, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return EffectList{}, err
	}
	return s.listEffects(ctx, sp, a, appID, f)
}

func (s *Service) ListReleases(ctx context.Context, a Actor, spaceID, appID int64) ([]Release, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return nil, err
	}
	return s.listReleases(ctx, sp, a, appID)
}

func (s *Service) PublishApp(ctx context.Context, a Actor, spaceID, appID int64, req Publish) (App, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return App{}, err
	}
	ap, err := s.publishApp(ctx, sp, a, appID, req)
	return forAgent(ap), err
}

func (s *Service) AppRoles(ctx context.Context, a Actor, spaceID, appID int64) ([]access.AppGrant, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return nil, err
	}
	return s.appRoles(ctx, sp, a, appID)
}

func (s *Service) ListRows(ctx context.Context, a Actor, spaceID, appID int64) ([]map[string]any, error) {
	_, _, items, err := s.snapshotRows(ctx, a, spaceID, appID, nil)
	return items, err
}

func (s *Service) snapshotRows(ctx context.Context, a Actor, spaceID, appID int64, check func(ctx context.Context, tx *sql.Tx, sp access.Space, acc access.AppAccess) error) (App, access.AppAccess, []map[string]any, error) {
	var ap App
	var acc access.AppAccess
	var items []map[string]any
	err := s.access.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		sp, err := snap.Check(ctx, a.UserID, spaceID)
		if errors.Is(err, access.ErrNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if acc, err = appAccessBy(ctx, snap, a, sp.ID, appID); err != nil {
			return err
		}
		if check != nil {
			if err := check(ctx, tx, sp, acc); err != nil {
				return err
			}
		}
		if ap, err = app(ctx, tx, sp.ID, appID); err != nil {
			return err
		}
		rows, err := loadSpaceRows(ctx, tx, sp.ID, ap.ID, readable(acc, a.UserID))
		if err != nil {
			return err
		}
		def := ap.draftDef
		if ap.liveDef != nil {
			def = *ap.liveDef
		}
		items = Items(def, rows)
		return describeAttachments(ctx, tx, sp.ID, ap.ID, def, items)
	})
	if err != nil {
		return App{}, access.AppAccess{}, nil, err
	}
	return ap, acc, items, nil
}

func (s *Service) QueryRows(ctx context.Context, a Actor, spaceID, appID int64, q Query) (RowsPage, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return RowsPage{}, err
	}
	res, err := s.queryRecords(ctx, sp, a, appID, q)
	if err != nil {
		return RowsPage{}, err
	}
	page := RowsPage{Rows: make([]map[string]any, len(res.Records)), NextCursor: res.NextCursor, Total: res.Total, Aggregates: res.Aggregates}
	for i, rec := range res.Records {
		it := map[string]any{"id": rec.ID, RevisionKey: rec.Revision}
		for name, v := range rec.Data {
			it[name] = v
		}
		page.Rows[i] = it
	}
	return page, nil
}

type ActionInfo struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Allowed bool     `json:"allowed"`
	Effects []string `json:"effects,omitempty"`
}

type ActionList struct {
	Release    int64            `json:"release"`
	Access     access.AppAccess `json:"access"`
	Collection Collection       `json:"collection"`
	Actions    []ActionInfo     `json:"actions"`
}

func (s *Service) Actions(ctx context.Context, a Actor, spaceID, appID int64) (ActionList, error) {
	for range actionsReads {
		sp, err := s.space(ctx, a, spaceID)
		if err != nil {
			return ActionList{}, err
		}
		acc, err := s.appAccess(ctx, a, sp.ID, appID)
		if err != nil {
			return ActionList{}, err
		}
		if s.hooks.afterActionsAccess != nil {
			s.hooks.afterActionsAccess()
		}
		ap, err := launchable(ctx, s.db, sp.ID, appID)
		if err != nil {
			return ActionList{}, err
		}
		if ap.liveDef == nil {
			return ActionList{}, ErrNotPublished
		}
		again, err := s.space(ctx, a, spaceID)
		if err != nil {
			return ActionList{}, err
		}
		accAgain, err := s.appAccess(ctx, a, sp.ID, appID)
		if err != nil {
			return ActionList{}, err
		}
		if reflect.DeepEqual(sp, again) && reflect.DeepEqual(acc, accAgain) {
			return actionList(sp, acc, ap, a.Agent), nil
		}
	}
	return ActionList{}, ErrStale
}

const actionsReads = 3

func actionList(sp access.Space, acc access.AppAccess, ap App, agent bool) ActionList {
	def := *ap.liveDef
	out := ActionList{Release: ap.Live.Number, Access: acc, Collection: def.Collection, Actions: []ActionInfo{}}
	for _, name := range sortedKeys(def.Actions) {
		act := def.Actions[name]
		info := ActionInfo{Name: name, Kind: act.Kind}
		switch act.Kind {
		case ActionInsert:
			info.Allowed = acc.Submit
		case ActionUpdate, ActionDelete:
			info.Allowed = acc.ModifyRecords != access.ScopeNone
		default:
			continue
		}
		info.Allowed = info.Allowed && may(sp, access.Write) == nil && (!agent || !sendsMessage(def, name))
		for _, e := range act.Effects {
			info.Effects = append(info.Effects, e.Kind)
		}
		out.Actions = append(out.Actions, info)
	}
	return out
}

type ActionRun struct {
	Action           string
	Context          map[string]any
	ExpectedRevision *int64
	ExpectedRelease  int64
	Operation        string
}

type ActionResult struct {
	Action        string `json:"action"`
	Kind          string `json:"kind"`
	ID            int64  `json:"id,omitempty"`
	Revision      int64  `json:"revision,omitempty"`
	Changed       bool   `json:"changed"`
	Replayed      bool   `json:"replayed,omitempty"`
	EffectsQueued int    `json:"effects_queued"`
}

func (s *Service) RunAction(ctx context.Context, a Actor, spaceID, appID int64, run ActionRun) (ActionResult, error) {
	res, err := s.runAction(ctx, a, spaceID, appID, run)
	if err != nil && run.ExpectedRelease >= 1 &&
		(errors.Is(err, ErrNotFound) || errors.Is(err, ErrReadOnly) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrOffline)) {
		action := ClientAction{
			Name: run.Action, SurfaceID: SurfaceID(appID), Context: run.Context,
			Release: &run.ExpectedRelease, ExpectedRevision: run.ExpectedRevision, Operation: run.Operation,
		}
		if s.committed(ctx, spaceID, a, appID, action) {
			return s.actionReceipt(ctx, appID, run), nil
		}
	}
	return res, err
}

func (s *Service) actionReceipt(ctx context.Context, appID int64, run ActionRun) ActionResult {
	receipt := ActionResult{Action: run.Action, Replayed: true}
	if rel, err := loadRelease(ctx, s.db, appID, run.ExpectedRelease, true); err == nil && rel.Definition != nil {
		receipt.Kind = rel.Definition.Actions[run.Action].Kind
	}
	return receipt
}

func (s *Service) runAction(ctx context.Context, a Actor, spaceID, appID int64, run ActionRun) (ActionResult, error) {
	sp, err := s.space(ctx, a, spaceID)
	if err != nil {
		return ActionResult{}, err
	}
	if err := may(sp, access.Read); err != nil {
		return ActionResult{}, err
	}
	if run.ExpectedRelease < 1 {
		return ActionResult{}, invalidf("expected_release is the live release's number, from list_app_actions")
	}
	action := ClientAction{
		Name: run.Action, SurfaceID: SurfaceID(appID), Context: run.Context,
		Release: &run.ExpectedRelease, Exact: true,
		ExpectedRevision: run.ExpectedRevision, Operation: run.Operation,
	}
	if s.navigates(ctx, sp, a, appID, action) {
		return ActionResult{}, invalidf("%s only opens a screen: it changes no record, so there is nothing to run", run.Action)
	}
	if err := may(sp, access.Write); err != nil {
		return ActionResult{}, err
	}
	if err := s.spendTokenAction(a, sp.WorkspaceID); err != nil {
		if IsRateLimited(err) && s.committed(ctx, sp.ID, a, appID, action) {
			return s.actionReceipt(ctx, appID, run), nil
		}
		return ActionResult{}, err
	}
	done, err := s.runChange(ctx, sp, a, appID, action)
	if err != nil {
		return ActionResult{}, err
	}
	res := ActionResult{Action: run.Action, Kind: done.change.Kind, EffectsQueued: done.effects, Replayed: done.replayed}
	if !done.replayed {
		res.ID, res.Revision, res.Changed = done.ap.id, done.ap.revision, done.ap.changed
	}
	return res, nil
}

func sendsMessage(def Definition, action string) bool {
	return slices.ContainsFunc(def.Actions[action].Effects, func(e Effect) bool { return e.Kind == EffectSendMessage })
}

func agentMayRun(action string, defs ...Definition) error {
	for _, d := range defs {
		if sendsMessage(d, action) {
			return invalidAs(apierr.CodeAppActionNeedsPerson, nil, "%s sends a message to someone outside: only a person presses it, so ask them to", action)
		}
	}
	return nil
}

func agentMaySet(def Definition, ch Change) error {
	for name := range ch.Data {
		f, _ := def.Collection.field(name)
		switch f.Type {
		case TypeAttachment, TypeSignature, TypeLocation:
			return invalidf("%s is a %s: only a person can capture one, leave it out", name, f.Type)
		}
	}
	return nil
}

type RowsPage struct {
	Rows       []map[string]any  `json:"rows"`
	NextCursor *string           `json:"next_cursor"`
	Total      int               `json:"total"`
	Aggregates []AggregateResult `json:"aggregates"`
}

//go:embed examples/*.json
var examplesFS embed.FS

type Example struct {
	Name       string     `json:"name"`
	Definition Definition `json:"definition"`
}

func Examples() ([]Example, error) {
	entries, err := examplesFS.ReadDir("examples")
	if err != nil {
		return nil, err
	}
	var all []Example
	for _, e := range entries {
		raw, err := examplesFS.ReadFile("examples/" + e.Name())
		if err != nil {
			return nil, err
		}
		var ex Example
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&ex); err != nil {
			return nil, fmt.Errorf("example %s: %w", e.Name(), err)
		}
		if ex.Definition, err = ex.Definition.Check(); err != nil {
			return nil, fmt.Errorf("example %s: %w", e.Name(), err)
		}
		all = append(all, ex)
	}
	return all, nil
}

type CatalogReference struct {
	Protocol          string                       `json:"protocol"`
	DefinitionVersion int                          `json:"definition_version"`
	Capabilities      []string                     `json:"capabilities"`
	Components        map[string]map[string]string `json:"components"`
	Functions         map[string]map[string]string `json:"functions"`
	Rules             []string                     `json:"rules"`
	Topics            map[string]string            `json:"topics"`
	Examples          []Example                    `json:"examples"`
}

type CatalogTopic struct {
	Topic string   `json:"topic"`
	Rules []string `json:"rules"`
}

var topicSummaries = map[string]string{
	"calculations":  "a number field the server works out from others, such as quantity times price: read it before adding one",
	"kanban":        "choice-field columns and moving records: read it before using Kanban",
	"series":        "series, Chart, and date filters for lists and summaries",
	"effects":       "effects (cards and documents made when a record is saved) and reminders: read it before adding either",
	"contributions": "the widgets and pin an app offers the Home page and the navigation: read it before adding contributions",
	"icons":         "drawing an Icon from an SVG path you write: read it before using Icon",
	"capture":       "photo, location, signature and barcode fields and their inputs: read it before using any of those field types",
}

func ReferenceTopic(name string) (CatalogTopic, bool) {
	rules, ok := topicRules[name]
	if !ok {
		return CatalogTopic{}, false
	}
	return CatalogTopic{Topic: name, Rules: rules}, true
}

func TopicNames() []string {
	names := make([]string, 0, len(topicRules))
	for name := range topicRules {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func Reference() (CatalogReference, error) {
	ex, err := Examples()
	if err != nil {
		return CatalogReference{}, err
	}
	for i := range ex {
		ex[i].Definition.Requires = []string{}
	}
	ref := CatalogReference{
		Protocol:          "A2UI " + ProtocolVersion + ": each component is {\"id\", \"component\", …props}; children are referred to by id",
		DefinitionVersion: DefinitionVersion,
		Capabilities:      Capabilities(),
		Components:        map[string]map[string]string{},
		Functions:         map[string]map[string]string{},
		Rules:             rules,
		Topics:            topicSummaries,
		Examples:          ex,
	}
	for name, spec := range components {
		ref.Components[name] = describeProps(spec)
	}
	for name, fn := range functions {
		args := describeProps(fn.args)
		args["(returns)"] = fn.returns
		ref.Functions[name] = args
	}
	return ref, nil
}

var rules = []string{
	`An app is {"name", "definition": {"components" or "screens"+"entry", "collection", "actions", "summaries", "series"?, "contributions"?}}. definition_version is 3 (leave it out); a definition that says 1 can't use screens, time or choice fields, rules, navigation, series or contributions, and version 2 can't use integrations.`,
	`components: the screen of an app with one, at most 300; one has the id "root". Use only the components and props listed; anything else is refused. Screens is the server's own and can't be used.`,
	`screens: an app with several has "screens": [{"name", "root", "record"?, "components"}] and "entry" (the screen it opens on) instead of components, at most 12 screens and 300 components in all. Component ids are unique across the screens (not "root", which is the server's), a screen's "root" is the id of its root component, and a component refers only to its own screen's.`,
	`Moving between screens: an action {"kind": "navigate", "screen": "<name>"} that a Button's event names, with no context; for a screen with "record": true the event's context is {"id": <the row's id>} (a path such as {"path": "id"} in a List template, or "/record/id" on a detail screen) and the screen shows that row at /record (id, _revision and the fields). Navigating changes no row and keeps /draft, so what was typed survives. An insert, update or delete may add "then": "<screen>" to open one after it runs.`,
	`Dynamic values are a literal, a data binding {"path": "/abs/path"}, or a function call {"call", "args"}. A child list is ["id", …] or a template {"componentId", "path": "/items"} drawing the component once per row; inside it, paths like "amount" or "id" are the row's.`,
	`The data model: /items is the rows, each with its "id" and the collection's fields; /draft is an empty form to bind inputs to; /screen is the screen shown; each summary is at /<name>, as text; each series is at /<name> (see the series topic).`,
	`collection.fields: [{"name", "type": "string"|"number"|"boolean"|"date"|"time"|"choice"|"attachment"|"location"|"signature"|"barcode", "required"?, "required_when"? (a rule), "max_length"? (string, default 1000, at most 10000), "min"?/"max"? (number), "calculation"? (number: see the calculations topic), "options"? (choice: 1 to 50 different texts), "option_labels"? (choice: {"<option>": "<label>"}, how a stored value reads to people)}], at most 50; a date is YYYY-MM-DD, a time HH:MM (24-hour); names are lowercase letters, digits and _, not id, items or draft. Bind a time to a DateTimeInput with enableTime true and enableDate false; a choice to a ChoicePicker with variant "mutuallyExclusive" and the same options (a value outside them is refused). A row's choice holds the stored option text ("food"), which a Text bound to the field shows: to show the label ("Food"), give the field option_labels and bind to "_labels/<field>" in a List template or "/record/_labels/<field>" on a detail screen (the stored text where no label is given; a label never changes what is stored or what a rule compares). Text fields get a dictation button of their own; you do nothing for it.`,
	`Rules are tiny and declarative, never code: {"field", "op": "eq"|"ne"|"lt"|"lte"|"gt"|"gte", "value": a literal of the field's type} or {"all": [rules]} or {"any": [rules]}, nested at most 3 deep, at most 16 parts; ordering is for number, date and time fields, and a field with no value equals nothing. A field's "required_when" makes it required when its rule holds of the row: the server enforces it on every insert and update, whatever is shown. The Show component {"when": rule, "source"?: "draft" (default, the form at /draft) | "record" (a detail screen's record) | "item" (the current row in a List template), "child": id} draws its child only while the rule holds: it hides an input and never limits what the server accepts. A summary may add "where": a rule, to count or sum only some rows.`,
	`actions: {"<event name>": {"kind": "insert"|"update"|"delete"|"navigate", "screen"? (navigate), "then"? (the others)}}. A Button's action {"event": {"name", "context"}} must name one. insert adds a row from the context's fields and clears /draft; update changes the fields the context gives of the row whose "id" it gives; delete removes the row whose "id" it gives (the screen asks the person to confirm before it sends one).`,
	`summaries: {"<name>": {"kind": "count"} | {"kind": "sum", "field": "<number field>"}}. See the series topic for date filters.`,
	`Saving a definition (create_app, update_app) saves the app's DRAFT and changes nothing people use: they keep the live release until the draft is published by a person or by publish_app at their request. A new app is not launchable until published.`,
	`Publishing checks the draft against the app's rows: removing a field that rows have values for, changing a field's type, making a field required that some row lacks, tightening its limits or a choice's options below a stored value, or giving a field with stored values a calculation or another one, needs the publisher to acknowledge it by name. So add fields as optional, and keep names and types of fields that have data.`,
	`Records: list_app_actions says which of the LIVE release's actions change records and what the user's roles allow, and run_app_action runs one as the user, as the app's own button would, if the release you listed (expected_release) is still the live one:an insert with the fields, an update with the row's id and the fields to change, a delete with the row's id. The user's roles, the collection's rules, the locks of captured values and the action's effects all apply; the user must ask for it, and each call changes data people use. You can't set a photo, a signature or a location. To change something the app doesn't offer, add an action to the draft; it is used once published.`,
	`Table lists the rows as a sortable table: {"items": {"path": "/items"} (exactly this), "columns": [{"field": a field's name, "label"}] (1 to 12; never a photo, signature or location), "label" (the caption, read by screen readers), "open"? (the name of a navigate action to a screen with "record": true: the first column then holds a button that opens the row's detail screen, so the action needs no context of your own), "sort"? (a field's name, same types) and "dir"? ("asc" default | "desc")}. It shows the first 200 rows and says how many more there are; a header click sorts what is shown. Only rows its viewer may read appear, and choice fields show their labels.`,
	`Calendar places the rows on a month by a date: {"items": {"path": "/items"} (exactly this), "date" (a date field), "time"? (a time field: shown on the day and used to order that day's rows), "title" (a string, barcode, choice or number field), "open"? (the name of a navigate action to a screen with "record": true: choosing a row opens its detail screen, so the action needs no context of your own), "label" (the caption, read by screen readers)}. It opens on the viewer's current month; previous, next and today move it, and that choice stays on the screen. Weeks start on the viewer's first day. A row with no date is counted and not drawn. It shows three rows on a day and the rest on demand, and on a phone the days that have rows. It does not change a date.`,
	`Topics: the rules of features not every app uses are not listed here but under "topics". Before you use one (series and Chart, effects and reminders, contributions, Kanban, Icon, calculated fields, photo, location, signature and barcode fields), call app_catalog again with {"topic": "<name>"} and follow the rules it returns; the server checks a definition by them whether or not you read them.`,
	`Image, Video, AudioPlayer and openUrl are not available: an app never loads or opens outside addresses.`,
	`MarkdownInput {"field": a string field, "label"?, "value": {"path": "/draft/<field>"} (or "/record/<field>" on a detail screen; nothing else is accepted)} writes Markdown, with a toolbar and a preview, into the string field; show what it stored with Markdown. Give the field a max_length up to 10000.`,
	`Markdown {"text"} shows formatted text (headings, lists, bold, italics, code, tables, task lists). Links show as text and never open, images show as links, and no HTML is made.`,
}

var topicRules = map[string][]string{
	"calculations": {
		`A calculated field is a number field with "calculation": {"op": "add"|"subtract"|"multiply", "fields": [2 to 8 number fields of this collection], "decimals": 0 to 6 (required; 2 for money)}, e.g. {"name": "total", "type": "number", "calculation": {"op": "multiply", "fields": ["quantity", "price"], "decimals": 2}}. subtract takes every later field from the first. There are no formulas, constants or other records. To chain steps, a calculated field may read another one declared before it. It takes no required, required_when, min or max: put those on the fields it reads.`,
		`The server alone works it out, on every insert and update from anywhere, exactly in decimal, rounded half away from zero. A field it reads that is empty means no value, never zero: make those fields required if the result must always be there. A result with more than 15 or 16 digits refuses the write. Whatever a screen, run_app_action or an import sends for it is ignored, and an action's "writes", a schedule's "values" and an integration's "set" can't name it.`,
		`Show it in a form with a TextField of variant "number" bound to {"path": "/draft/<field>"} (or "/record/<field>"): the screen draws it read-only and follows what is typed. Text, tables, rules, summaries, series and effects read it like any number field. No other input can be bound to it.`,
		`Publishing a new or changed calculation recalculates every stored record in the same step, each changed one with an entry in its history, and runs no effects. If a field that had stored values becomes calculated, or its calculation changes, those values are replaced: tell the user, and the publisher acknowledges it.`,
	},
	"kanban": {
		`Kanban shows the rows as cards in columns, one column per option of a choice field: {"items": {"path": "/items"} (exactly this), "field": a choice field, "title": a string, number, date, choice or barcode field, "label" (the board's name, read by screen readers), "details"?: [{"field", "label"}] (1 to 3; the same fields a Table column may name), "move"?: the name of an update action, "open"?: the name of a navigate action to a screen with "record": true}. A move sends that update with the row's id and the choice field set to the option, or null to clear it. Without move the board is read-only. Who may move is the app's roles, the same as any other update: the collection's rules, the action's effects and the record's history all apply. A move whose action creates a payment link is refused.`,
	},
	"series": {
		`A series is at /<name> as {"x":[{"key":"2026-11","label":"2026-11"}],"series":[{"key":"","label":"","values":[3]}]}. It is computed over every row the viewer may read, including rows outside /items.`,
		`A summary can name a date field in "day_of" or "month_of" to include the viewer's current day or month (the viewer's own time zone, UTC when it is not known). These filters are mutually exclusive. To show today's readable rows in a List, set "items_day_of" on the definition to a date field and bind the list's children to "/_items_today". The list at "/items" and the chart series keep their own behavior. Offline, the device supplies the day in its own time zone.`,
		`series (up to 10):{"<name>": {"kind":"count"|"sum"|"avg", "field":"<number field>" (sum/avg only), "group_by":"<choice|boolean|string|date field>", "bucket":"day"|"week"|"month" (required for dates), "last": 12 (date buckets, 1 to 90, ending at current bucket), "split_by":"<choice or boolean field>"?, "where":<rule>?}}. Choice groups follow option order; boolean groups are false then true; text groups keep the 20 most frequent values and combine the rest as other. Date buckets are the viewer's days, weeks and months (UTC when the time zone is not known) and weeks start Monday. A split makes one line per choice option or boolean value. An average with no matching rows is null.`,
		`Chart draws a declared series: {"component": "Chart", "data": {"path": "/<series name>"}, "variant"? ("line" default | "bar" | "area"), "label" (the chart's name, its caption and what screen readers read), "stacked"? (bar and area with several series: one on top of the next), "unit"? (text after the numbers)}. Declare the data under series first and bind to it: a Chart draws nothing but a series' value, up to 6 lines or bar groups with a legend, and lists every number in a table for screen readers. Colours are the theme's; an app never sets them.`,
	},
	"effects": {
		`effects: an insert or update may add "effects": [...] (at most 5), work on boards and documents done once the record is saved. The kinds are fixed, never a URL or a tool name:{"kind": "create_card", "name"?, "when"?, "space_id", "board_id", "column"?, "title", "body"?, "docs"?}, {"kind": "update_card", "card": <the name of a create_card effect>, "column"}, {"kind": "create_document", "space_id", "path", "content"?} (path ends in .md) and {"kind": "open_route", "route": "board"|"card"|"document", …}. title, body, content and path are templates: {{field}} is a field of the collection and {{id}} the record's number, no expressions. "when" is a rule over the record as the change leaves it (e.g. only when "result" is "fail"). The server does them afterwards, once each however often a request is repeated, as the user who acted and only if they may then: the app gives no one any access. A failed effect is shown on the app, and that user retries it. Space and board are IDs from list_spaces and list_boards that you and the publisher can write.`,
		`reminders (optional, definition version 3, at most 3): "reminders": [{"name", "date": a date field, "time"?: a time field, "at"?: "HH:MM" (if no time field or it is empty; default 09:00), "title": a template like the effects' ({{field}} and {{id}} only), "where"?: a rule}] tells a record's creator, in their inbox and by push or email if they chose those, at that date and time in their own time zone, only while they may still read the record; a push never carries the record's data. A changed or deleted record moves or cancels its reminder. It reminds no one else and never repeats.`,
	},
	"contributions": {
		`contributions (optional): what the app offers the Home page and the navigation, never markup or addresses:{"widgets"?: [{"id", "title", "kind": "summaries"|"screen"|"shortcut", "size"?: "small"|"medium"|"large", "summaries"? (kind summaries: 1 to 4 of {"summary": a summary's name, "label"}), "screen"? (kind screen: a screen that shows no record, so the app needs "screens")}], at most 6, "pin"?: {"label", "screen"?}}. Titles and labels are plain one-line text (60, 40 and 30 characters at most). People choose their own widgets and pins; a widget shows only what its viewer may read and runs only what they may do, so a contribution grants nothing.`,
	},
	"icons": {
		`Icons: an Icon's name is {"svgPath": "<path data>"}, one SVG path you write on a 24 by 24 view box (0 0 24 24), filled in the text's colour (nonzero fill; cut a hole by drawing it the other way round). Only path data is accepted: it starts with M or m and holds only the commands MLHVCSQTAZ (either case), numbers, commas and spaces, at most 2000 characters; no quotes, tags, URLs or styles. Examples: a plus {"svgPath": "M10 4h4v6h6v4h-6v6h-4v-6H4v-4h6z"}, a back arrow {"svgPath": "M3 12l8-8v5h10v6H11v5z"}. Beside a label, put the icon and a Text in a Row: the icon is decoration. A Button (or a Modal's trigger) that shows only an icon needs "accessibility": {"label": "<what it does>"} on it. An icon name (add, delete, …) has no drawing and shows as the plain word or nothing; don't use names in new apps`,
	},
	"capture": {
		`Photos: a collection field {"name", "type": "attachment", "max_files"? (1 to 10, default 1), "max_bytes"? (per file, at most 16 MiB, default 8 MiB), "required"?} holds JPEG, PNG or GIF pictures, which people upload with the PhotoInput component {"field": "<that field>", "label"?, "value": {"path": "/draft/<field>"}} (camera or library; on a detail screen with "source": "record" use "/record/<field>" and an update action whose context gives the field) and see with Photos {"value": {"path": "<field>"} inside a List template, or "/record/<field>", "label"?}, which draws thumbnails from this server. The action's context passes the field's binding like any other. An attachment field can't be used in a rule and is stored as a list of attachment ids; only people who may read the record can fetch the pictures. You can read their ids and metadata (list_app_rows) but cannot upload, read or attach a picture.`,
		`Capture fields: a "location" field {"name", "type": "location", "capture"? ("button", the default, or "submit"), "editable"?, "required"?} holds {lat, lon, accuracy_m, captured_at, source: "device"|"manual"}, which people take with the LocationInput component {"field", "label"?, "value": {"path": "/draft/<field>"}, "readOnly"? (only shows what is stored)}: the browser asks for the position once, on the person's button or (capture "submit") when they press the form's submit button, never in the background; where it can't (denied, no support) the person types the coordinates, stored as source "manual". For capture "submit" the Button's event context must pass the field under its own name ({"<field>": {"path": "/draft/<field>"}}). A "signature" field {"name", "type": "signature", "max_bytes"?, "editable"?} holds one PNG, drawn (or confirmed by typing a name) with SignatureInput {"field", "label"?, "value": {"path": "/draft/<field>"}, "readOnly"?} and stored like a photo; show it with Photos. A stored location or signature is evidence: the server refuses every later change or clearing of it, from anywhere, unless the field says "editable": true. A "barcode" field {"name", "type": "barcode", "format"? (aztec, codabar, code_39, code_93, code_128, data_matrix, ean_8, ean_13, itf, pdf417, qr_code, upc_a, upc_e), "max_length"?} holds the text of a code, scanned with the camera where the browser can, otherwise typed, with BarcodeInput {"field", "label"?, "value": {"path": "/draft/<field>"}}; ean_8, ean_13 and upc_a are checked as digits with their check digit. None of the three can be used in a rule except a barcode (eq, ne); a location or a signature can't be filtered or sorted by. You can read these values (list_app_rows) but cannot capture them.`,
	},
}

func describeProps(spec map[string]prop) map[string]string {
	out := map[string]string{}
	for name, p := range spec {
		d := kindNames[p.kind]
		switch {
		case p.kind == kEnum:
			d = fmt.Sprintf("one of %q", p.values)
		case (p.kind == kField || p.kind == kActionRef) && len(p.values) > 0:
			d += " of " + strings.Join(p.values, ", ")
		}
		if p.required {
			d += " (required)"
		}
		out[name] = d
	}
	return out
}

var kindNames = map[kind]string{
	kString: "string", kNumber: "number", kInteger: "integer ≥ 0", kBool: "boolean",
	kDynString: "dynamic string", kDynNumber: "dynamic number", kDynBool: "dynamic boolean",
	kDynStringList: "dynamic list of strings", kDynValue: "dynamic value", kDynBoolList: "list of ≥ 2 dynamic booleans",
	kComponentID: "component id", kChildList: "child list", kAction: `{"event": {"name", "context"}} or {"functionCall"}`,
	kChecks:        `[{"condition": dynamic boolean, "message"}]`,
	kAccessibility: `{"label"?, "description"?}`,
	kTabs:          `[{"title": dynamic string, "child": component id}], at least one`,
	kOptions:       `[{"label": dynamic string, "value": string}]`,
	kIconName:      `{"svgPath": "<SVG path data on a 24 by 24 view box>"}: see the rule on icons`,
	kRule:          `a rule: {"field", "op", "value"}, {"all": [rule, …]} or {"any": [rule, …]}, as in required_when`,
	kScreenRefs:    `[{"name", "child": component id}]`,
	kField:         "the name of a field of the collection, of the types listed",
	kActionRef:     "the name of one of the app's actions, of the kinds listed",
	kColumns:       `[{"field": the name of a string, number, boolean, date, time, choice or barcode field, "label": dynamic string}], 1 to 12`,
	kKanbanDetails: `[{"field": the name of a string, number, boolean, date, time, choice or barcode field, "label": dynamic string}], 1 to 3`,
}
