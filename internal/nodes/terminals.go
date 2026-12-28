package nodes

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/deskterm"
	"taskto.ai/taskto/internal/nodefolders"
)

const (
	terminalsPerComputer = 4
	terminalsPerPerson   = 8
	terminalEndWait      = 15 * time.Second
	terminalSweepWait    = 10 * time.Second

	ComputerTerminalOn          = "on"
	ComputerTerminalOff         = "off"
	ComputerTerminalOffline     = "offline"
	ComputerTerminalUnsupported = "unsupported"
	ComputerTerminalUnknown     = "unknown"
)

var (
	errTerminalServerOff   = apierr.New(http.StatusForbidden, apierr.CodeNodeTerminalServerOff, "this server doesn't allow terminals on computers")
	errTerminalSettingOff  = apierr.New(http.StatusConflict, apierr.CodeNodeTerminalOff, "the terminal isn't turned on for this computer in Settings")
	errTerminalComputerOff = apierr.New(http.StatusConflict, apierr.CodeNodeTerminalComputerOff, "terminals aren't turned on at this computer: run taskto node terminal on there")
	errTerminalNotThere    = apierr.New(http.StatusConflict, apierr.CodeNodeTerminalUnsupported, "this computer's taskto has no terminals")
	errTerminalNodeOffline = apierr.New(http.StatusConflict, apierr.CodeNodeOffline, "this computer isn't connected: check that it is on and online")
	errTerminalFolderGone  = apierr.New(http.StatusConflict, apierr.CodeNodeTerminalFolderGone, "that folder isn't on this computer any more")
	errTerminalLimit       = apierr.New(http.StatusConflict, apierr.CodeNodeTerminalLimit, "too many terminals are open")
	errTerminalBusy        = apierr.New(http.StatusConflict, apierr.CodeNodeTerminalBusy, "this computer is about to update taskto: try again in a moment")
	errTerminalPaused      = apierr.New(http.StatusConflict, apierr.CodeNodePaused, "this computer is paused: resume it there, then try again")
	errTerminalUnsafe      = apierr.New(http.StatusConflict, apierr.CodeNodeAccountUnsafe, "this computer's account can act as an administrator, or that could not be checked, so no terminal opens there")
	errTerminalFailed      = apierr.New(http.StatusBadGateway, apierr.CodeNodeTerminalFailed, "the terminal didn't start")
	errTerminalNotFound    = apierr.New(http.StatusNotFound, apierr.CodeNodeTerminalNotFound, "no such terminal")
	errTerminalRequest     = apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, "the kind, the folder, the account or the size of the terminal is not valid")
	errTerminalNoSignIns   = apierr.New(http.StatusConflict, apierr.CodeCLIWorkersOff, "coding agents are off on this server")
	errTerminalSignedOut   = apierr.New(http.StatusUnauthorized, apierr.CodeNotLoggedIn, "session required")

	errTerminalAnswered = errors.New("the request was answered")
)

type ComputerTerminals struct {
	Enabled        bool               `json:"enabled"`
	On             bool               `json:"on"`
	Computer       string             `json:"computer"`
	PasswordNeeded bool               `json:"password_needed"`
	Terminals      []ComputerTerminal `json:"terminals" apitypes:"nonnull"`
}

type ComputerTerminal struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Folder     string `json:"folder"`
	Account    string `json:"account"`
	OpenedAt   string `json:"opened_at"`
	Attachable bool   `json:"attachable"`
}

type OpenedTerminal struct {
	ID string `json:"id"`
}

type SignIns interface {
	SignInOn(ctx context.Context, user, node int64, account string) (cli cliworker.CLI, number int, check func(context.Context) error, err error)
}

func (s *Service) SetSignIns(accounts SignIns) { s.signIns = accounts }

type deskTerminals struct {
	hub    *deskterm.Hub
	scheme string
	waits  terminalWaits
}

func (s *Service) EnableTerminals(insecure bool) {
	s.enableTerminals(insecure, usualTerminalWaits, deskterm.Options{})
}

func (s *Service) enableTerminals(insecure bool, waits terminalWaits, o deskterm.Options) {
	o.PerTarget, o.PerPerson = terminalsPerComputer, terminalsPerPerson
	scheme := "https"
	if insecure {
		scheme = "http"
	}
	s.desk = &deskTerminals{hub: deskterm.New(o), scheme: scheme, waits: waits}
}

func terminalSwitch(ctx context.Context, q rowQuerier, user, node int64) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT t.id FROM node_terminals t JOIN nodes n ON n.id=t.node_id AND n.user_id=t.user_id JOIN users u ON u.id=t.user_id WHERE t.node_id=? AND t.user_id=? AND `+routeUsableSQL, node, user).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func (s *Service) terminalClient(user, node int64) *terminalClient {
	return &terminalClient{user: user, waits: s.desk.waits, to: func() http.RoundTripper {
		if c := s.reg.Client(user, node); c != nil {
			return c
		}
		return nil
	}}
}

func terminalReply(err error) error {
	var refusal *terminalRefusal
	switch {
	case errors.Is(err, errTerminalOffline):
		return errTerminalNodeOffline
	case errors.Is(err, errTerminalUnsupported):
		return errTerminalNotThere
	case errors.As(err, &refusal):
		switch refusal.code {
		case "terminals_off":
			return errTerminalComputerOff
		case "unsupported", "kind_unsupported":
			return errTerminalNotThere
		case "folder_gone":
			return errTerminalFolderGone
		case "limit":
			return errTerminalLimit
		case "paused":
			return errTerminalPaused
		case "unsafe_account":
			return errTerminalUnsafe
		case "busy", "closed":
			return errTerminalBusy
		}
		return errTerminalFailed
	case errors.Is(err, errTerminalBadReply):
		return errTerminalFailed
	}
	return err
}

func computerTerminalState(report terminalReport, err error) string {
	switch {
	case err == nil && report.on:
		return ComputerTerminalOn
	case err == nil:
		return ComputerTerminalOff
	}
	err = terminalReply(err)
	switch {
	case errors.Is(err, errTerminalNodeOffline):
		return ComputerTerminalOffline
	case errors.Is(err, errTerminalNotThere):
		return ComputerTerminalUnsupported
	}
	return ComputerTerminalUnknown
}

func (s *Service) computerTerminals(ctx context.Context, owner deskterm.Owner) (ComputerTerminals, error) {
	out := ComputerTerminals{Enabled: s.desk != nil, Computer: ComputerTerminalUnknown, Terminals: []ComputerTerminal{}}
	if err := chooseCheck(ctx, s.db, owner.User, owner.Target); err != nil {
		return out, err
	}
	on, err := terminalSwitch(ctx, s.db, owner.User, owner.Target)
	if err != nil {
		return out, err
	}
	out.On = on != 0
	if s.desk == nil {
		return out, nil
	}
	out.PasswordNeeded = !s.desk.hub.Proved(owner)
	out.Computer = computerTerminalState(s.terminalClient(owner.User, owner.Target).list(ctx))
	for _, t := range s.desk.hub.List(owner.User, owner.Target) {
		shown := ComputerTerminal{ID: t.ID, Kind: t.Kind, OpenedAt: t.Opened.UTC().Format(time.RFC3339), Attachable: t.Login == owner.Login}
		if t.Kind == terminalKindSignIn {
			shown.Account = t.Label
		} else {
			shown.Folder = t.Label
		}
		out.Terminals = append(out.Terminals, shown)
	}
	return out, nil
}

func (s *Service) setTerminalIn(ctx context.Context, tx *sql.Tx, user, node int64, on bool) error {
	if err := chooseCheck(ctx, tx, user, node); err != nil {
		return err
	}
	var res sql.Result
	var err error
	if on {
		res, err = tx.ExecContext(ctx, `INSERT INTO node_terminals(node_id,user_id,turned_on_at) VALUES(?,?,?) ON CONFLICT(node_id) DO NOTHING`, node, user, s.now().UnixMilli())
	} else {
		res, err = tx.ExecContext(ctx, `DELETE FROM node_terminals WHERE node_id=? AND user_id=?`, node, user)
	}
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.NodeTerminalChanged, TargetType: audit.TargetNode, Target: node, Details: audit.Details{"on": on}})
}

func (s *Service) turnTerminalOff(ctx context.Context, user, node int64) error {
	if err := s.write(ctx, func(tx *sql.Tx) error { return s.setTerminalIn(ctx, tx, user, node, false) }); err != nil {
		return err
	}
	if s.desk != nil {
		ctx, cancel := context.WithTimeout(ctx, terminalEndWait)
		defer cancel()
		s.desk.hub.EndTarget(ctx, user, node, deskterm.TurnedOff)
	}
	return nil
}

func (s *Service) recordTerminalEnd(ctx context.Context, user, node int64, reason deskterm.Reason, minutes int64) {
	for {
		err := s.write(ctx, func(tx *sql.Tx) error {
			return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.NodeTerminalEnded, TargetType: audit.TargetNode, Target: node,
				Details: audit.Details{"reason": string(reason), "minutes": minutes}})
		})
		if err == nil {
			return
		}
		if !sleep(ctx, s.desk.waits.retry) {
			slog.WarnContext(ctx, "nodes: the end of a terminal was not recorded", "err", err)
			return
		}
	}
}

type terminalOpenBody struct {
	reauthBody
	Kind    string `json:"kind"`
	Folder  string `json:"folder"`
	Account string `json:"account"`
	Cols    uint16 `json:"cols"`
	Rows    uint16 `json:"rows"`
}

func (b terminalOpenBody) valid() bool {
	if !b.size().Valid() {
		return false
	}
	switch b.Kind {
	case terminalKindShell:
		return b.Account == "" && (b.Folder == terminalHome || nodefolders.ValidID(b.Folder))
	case terminalKindSignIn:
		return b.Account != "" && b.Folder == ""
	}
	return false
}

func (b terminalOpenBody) label() string {
	if b.Kind == terminalKindSignIn {
		return b.Account
	}
	return b.Folder
}

func (s *Service) terminalStart(ctx context.Context, owner deskterm.Owner, body terminalOpenBody) (terminalStart, error) {
	if body.Kind != terminalKindSignIn {
		return terminalStart{kind: body.Kind, folder: body.Folder}, nil
	}
	if s.signIns == nil {
		return terminalStart{}, errTerminalNoSignIns
	}
	cli, number, check, err := s.signIns.SignInOn(ctx, owner.User, owner.Target, body.Account)
	return terminalStart{kind: body.Kind, folder: terminalHome, cli: cli, number: number, check: check}, err
}

func (t terminalStart) details() audit.Details {
	details := audit.Details{"kind": t.kind}
	if t.kind == terminalKindSignIn {
		details["cli"] = string(t.cli)
	}
	return details
}

func (t terminalStart) over(ctx context.Context) {
	if t.check == nil {
		return
	}
	if err := t.check(ctx); err != nil {
		slog.WarnContext(ctx, "nodes: a sign-in terminal ended and the account could not be checked")
	}
}

func (b terminalOpenBody) size() deskterm.Size { return deskterm.Size{Cols: b.Cols, Rows: b.Rows} }

func (s *Service) openTerminal(w http.ResponseWriter, r *http.Request, accounts *auth.Service, owner deskterm.Owner, body terminalOpenBody) (string, error) {
	hub, client := s.desk.hub, s.terminalClient(owner.User, owner.Target)
	on, err := terminalSwitch(r.Context(), s.db, owner.User, owner.Target)
	if err != nil {
		return "", err
	}
	if on == 0 {
		return "", errTerminalSettingOff
	}
	start, err := s.terminalStart(r.Context(), owner, body)
	if err != nil {
		return "", err
	}
	record := func(ctx context.Context, tx *sql.Tx) error {
		if now, err := terminalSwitch(ctx, tx, owner.User, owner.Target); err != nil {
			return err
		} else if now != on {
			return errTerminalSettingOff
		}
		return audit.Record(ctx, tx, audit.Event{Actor: owner.User, Action: audit.NodeTerminalOpened, TargetType: audit.TargetNode, Target: owner.Target, Details: start.details()})
	}
	return hub.Open(deskterm.Request{
		Owner: owner, Kind: body.Kind, Label: body.label(),
		Watch: func(ctx context.Context, every time.Duration) (context.Context, context.CancelFunc) {
			return accounts.WatchSession(r.WithContext(ctx), every)
		},
		Access: func(ctx context.Context) (deskterm.Reason, error) {
			now, err := terminalSwitch(ctx, s.db, owner.User, owner.Target)
			if err == nil && now != on {
				return deskterm.AccessLost, nil
			}
			return "", err
		},
		Record: func() error {
			if err := s.computerReady(r.Context(), hub, client, owner.Target); err != nil {
				return err
			}
			if hub.Proved(owner) {
				return s.write(r.Context(), func(tx *sql.Tx) error { return record(r.Context(), tx) })
			}
			ok, err := accounts.Reauthenticate(w, r, body.Password, body.Code, func(ctx context.Context, tx *sql.Tx, _ int64) error { return record(ctx, tx) })
			if err != nil {
				return err
			}
			if !ok {
				return errTerminalAnswered
			}
			hub.Prove(owner)
			return nil
		},
		Start: func(ctx context.Context) (string, deskterm.Shell, error) {
			sent := client.to() != nil
			id, err := client.open(ctx, start, body.size())
			if err != nil {
				if sent && !errors.As(err, new(*terminalRefusal)) {
					return "", nil, errors.Join(deskterm.ErrUnconfirmed, terminalReply(err))
				}
				return "", nil, terminalReply(err)
			}
			return id, newRemoteTerminal(client, id), nil
		},
		Ended: func(ctx context.Context, reason deskterm.Reason, minutes int64) {
			s.recordTerminalEnd(ctx, owner.User, owner.Target, reason, minutes)
		},
		After: start.over,
	})
}

func (s *Service) computerReady(ctx context.Context, hub *deskterm.Hub, client *terminalClient, node int64) error {
	report, err := client.list(ctx)
	if err != nil {
		return terminalReply(err)
	}
	if !report.on {
		return errTerminalComputerOff
	}
	ctx, cancel := context.WithTimeout(ctx, terminalSweepWait)
	defer cancel()
	for _, id := range hub.Unknown(node, report.ids) {
		_ = client.close(ctx, id)
	}
	return nil
}

func lostLogin(accounts *auth.Service, r *http.Request, owner deskterm.Owner) error {
	login, err := accounts.SessionPublicID(r)
	switch {
	case err != nil:
		return err
	case login == owner.Login:
		return deskterm.ErrStop
	}
	return deskterm.ErrLogin
}

func terminalOpenFailure(err error) error {
	switch {
	case errors.Is(err, deskterm.ErrLimit):
		return errTerminalLimit
	case errors.Is(err, deskterm.ErrLogin):
		return errTerminalSignedOut
	case errors.Is(err, deskterm.ErrAccess), errors.Is(err, deskterm.ErrEnded):
		return errTerminalSettingOff
	case errors.Is(err, deskterm.ErrStop):
		return errTerminalBusy
	case errors.Is(err, deskterm.ErrUnconfirmed) && !errors.As(err, new(*apierr.Error)):
		return errTerminalFailed
	}
	return err
}

func withoutToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("Authorization")) != 0 {
			apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "session required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Service) terminalRoutes(mux *http.ServeMux, accounts *auth.Service, manage func(http.HandlerFunc) http.Handler) {
	const path = "/api/me/nodes/{node}/terminals"
	route := func(pattern string, needsServer bool, next func(http.ResponseWriter, *http.Request, deskterm.Owner)) {
		handler := manage(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			u, _ := auth.UserFrom(r.Context())
			node := s.ownNode(w, r, u.ID)
			if node == 0 {
				return
			}
			login, err := accounts.SessionPublicID(r)
			switch {
			case err != nil:
				nodeFail(w, err)
			case login == "":
				nodeFail(w, errTerminalSignedOut)
			case needsServer && s.desk == nil:
				nodeFail(w, errTerminalServerOff)
			default:
				next(w, r, deskterm.Owner{User: u.ID, Login: login, Target: node})
			}
		})
		mux.Handle(pattern, withoutToken(handler))
	}
	route("GET "+path, false, func(w http.ResponseWriter, r *http.Request, owner deskterm.Owner) {
		list, err := s.computerTerminals(r.Context(), owner)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusOK, list)
	})
	route("PUT /api/me/nodes/{node}/terminal", false, func(w http.ResponseWriter, r *http.Request, owner deskterm.Owner) {
		s.handleTerminalSwitch(w, r, accounts, owner)
	})
	route("POST "+path, true, func(w http.ResponseWriter, r *http.Request, owner deskterm.Owner) {
		var body terminalOpenBody
		if !nodeDecode(w, r, &body, 16<<10) {
			return
		}
		if !body.valid() {
			nodeFail(w, errTerminalRequest)
			return
		}
		id, err := s.openTerminal(w, r, accounts, owner, body)
		if errors.Is(err, errTerminalAnswered) {
			return
		}
		if errors.Is(err, deskterm.ErrLogin) {
			err = lostLogin(accounts, r, owner)
		}
		if err != nil {
			nodeFail(w, terminalOpenFailure(err))
			return
		}
		nodeJSON(w, http.StatusCreated, OpenedTerminal{ID: id})
	})
	route("DELETE "+path+"/{terminal}", true, func(w http.ResponseWriter, r *http.Request, owner deskterm.Owner) {
		ctx, cancel := context.WithTimeout(r.Context(), terminalEndWait)
		defer cancel()
		if !s.desk.hub.End(ctx, owner.User, owner.Target, r.PathValue("terminal"), deskterm.Closed) {
			nodeFail(w, errTerminalNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	route("GET "+path+"/{terminal}/live", true, func(w http.ResponseWriter, r *http.Request, owner deskterm.Owner) {
		s.desk.hub.Live(w, r, s.desk.scheme, owner, r.PathValue("terminal"))
	})
}

func (s *Service) handleTerminalSwitch(w http.ResponseWriter, r *http.Request, accounts *auth.Service, owner deskterm.Owner) {
	var body struct {
		reauthBody
		On *bool `json:"on"`
	}
	if !nodeDecode(w, r, &body, 16<<10) {
		return
	}
	if body.On == nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "on says whether the terminal is turned on")
		return
	}
	if !*body.On {
		if err := s.turnTerminalOff(r.Context(), owner.User, owner.Target); err != nil {
			nodeFail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.desk == nil {
		nodeFail(w, errTerminalServerOff)
		return
	}
	ok, err := accounts.Reauthenticate(w, r, body.Password, body.Code, func(ctx context.Context, tx *sql.Tx, user int64) error {
		return s.setTerminalIn(ctx, tx, user, owner.Target, true)
	})
	if err != nil {
		nodeFail(w, err)
		return
	}
	if ok {
		w.WriteHeader(http.StatusNoContent)
	}
}
