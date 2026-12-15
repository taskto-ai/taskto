package recordstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/recordaccess"
)

type CollectionList struct {
	Collections []Collection `json:"collections"`
}

type History struct {
	Entries []Entry `json:"entries"`
}

type RecordConflict struct {
	Error   string `json:"error"`
	Code    string `json:"code"`
	Current Record `json:"current"`
}

type CollectionChanged struct {
	Error   string      `json:"error"`
	Code    string      `json:"code"`
	Current *Collection `json:"current,omitempty"`
}

const (
	SpaceRoutes = "/api/workspaces/{workspace}/spaces/{space}/collections"
	AppRoutes   = "/api/workspaces/{workspace}/spaces/{space}/apps/{app}/collections"
	maxBody     = 1 << 20
)

func (s *Service) Routes(mux *http.ServeMux) {
	read := func(h func(http.ResponseWriter, *http.Request, call)) http.Handler {
		return s.spaces.RequireSpace(access.Read, s.handle(h))
	}
	write := func(h func(http.ResponseWriter, *http.Request, call)) http.Handler {
		return s.spaces.RequireSpace(access.Write, s.handle(h))
	}
	for _, base := range []string{SpaceRoutes, AppRoutes} {
		one, records := base+"/{collection}", base+"/{collection}/records"
		mux.Handle("GET "+base, read(s.handleList))
		mux.Handle("POST "+base, write(s.handleDeclare))
		mux.Handle("GET "+one, read(s.handleGet))
		mux.Handle("PUT "+one, write(s.handleChange))
		mux.Handle("POST "+one+"/erase", write(s.handleErase))
		mux.Handle("GET "+records, read(s.handleRecords))
		mux.Handle("POST "+records, write(s.handleCreate))
		mux.Handle("GET "+records+"/{record}", read(s.handleRecord))
		mux.Handle("PATCH "+records+"/{record}", write(s.handleUpdate))
		mux.Handle("DELETE "+records+"/{record}", write(s.handleDelete))
		mux.Handle("GET "+records+"/{record}/history", read(s.handleHistory))
	}
}

type call struct {
	actor Actor
	at    Place
	name  string
}

func (s *Service) handle(h func(http.ResponseWriter, *http.Request, call)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		sp, _ := access.SpaceFrom(r.Context())
		c := call{actor: Actor{ID: u.ID, Via: ViaAPI}, at: Place{Space: sp}, name: r.PathValue("collection")}
		if raw := r.PathValue("app"); raw != "" {
			app, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || app <= 0 {
				apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, access.ErrAppNotFound.Error())
				return
			}
			c.at.AppID, c.actor.Via = app, ViaApp
		}
		h(w, r, c)
	})
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request, c call) {
	list, err := s.List(r.Context(), c.actor.ID, c.at)
	s.reply(w, r, c, http.StatusOK, CollectionList{Collections: list}, err)
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request, c call) {
	col, err := s.Get(r.Context(), c.actor.ID, c.at, c.name)
	s.reply(w, r, c, http.StatusOK, col, err)
}

func (s *Service) handleDeclare(w http.ResponseWriter, r *http.Request, c call) {
	var body struct {
		Name        string          `json:"name"`
		Declaration json.RawMessage `json:"declaration"`
	}
	if !apierr.ReadJSON(w, r, &body, maxBody) {
		return
	}
	c.name = body.Name
	d, err := ParseDeclaration(body.Declaration)
	if err != nil {
		s.reply(w, r, c, 0, nil, err)
		return
	}
	col, err := s.Declare(r.Context(), c.actor.ID, c.at, body.Name, d)
	s.reply(w, r, c, http.StatusCreated, col, err)
}

func (s *Service) handleChange(w http.ResponseWriter, r *http.Request, c call) {
	var body struct {
		Version     int64           `json:"version"`
		Declaration json.RawMessage `json:"declaration"`
	}
	if !apierr.ReadJSON(w, r, &body, maxBody) {
		return
	}
	d, err := ParseDeclaration(body.Declaration)
	if err != nil {
		s.reply(w, r, c, 0, nil, err)
		return
	}
	col, err := s.Change(r.Context(), c.actor.ID, c.at, c.name, body.Version, d)
	s.reply(w, r, c, http.StatusOK, col, err)
}

func (s *Service) handleErase(w http.ResponseWriter, r *http.Request, c call) {
	var body struct {
		Version int64  `json:"version"`
		Field   string `json:"field"`
	}
	if !apierr.ReadJSON(w, r, &body, maxBody) {
		return
	}
	col, err := s.Erase(r.Context(), c.actor.ID, c.at, c.name, body.Version, body.Field)
	s.reply(w, r, c, http.StatusOK, col, err)
}

func (s *Service) handleRecords(w http.ResponseWriter, r *http.Request, c call) {
	q, err := query(r)
	if err != nil {
		s.reply(w, r, c, 0, nil, err)
		return
	}
	page, err := s.Records().List(r.Context(), c.actor.ID, c.at, c.name, q)
	s.reply(w, r, c, http.StatusOK, page, err)
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request, c call) {
	var body struct {
		Fields    json.RawMessage `json:"fields"`
		ClientKey string          `json:"client_key"`
	}
	if !apierr.ReadJSON(w, r, &body, maxBody) {
		return
	}
	fields, ok := decodeFields(w, body.Fields)
	if !ok {
		return
	}
	rec, err := s.Records().Create(r.Context(), c.actor, c.at, c.name, fields, body.ClientKey)
	s.reply(w, r, c, http.StatusCreated, rec, err)
}

func (s *Service) handleRecord(w http.ResponseWriter, r *http.Request, c call) {
	id, ok := recordID(w, r)
	if !ok {
		return
	}
	rec, err := s.Records().Get(r.Context(), c.actor.ID, c.at, c.name, id)
	s.reply(w, r, c, http.StatusOK, rec, err)
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request, c call) {
	id, ok := recordID(w, r)
	if !ok {
		return
	}
	var body struct {
		Version int64           `json:"version"`
		Fields  json.RawMessage `json:"fields"`
	}
	if !apierr.ReadJSON(w, r, &body, maxBody) {
		return
	}
	fields, ok := decodeFields(w, body.Fields)
	if !ok {
		return
	}
	rec, err := s.Records().Update(r.Context(), c.actor, c.at, c.name, id, body.Version, fields)
	s.reply(w, r, c, http.StatusOK, rec, err)
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request, c call) {
	id, ok := recordID(w, r)
	if !ok {
		return
	}
	version, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
	if err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "version is the record's version")
		return
	}
	err = s.Records().Delete(r.Context(), c.actor, c.at, c.name, id, version)
	s.reply(w, r, c, http.StatusNoContent, nil, err)
}

func (s *Service) handleHistory(w http.ResponseWriter, r *http.Request, c call) {
	id, ok := recordID(w, r)
	if !ok {
		return
	}
	entries, err := s.Records().History(r.Context(), c.actor.ID, c.at, c.name, id)
	s.reply(w, r, c, http.StatusOK, History{Entries: entries}, err)
}

func recordID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("record"), 10, 64)
	if err != nil || id <= 0 {
		apierr.Write(w, http.StatusNotFound, apierr.CodeRecordNotFound, ErrRecordNotFound.Error())
		return 0, false
	}
	return id, true
}

func decodeFields(w http.ResponseWriter, raw json.RawMessage) (map[string]any, bool) {
	fields := map[string]any{}
	if len(raw) == 0 {
		return fields, true
	}
	if err := strictNumbers(raw, &fields); err != nil || fields == nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "fields is an object of the collection's fields")
		return nil, false
	}
	return fields, true
}

func strictNumbers(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("one value expected")
	}
	return nil
}

func query(r *http.Request) (Query, error) {
	v := r.URL.Query()
	q := Query{Sort: v.Get("sort"), Cursor: v.Get("cursor")}
	if raw := v.Get("filters"); raw != "" {
		if strictNumbers([]byte(raw), &q.Filters) != nil {
			return Query{}, refuse("", BadFilter)
		}
	}
	if raw := v.Get("desc"); raw != "" {
		desc, err := strconv.ParseBool(raw)
		if err != nil {
			return Query{}, refuse("", BadSort)
		}
		q.Desc = desc
	}
	if raw := v.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 0 {
			return Query{}, errBadLimit
		}
		q.Limit = limit
	}
	return q, nil
}

var errBadLimit = apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, "limit is a whole number of records")

func (s *Service) reply(w http.ResponseWriter, r *http.Request, c call, status int, v any, err error) {
	if err != nil {
		s.fail(w, r, c, err)
		return
	}
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	writeJSON(w, status, v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) fail(w http.ResponseWriter, r *http.Request, c call, err error) {
	var refused *Error
	var conflict *ConflictError
	var api *apierr.Error
	over, quotaErr := quota.AsAPI(err)
	switch {
	case quotaErr:
		apierr.WriteError(w, over)
	case errors.As(err, &api):
		apierr.WriteError(w, api)
	case errors.As(err, &refused):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeRecordInvalid, refused.Error(),
			apierr.Params{"reason": string(refused.Reason), "field": refused.Field})
	case errors.As(err, &conflict):
		writeJSON(w, http.StatusConflict, RecordConflict{Error: err.Error(), Code: string(apierr.CodeRecordConflict), Current: conflict.Current})
	case errors.Is(err, ErrChanged):
		body := CollectionChanged{Error: err.Error(), Code: string(apierr.CodeRecordCollectionChanged)}
		if cur, gerr := s.Get(r.Context(), c.actor.ID, c.at, c.name); gerr == nil {
			body.Current = &cur
		}
		writeJSON(w, http.StatusConflict, body)
	case errors.Is(err, ErrExists):
		apierr.Write(w, http.StatusConflict, apierr.CodeRecordCollectionExists, err.Error())
	case errors.Is(err, ErrNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeRecordCollectionNotFound, err.Error())
	case errors.Is(err, ErrRecordNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeRecordNotFound, err.Error())
	case errors.Is(err, ErrForbidden):
		apierr.Write(w, http.StatusForbidden, apierr.CodeRecordCollectionForbidden, err.Error())
	case errors.Is(err, recordaccess.ErrForbidden):
		apierr.Write(w, http.StatusForbidden, apierr.CodeRecordForbidden, err.Error())
	case errors.Is(err, access.ErrAppNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, err.Error())
	case errors.Is(err, access.ErrNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeSpaceNotFound, access.ErrNotFound.Error())
	default:
		if r.Context().Err() == nil {
			slog.Error("record store", "err", err)
		}
		apierr.Internal(w)
	}
}
