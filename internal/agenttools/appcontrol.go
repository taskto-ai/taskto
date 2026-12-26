package agenttools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentprivate"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/appguide"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/secretscan"
	"taskto.ai/taskto/internal/uploadscan"
)

type AppWindows interface {
	Open(workspace, user int64, path string) (int, error)
	Run(workspace, user int64, command string) (int, error)
	Changed(workspace, user int64) (int, error)
}

type AppSettings interface {
	Standing(ctx context.Context, workspace, user int64) (auth.Standing, error)
	OwnSettings(ctx context.Context, user int64) (auth.OwnSettings, error)
	ChangeOwnSettings(ctx context.Context, user int64, change auth.OwnSettingsChange) (auth.OwnSettings, error)
	WorkspaceSettings(ctx context.Context, workspace int64) (auth.WorkspaceSettings, error)
	ChangeWorkspaceSettings(ctx context.Context, workspace, user int64, change auth.WorkspaceSettingsChange) error
}

type UploadScan interface {
	Get(ctx context.Context, workspace int64) (uploadscan.Setting, error)
}

type AppControl struct {
	Accounts   AppSettings
	UploadScan UploadScan
	Windows    AppWindows
	PublicURL  string
}

func (s *Service) SetAppControl(control AppControl) { s.control.Store(&control) }

func (s *Service) appControl() AppControl {
	if control := s.control.Load(); control != nil {
		return *control
	}
	return AppControl{}
}

var appControlTools = map[string]bool{
	"open_in_app":               true,
	"run_app_command":           true,
	"update_my_settings":        true,
	"update_workspace_settings": true,
}

func IsAppControlTool(name string) bool { return appControlTools[name] }

var (
	appControlOffRefusal = &Refusal{Status: http.StatusForbidden, Code: apierr.CodeTokenAppControlOff,
		Message: "this access token can't open screens or change settings: its owner turns that on in Settings → Access tokens"}
	appControlAbsentRefusal = &Refusal{Status: http.StatusForbidden, Code: apierr.CodeAppControlUnattended,
		Message: "screens are opened and settings changed only in a conversation its owner started and is in, never from a routine, an app or a delegated conversation"}
	appControlUnavailable = &Refusal{Status: http.StatusServiceUnavailable, Message: "this server has no settings or window service for agents"}
)

func (s *Service) admitAppControl(ctx context.Context, c Caller) error {
	if c.Assistant != nil || c.OnComputer {
		return appControlAbsentRefusal
	}
	if c.Token != "" && c.Conversation == 0 {
		if !c.AppControl {
			return appControlOffRefusal
		}
		return nil
	}
	if (!c.Chat && !c.CLITurn) || c.Conversation < 1 || c.Token != "" || s.o.DB == nil {
		return appControlAbsentRefusal
	}
	var present bool
	err := s.o.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations
		WHERE id = ? AND workspace_id = ? AND owner_id = ? AND origin_kind IS NULL)`, c.Conversation, c.Workspace, c.User).Scan(&present)
	if err != nil {
		return err
	}
	if !present {
		return appControlAbsentRefusal
	}
	return nil
}

func (s *Service) viewer(ctx context.Context, c *call) (appguide.Viewer, error) {
	if s.appControl().Accounts == nil {
		return appguide.Viewer{}, appControlUnavailable
	}
	standing, err := s.appControl().Accounts.Standing(ctx, c.Workspace, c.User)
	if err != nil {
		return appguide.Viewer{}, err
	}
	if !standing.Member {
		return appguide.Viewer{}, errNotFound
	}
	return appguide.Viewer{Admin: standing.Admin, Operator: standing.Operator, OrgAdmin: standing.OrgAdmin, Computers: standing.Computers}, nil
}

type guideTopic struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

func (s *Service) appGuide(_ context.Context, _ *call, args json.RawMessage) (any, error) {
	var a struct {
		Topic string `json:"topic"`
		Query string `json:"query"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Topic != "" {
		if a.Query != "" {
			return nil, invalidf("pass topic or query, not both")
		}
		topic, ok := appguide.FindTopic(a.Topic)
		if !ok {
			return nil, invalidf("no topic %q: call app_guide with no arguments for the list", a.Topic)
		}
		return topic, nil
	}
	found := appguide.Search(a.Query)
	topics := make([]guideTopic, 0, len(found))
	for _, t := range found {
		topics = append(topics, guideTopic{ID: t.ID, Title: t.Title, Summary: t.Summary})
	}
	return struct {
		Topics []guideTopic `json:"topics"`
	}{topics}, nil
}

type screenEntry struct {
	ID    string `json:"id"`
	Area  string `json:"area"`
	Title string `json:"title"`
	Group string `json:"group,omitempty"`
	Path  string `json:"path"`
}

func (s *Service) listAppScreens(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		Area string `json:"area"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	switch a.Area {
	case "", appguide.AreaMain, appguide.AreaSettings, appguide.AreaAdmin, appguide.AreaServer:
	default:
		return nil, invalidf("area is main, settings, admin or server")
	}
	viewer, err := s.viewer(ctx, c)
	if err != nil {
		return nil, err
	}
	screens := []screenEntry{}
	for _, screen := range appguide.ScreensFor(viewer) {
		if a.Area == "" || a.Area == screen.Area {
			screens = append(screens, screenEntry{ID: screen.ID, Area: screen.Area, Title: screen.Title, Group: screen.Group, Path: screen.Path(c.Workspace)})
		}
	}
	return struct {
		Screens  []screenEntry      `json:"screens"`
		Commands []appguide.Command `json:"commands"`
	}{screens, appguide.Commands()}, nil
}

type openTarget struct {
	Screen   string `json:"screen"`
	Document *struct {
		SpaceID int64  `json:"space_id"`
		Path    string `json:"path"`
	} `json:"document"`
	Board *struct {
		SpaceID int64 `json:"space_id"`
		BoardID int64 `json:"board_id"`
		CardID  int64 `json:"card_id"`
	} `json:"board"`
	App *struct {
		SpaceID int64 `json:"space_id"`
		AppID   int64 `json:"app_id"`
	} `json:"app"`
	ConversationID int64 `json:"conversation_id"`
}

func (t openTarget) count() int {
	n := 0
	for _, set := range []bool{t.Screen != "", t.Document != nil, t.Board != nil, t.App != nil, t.ConversationID != 0} {
		if set {
			n++
		}
	}
	return n
}

func routeItem(workspace int64, section, item string) string {
	return "/w/" + strconv.FormatInt(workspace, 10) + "/" + section + "/" + url.PathEscape(item)
}

func (s *Service) openPath(ctx context.Context, c *call, t openTarget) (string, error) {
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	switch {
	case t.Screen != "":
		viewer, err := s.viewer(ctx, c)
		if err != nil {
			return "", err
		}
		screen, ok := appguide.FindScreen(t.Screen)
		if !ok || !screen.Offered(viewer) {
			return "", invalidf("no screen %q for this person: list_app_screens lists the ones they have", t.Screen)
		}
		return screen.Path(c.Workspace), nil
	case t.Document != nil:
		sp, err := s.space(ctx, c, t.Document.SpaceID)
		if err != nil {
			return "", err
		}
		if err := s.documentThere(ctx, sp, t.Document.Path); err != nil {
			return "", err
		}
		return routeItem(c.Workspace, "knowledge", id(sp.ID)+":"+t.Document.Path), nil
	case t.Board != nil:
		if err := s.boardSpace(ctx, c, t.Board.SpaceID); err != nil {
			return "", err
		}
		item := id(t.Board.SpaceID) + ":" + id(t.Board.BoardID)
		if t.Board.CardID != 0 {
			if _, err := s.o.Boards.ShowCard(ctx, actor(c), t.Board.SpaceID, t.Board.BoardID, t.Board.CardID); err != nil {
				return "", err
			}
			return routeItem(c.Workspace, "boards", item+":"+id(t.Board.CardID)), nil
		}
		all, err := s.o.Boards.ListAllBoards(ctx, actor(c), t.Board.SpaceID)
		if err != nil {
			return "", err
		}
		if !slices.ContainsFunc(all, func(b boards.Board) bool { return b.ID == t.Board.BoardID }) {
			return "", errNotFound
		}
		return routeItem(c.Workspace, "boards", item), nil
	case t.App != nil:
		if err := s.appSpace(ctx, c, t.App.SpaceID); err != nil {
			return "", err
		}
		if _, err := s.o.Apps.ShowApp(ctx, appsActor(c), t.App.SpaceID, t.App.AppID); err != nil {
			return "", err
		}
		return routeItem(c.Workspace, "apps", id(t.App.SpaceID)+"-"+id(t.App.AppID)), nil
	default:
		var owned bool
		err := s.o.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE id = ? AND workspace_id = ? AND owner_id = ?)`,
			t.ConversationID, c.Workspace, c.User).Scan(&owned)
		if err != nil {
			return "", err
		}
		if !owned {
			return "", errNotFound
		}
		return routeItem(c.Workspace, "conversations", id(t.ConversationID)), nil
	}
}

func (s *Service) documentThere(ctx context.Context, sp access.Space, path string) error {
	marks, err := agentprivate.Load(ctx, s.o.DB, sp)
	if err != nil {
		return err
	}
	if marks.Hidden(path) || knowledge.IsPersonalFile(sp, path) {
		return errNotFound
	}
	ctx = marks.Context(ctx)
	head, err := s.o.Knowledge.Head(ctx, sp)
	if err != nil {
		return err
	}
	if head == "" {
		return errNotFound
	}
	_, f, err := s.o.Knowledge.Open(ctx, sp, path, head)
	if errors.Is(err, knowledge.ErrNotFound) || errors.Is(err, knowledge.ErrInvalid) || errors.Is(err, knowledge.ErrNotKept) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	return f.Close()
}

type windowsReply struct {
	Path    string `json:"path,omitempty"`
	URL     string `json:"url,omitempty"`
	Command string `json:"command,omitempty"`
	Windows int    `json:"windows"`
	Note    string `json:"note"`
}

const (
	noteOpened   = "sent to the windows of the app the person has open: each opens it as a new tab of its desk, or, where it has no room for one, asks the person with a button; windows counts the windows it was sent to, not the tabs that opened"
	noteRan      = "sent to the windows of the app the person has open, which run it; windows counts the windows it was sent to, not the commands that finished, so don't send it again to make sure"
	noteNoWindow = "the person has no window of the app open and visible, so nothing happened there: give them the link, or ask them to open the app"
)

func (s *Service) openInApp(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var target openTarget
	if err := decode(args, &target); err != nil {
		return nil, err
	}
	if target.count() != 1 {
		return nil, invalidf("pass exactly one of screen, document, board, app and conversation_id")
	}
	if err := s.admitAppControl(ctx, c.Caller); err != nil {
		return nil, err
	}
	if s.appControl().Windows == nil {
		return nil, appControlUnavailable
	}
	path, err := s.openPath(ctx, c, target)
	if err != nil {
		return nil, err
	}
	windows, err := s.appControl().Windows.Open(c.Workspace, c.User, path)
	if err != nil {
		return nil, err
	}
	reply := windowsReply{Path: path, Windows: windows, Note: noteOpened}
	if s.appControl().PublicURL != "" {
		reply.URL = s.appControl().PublicURL + path
	}
	if windows == 0 {
		reply.Note = noteNoWindow
	}
	return reply, nil
}

func (s *Service) runAppCommand(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		Command string `json:"command"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	command, ok := appguide.FindCommand(a.Command)
	if !ok {
		return nil, invalidf("no command %q: list_app_screens lists the commands", a.Command)
	}
	if err := s.admitAppControl(ctx, c.Caller); err != nil {
		return nil, err
	}
	if s.appControl().Windows == nil {
		return nil, appControlUnavailable
	}
	if _, err := s.viewer(ctx, c); err != nil {
		return nil, err
	}
	windows, err := s.appControl().Windows.Run(c.Workspace, c.User, command.Palette)
	if err != nil {
		return nil, err
	}
	reply := windowsReply{Command: command.ID, Windows: windows, Note: noteRan}
	if windows == 0 {
		reply.Note = noteNoWindow
	}
	return reply, nil
}

type workspaceSettingsReply struct {
	auth.WorkspaceSettings
	UploadSecretScan string `json:"upload_secret_scan"`
}

type settingsReply struct {
	Mine               auth.OwnSettings       `json:"mine"`
	Workspace          workspaceSettingsReply `json:"workspace"`
	MayChangeWorkspace bool                   `json:"may_change_workspace"`
}

func (s *Service) workspaceSettings(ctx context.Context, workspace int64) (workspaceSettingsReply, error) {
	settings, err := s.appControl().Accounts.WorkspaceSettings(ctx, workspace)
	if err != nil {
		return workspaceSettingsReply{}, err
	}
	scan, err := s.appControl().UploadScan.Get(ctx, workspace)
	return workspaceSettingsReply{WorkspaceSettings: settings, UploadSecretScan: scan.Mode}, err
}

func (s *Service) showSettings(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	if err := decode(args, &struct{}{}); err != nil {
		return nil, err
	}
	if s.appControl().Accounts == nil || s.appControl().UploadScan == nil {
		return nil, appControlUnavailable
	}
	standing, err := s.appControl().Accounts.Standing(ctx, c.Workspace, c.User)
	if err != nil {
		return nil, err
	}
	if !standing.Member {
		return nil, errNotFound
	}
	mine, err := s.appControl().Accounts.OwnSettings(ctx, c.User)
	if err != nil {
		return nil, err
	}
	workspace, err := s.workspaceSettings(ctx, c.Workspace)
	if err != nil {
		return nil, err
	}
	return settingsReply{Mine: mine, Workspace: workspace, MayChangeWorkspace: standing.Admin}, nil
}

func (s *Service) updateMySettings(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		Locale   *string `json:"locale"`
		TimeZone *string `json:"time_zone"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Locale == nil && a.TimeZone == nil {
		return nil, invalidf("pass locale, time_zone or both")
	}
	if err := s.admitAppControl(ctx, c.Caller); err != nil {
		return nil, err
	}
	if s.appControl().Accounts == nil {
		return nil, appControlUnavailable
	}
	if _, err := s.viewer(ctx, c); err != nil {
		return nil, err
	}
	mine, err := s.appControl().Accounts.ChangeOwnSettings(ctx, c.User, auth.OwnSettingsChange{Locale: a.Locale, TimeZone: a.TimeZone})
	if err != nil {
		return nil, err
	}
	s.tellWindows(c)
	return struct {
		Mine auth.OwnSettings `json:"mine"`
	}{mine}, nil
}

func (s *Service) tellWindows(c *call) {
	if windows := s.appControl().Windows; windows != nil {
		_, _ = windows.Changed(c.Workspace, c.User)
	}
}

func (s *Service) updateWorkspaceSettings(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		Name             *string `json:"name"`
		CurrentName      *string `json:"current_name"`
		Locale           *string `json:"locale"`
		PublicLinks      *string `json:"public_links"`
		UploadSecretScan *string `json:"upload_secret_scan"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if (a.Name == nil) != (a.CurrentName == nil) {
		return nil, invalidf("pass current_name, the name show_settings gave, together with name")
	}
	if a.Name == nil && a.Locale == nil && a.PublicLinks == nil && a.UploadSecretScan == nil {
		return nil, invalidf("pass at least one of name, locale, public_links and upload_secret_scan")
	}
	if err := s.admitAppControl(ctx, c.Caller); err != nil {
		return nil, err
	}
	if s.appControl().Accounts == nil || s.appControl().UploadScan == nil {
		return nil, appControlUnavailable
	}
	viewer, err := s.viewer(ctx, c)
	if err != nil {
		return nil, err
	}
	if !viewer.Admin {
		return nil, &Refusal{Status: http.StatusForbidden, Code: apierr.CodeAdminOnly, Message: "only a workspace admin can do this"}
	}
	if a.UploadSecretScan != nil {
		if _, ok := secretscan.ParseMode(*a.UploadSecretScan); !ok {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeUploadScanInvalid, `upload_secret_scan is "off", "warn" or "block"`)
		}
	}
	var reply workspaceSettingsReply
	change := auth.WorkspaceSettingsChange{Name: a.Name, CurrentName: a.CurrentName, Locale: a.Locale, PublicLinks: a.PublicLinks}
	change.Also = func(ctx context.Context, tx *sql.Tx) error {
		if a.UploadSecretScan != nil {
			if _, err := uploadscan.SetTx(ctx, tx, c.Workspace, c.User, *a.UploadSecretScan); err != nil {
				return err
			}
		}
		settings, err := auth.WorkspaceSettingsIn(ctx, tx, c.Workspace)
		if err != nil {
			return err
		}
		mode, err := uploadscan.ModeIn(ctx, tx, c.Workspace)
		reply = workspaceSettingsReply{WorkspaceSettings: settings, UploadSecretScan: string(mode)}
		return err
	}
	if err := s.appControl().Accounts.ChangeWorkspaceSettings(ctx, c.Workspace, c.User, change); err != nil {
		return nil, err
	}
	s.tellWindows(c)
	return struct {
		Workspace workspaceSettingsReply `json:"workspace"`
	}{reply}, nil
}
