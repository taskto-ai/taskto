package nodes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"sync"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/nodemodels"
	"taskto.ai/taskto/internal/providers"
)

const (
	ModelsOffered     = "offered"
	ModelsOff         = "off"
	ModelsOffline     = "offline"
	ModelsUnsupported = "unsupported"
	ModelsPaused      = "paused"
	ModelsUnsafe      = "unsafe"
	ModelsSilent      = "program_unreachable"
	ModelsKey         = "program_key"
	ModelsUnknown     = "unknown"

	modelRefreshes    = 4
	modelRefreshEvery = time.Minute
	modelRefreshWait  = 45 * time.Second
)

var (
	errModelsOffline     = apierr.New(http.StatusConflict, apierr.CodeNodeOffline, "this computer isn't connected: check that it is on and online")
	errModelsOff         = apierr.New(http.StatusConflict, apierr.CodeNodeModelOff, "no model address is set at this computer: run taskto node model set there")
	errModelsUnsupported = apierr.New(http.StatusConflict, apierr.CodeNodeModelUnsupported, "this computer's taskto offers no models: update it there")
	errModelsPaused      = apierr.New(http.StatusConflict, apierr.CodeNodePaused, "this computer is paused: resume it there, then try again")
	errModelsUnsafe      = apierr.New(http.StatusConflict, apierr.CodeNodeAccountUnsafe, "this computer's account can act as an administrator, or that could not be checked, so no model answers there")
	errModelsSilent      = apierr.New(http.StatusConflict, apierr.CodeNodeModelProgram, "the program with the models doesn't answer on this computer")
	errModelsKey         = apierr.New(http.StatusConflict, apierr.CodeNodeModelKey, "the program with the models asks for a key, or refused the one set at this computer")
	errModelsUnknown     = apierr.New(http.StatusConflict, apierr.CodeNodeModelUnknown, "this computer's models couldn't be read")

	ErrModelRefused = errors.New("the computer's models aren't for this person, workspace or moment")
)

type ComputerModels struct {
	On       bool            `json:"on"`
	Computer string          `json:"computer"`
	Program  string          `json:"program"`
	Models   []ComputerModel `json:"models" apitypes:"nonnull"`
}

type ComputerModel struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Context    *int64 `json:"context"`
	ContextMax *int64 `json:"context_max"`
	Tools      *bool  `json:"tools"`
	Images     *bool  `json:"images"`
	ToolsOff   string `json:"tools_off"`
}

func (s *Service) OnModelsChanged(tell func(context.Context) error) { s.modelsChanged = tell }

func (s *Service) tellModelsChanged(ctx context.Context) {
	if s.modelsChanged == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), modelRefreshWait)
	defer cancel()
	if err := s.modelsChanged(ctx); err != nil {
		slog.ErrorContext(ctx, "nodes: the agent runtime doesn't know the computers' new models yet", "err", err)
	}
}

type modelSwitch struct {
	id   int64
	list nodemodels.List
}

func readModelSwitch(ctx context.Context, q rowQuerier, user, node int64) (modelSwitch, error) {
	var found modelSwitch
	var models string
	err := q.QueryRowContext(ctx, `SELECT m.id,m.program,m.models FROM node_models m JOIN nodes n ON n.id=m.node_id AND n.user_id=m.user_id JOIN users u ON u.id=m.user_id WHERE m.node_id=? AND m.user_id=? AND `+routeUsableSQL, node, user).Scan(&found.id, &found.list.Program, &models)
	if errors.Is(err, sql.ErrNoRows) {
		return modelSwitch{}, nil
	}
	if err != nil {
		return modelSwitch{}, err
	}
	return found, json.Unmarshal([]byte(models), &found.list.Models)
}

func (s *Service) ModelAccess(ctx context.Context, user, workspace, node int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT m.id FROM node_models m JOIN nodes n ON n.id=m.node_id AND n.user_id=m.user_id JOIN users u ON u.id=m.user_id
		WHERE m.node_id=? AND m.user_id=? AND `+routeUsableSQL+`
		AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id=n.id AND w.user_id=n.user_id AND w.workspace_id=?)`, node, user, workspace).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrModelRefused
	}
	return id, err
}

func (s *Service) modelClient(user, node int64) (*nodemodels.Client, error) {
	to := s.reg.Client(user, node)
	if to == nil {
		return nil, nodemodels.ErrOffline
	}
	return nodemodels.NewClient(to, user, nodemodels.ClientLimits), nil
}

func (s *Service) ModelChat(ctx context.Context, user, node int64, chat nodemodels.Chat, event func([]byte) error) error {
	client, err := s.modelClient(user, node)
	if err != nil {
		return err
	}
	defer s.queueModels(user, node)
	return client.Chat(ctx, chat, event)
}

func (s *Service) ModelUnread(ctx context.Context, user, node int64, model string) (bool, error) {
	now, err := readModelSwitch(ctx, s.db, user, node)
	return err == nil && now.list.Unread(model), err
}

func (s *Service) LoadModel(ctx context.Context, user, node int64, model string) error {
	if unread, err := s.readAgain(ctx, user, node, model); err != nil || !unread {
		return err
	}
	chat, err := nodemodels.LoadChat(model)
	if err != nil {
		return err
	}
	client, err := s.modelClient(user, node)
	if err != nil {
		return err
	}
	if err := client.Chat(ctx, chat, func([]byte) error { return nil }); err != nil {
		return err
	}
	_, err = s.readAgain(ctx, user, node, model)
	return err
}

func (s *Service) readAgain(ctx context.Context, user, node int64, model string) (unread bool, err error) {
	list, err := s.listModels(ctx, user, node)
	if err != nil {
		return false, err
	}
	kept, on, err := s.keepModels(ctx, user, node, list)
	return on && kept.Unread(model), err
}

const modelComputersSQL = `SELECT n.id,n.user_id,n.name,m.program,m.models FROM node_models m JOIN nodes n ON n.id=m.node_id AND n.user_id=m.user_id JOIN users u ON u.id=m.user_id WHERE ` + routeUsableSQL

const allModelsSQL = modelComputersSQL + ` ORDER BY n.id`

const modelsOfAPersonSQL = modelComputersSQL + ` AND m.user_id=? AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id=n.id AND w.user_id=n.user_id AND w.workspace_id=?) ORDER BY n.id`

func (s *Service) ComputersWithModels(ctx context.Context, user, workspace int64) ([]providers.Computer, error) {
	list, err := s.modelComputers(ctx, modelsOfAPersonSQL, user, workspace)
	if err != nil {
		return nil, err
	}
	var wg sync.WaitGroup
	for i := range list {
		if c := &list[i]; c.Online {
			wg.Go(func() {
				paused, unsafe, err := s.Holding(ctx, c.User, c.Node)
				c.Online, c.Paused, c.Unsafe = err == nil, paused, unsafe
			})
		}
	}
	wg.Wait()
	return list, ctx.Err()
}

func (s *Service) AllComputersWithModels(ctx context.Context) ([]providers.Computer, error) {
	return s.modelComputers(ctx, allModelsSQL)
}

func (s *Service) modelComputers(ctx context.Context, query string, args ...any) ([]providers.Computer, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []providers.Computer
	for rows.Next() {
		var c providers.Computer
		var kept string
		if err := rows.Scan(&c.Node, &c.User, &c.Name, &c.Program, &kept); err != nil {
			return nil, err
		}
		var models []nodemodels.Model
		if err := json.Unmarshal([]byte(kept), &models); err != nil {
			return nil, err
		}
		c.Models = modelChoices(models)
		c.Online = s.reg.Client(c.User, c.Node) != nil
		out = append(out, c)
	}
	return out, rows.Err()
}

func modelChoices(models []nodemodels.Model) []providers.ModelChoice {
	out := make([]providers.ModelChoice, len(models))
	for i, m := range models {
		out[i] = providers.ModelChoice{ID: m.ID, Name: m.Name, Images: m.Images != nil && *m.Images, ToolsOff: string(m.ToolsOff())}
		if m.Context != nil {
			out[i].ContextWindow = *m.Context
		}
	}
	return out
}

func (s *Service) listModels(ctx context.Context, user, node int64) (nodemodels.List, error) {
	client, err := s.modelClient(user, node)
	if err != nil {
		return nodemodels.List{}, err
	}
	return client.List(ctx)
}

func (s *Service) keepModels(ctx context.Context, user, node int64, list nodemodels.List) (kept nodemodels.List, on bool, err error) {
	changed := false
	err = s.write(ctx, func(tx *sql.Tx) error {
		now, err := readModelSwitch(ctx, tx, user, node)
		if err != nil || now.id == 0 {
			kept = list
			return err
		}
		on, kept = true, list.Remembering(now.list)
		if reflect.DeepEqual(kept, now.list) {
			return nil
		}
		changed = true
		return writeModels(ctx, tx, now.id, kept, s.now())
	})
	if err == nil && changed {
		s.tellModelsChanged(ctx)
	}
	return kept, on, err
}

func writeModels(ctx context.Context, tx *sql.Tx, id int64, list nodemodels.List, now time.Time) error {
	models, err := json.Marshal(list.Models)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE node_models SET program=?,models=?,listed_at=? WHERE id=?`, string(list.Program), string(models), now.UnixMilli(), id)
	return err
}

func (s *Service) queueModels(user, node int64) {
	if !s.admit() {
		return
	}
	go func() {
		defer s.work.Done()
		if ok, _ := s.modelReads.Take(strconv.FormatInt(node, 10)); !ok {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), modelRefreshWait)
		defer cancel()
		if now, err := readModelSwitch(ctx, s.db, user, node); err != nil || now.id == 0 {
			return
		}
		list, err := s.listModels(ctx, user, node)
		if err != nil {
			return
		}
		if _, _, err := s.keepModels(ctx, user, node, list); err != nil {
			slog.WarnContext(ctx, "nodes: a computer's list of models was not kept", "err", err)
		}
	}()
}

func modelsState(err error) string {
	switch {
	case err == nil:
		return ModelsOffered
	case errors.Is(err, nodemodels.ErrOffline):
		return ModelsOffline
	case errors.Is(err, nodemodels.ErrUnsupported):
		return ModelsUnsupported
	}
	switch nodemodels.Code(err) {
	case "model_off", "model_address":
		return ModelsOff
	case "paused":
		return ModelsPaused
	case "unsafe_account":
		return ModelsUnsafe
	case "program_unreachable":
		return ModelsSilent
	case "program_key":
		return ModelsKey
	}
	return ModelsUnknown
}

var modelRefusals = map[string]*apierr.Error{
	ModelsOffline:     errModelsOffline,
	ModelsUnsupported: errModelsUnsupported,
	ModelsOff:         errModelsOff,
	ModelsPaused:      errModelsPaused,
	ModelsUnsafe:      errModelsUnsafe,
	ModelsSilent:      errModelsSilent,
	ModelsKey:         errModelsKey,
	ModelsUnknown:     errModelsUnknown,
}

func (s *Service) computerModels(ctx context.Context, user, node int64) (ComputerModels, error) {
	if err := chooseCheck(ctx, s.db, user, node); err != nil {
		return ComputerModels{}, err
	}
	saved, err := readModelSwitch(ctx, s.db, user, node)
	if err != nil {
		return ComputerModels{}, err
	}
	out := ComputerModels{On: saved.id != 0, Models: []ComputerModel{}}
	list, err := s.listModels(ctx, user, node)
	out.Computer = modelsState(err)
	if err != nil {
		list = nodemodels.List{Models: saved.list.Models}
	}
	list = list.Remembering(saved.list)
	return out.with(list), nil
}

func (s *Service) refreshedModels(ctx context.Context, user, node int64) (ComputerModels, error) {
	if err := chooseCheck(ctx, s.db, user, node); err != nil {
		return ComputerModels{}, err
	}
	list, err := s.listModels(ctx, user, node)
	if err != nil {
		return ComputerModels{}, modelRefusals[modelsState(err)]
	}
	list, on, err := s.keepModels(ctx, user, node, list)
	return ComputerModels{On: on, Computer: ModelsOffered, Models: []ComputerModel{}}.with(list), err
}

func (out ComputerModels) with(list nodemodels.List) ComputerModels {
	out.Program = string(list.Program)
	for _, m := range list.Models {
		out.Models = append(out.Models, ComputerModel{ID: m.ID, Name: m.Name, Context: m.Context, ContextMax: m.ContextMax, Tools: m.Tools, Images: m.Images, ToolsOff: string(m.ToolsOff())})
	}
	return out
}

func (s *Service) turnModelsOnIn(ctx context.Context, tx *sql.Tx, user, node int64, list nodemodels.List) error {
	if err := chooseCheck(ctx, tx, user, node); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO node_models(node_id,user_id,turned_on_at,program,models,listed_at) VALUES(?,?,?,'','[]',0) ON CONFLICT(node_id) DO NOTHING`, node, user, s.now().UnixMilli())
	if err != nil {
		return err
	}
	added, err := res.RowsAffected()
	if err != nil {
		return err
	}
	now, err := readModelSwitch(ctx, tx, user, node)
	if err != nil {
		return err
	}
	if err := writeModels(ctx, tx, now.id, list.Remembering(now.list), s.now()); err != nil || added == 0 {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.NodeModelOn, TargetType: audit.TargetNode, Target: node, Details: audit.Details{}})
}

func (s *Service) turnModelsOff(ctx context.Context, user, node int64) error {
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := chooseCheck(ctx, tx, user, node); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM node_models WHERE node_id=? AND user_id=?`, node, user)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.NodeModelOff, TargetType: audit.TargetNode, Target: node, Details: audit.Details{}})
	})
	if err == nil {
		s.tellModelsChanged(ctx)
	}
	return err
}

func (s *Service) modelRoutes(mux *http.ServeMux, accounts *auth.Service, manage func(http.HandlerFunc) http.Handler) {
	route := func(method, under string, next func(w http.ResponseWriter, r *http.Request, user, node int64)) {
		mux.Handle(method+" /api/me/nodes/{node}/model"+under, withoutToken(manage(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			u, _ := auth.UserFrom(r.Context())
			if node := s.ownNode(w, r, u.ID); node != 0 {
				next(w, r, u.ID, node)
			}
		})))
	}
	route(http.MethodGet, "", func(w http.ResponseWriter, r *http.Request, user, node int64) {
		models, err := s.computerModels(r.Context(), user, node)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusOK, models)
	})
	route(http.MethodPost, "/refresh", func(w http.ResponseWriter, r *http.Request, user, node int64) {
		if !nodeDecode(w, r, &struct{}{}, 1<<10) {
			return
		}
		models, err := s.refreshedModels(r.Context(), user, node)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusOK, models)
	})
	route(http.MethodPut, "", func(w http.ResponseWriter, r *http.Request, user, node int64) {
		var body reauthBody
		if !nodeDecode(w, r, &body, 16<<10) {
			return
		}
		if err := chooseCheck(r.Context(), s.db, user, node); err != nil {
			nodeFail(w, err)
			return
		}
		list, err := s.listModels(r.Context(), user, node)
		if err != nil {
			nodeFail(w, modelRefusals[modelsState(err)])
			return
		}
		ok, err := accounts.Reauthenticate(w, r, body.Password, body.Code, func(ctx context.Context, tx *sql.Tx, user int64) error {
			return s.turnModelsOnIn(ctx, tx, user, node, list)
		})
		if err != nil {
			nodeFail(w, err)
			return
		}
		if ok {
			s.tellModelsChanged(r.Context())
			w.WriteHeader(http.StatusNoContent)
		}
	})
	route(http.MethodDelete, "", func(w http.ResponseWriter, r *http.Request, user, node int64) {
		if err := s.turnModelsOff(r.Context(), user, node); err != nil {
			nodeFail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
