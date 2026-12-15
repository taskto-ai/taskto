package agenttools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/recordaccess"
	"taskto.ai/taskto/internal/recordstore"
)

type collectionRef struct {
	SpaceID    int64  `json:"space_id"`
	AppID      int64  `json:"app_id"`
	Collection string `json:"collection"`
}

func (c *call) recordActor() recordstore.Actor {
	if c.CLI {
		return recordstore.Actor{ID: c.User, Via: recordstore.ViaCLI}
	}
	return recordstore.Actor{ID: c.User, Via: recordstore.ViaAgent}
}

func (s *Service) recordPlace(ctx context.Context, c *call, spaceID, appID int64) (recordstore.Place, error) {
	if s.o.RecordStore == nil {
		return recordstore.Place{}, &Refusal{Status: http.StatusServiceUnavailable, Message: "the record store is not available on this server"}
	}
	if spaceID <= 0 || appID < 0 {
		return recordstore.Place{}, invalidf("space_id is required, from list_spaces; app_id, when given, is an app from list_apps")
	}
	sp, err := s.space(ctx, c, spaceID)
	if err != nil {
		return recordstore.Place{}, err
	}
	return recordstore.Place{Space: sp, AppID: appID}, nil
}

func (s *Service) recordArgs(ctx context.Context, c *call, args json.RawMessage, a any, ref *collectionRef) (recordstore.Place, error) {
	if err := decode(args, a); err != nil {
		return recordstore.Place{}, err
	}
	if ref.Collection == "" {
		return recordstore.Place{}, invalidf("collection is required: a name from list_record_collections")
	}
	return s.recordPlace(ctx, c, ref.SpaceID, ref.AppID)
}

func fieldValues(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, invalidf("fields is required: an object of the collection's fields")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil || out == nil {
		return nil, invalidf("fields must be an object of the collection's fields")
	}
	return out, nil
}

type shownRecord struct {
	recordstore.Record
	Cut []string `json:"cut,omitempty"`
}

func cutValue(v any, n int) any {
	switch x := v.(type) {
	case string:
		s, _ := cut(x, n)
		return s
	case []any:
		out := make([]any, min(n, len(x)))
		for i := range out {
			out[i] = cutValue(x[i], n)
		}
		return out
	}
	return v
}

func cutData(data map[string]any, n int) (map[string]any, []string) {
	out := make(map[string]any, len(data))
	var names []string
	for _, name := range slices.Sorted(maps.Keys(data)) {
		out[name] = cutValue(data[name], n)
		if !reflect.DeepEqual(out[name], data[name]) {
			names = append(names, name)
		}
	}
	return out, names
}

func fitData(limit int, data map[string]any, build func(map[string]any, []string) any) (any, error) {
	_, out, err := fittingWithin(limit, MaxResult, func(n int) any { return build(cutData(data, n)) })
	return out, err
}

func fitRecord(limit int, r recordstore.Record) (any, error) {
	return fitData(limit, r.Data, func(d map[string]any, names []string) any {
		r.Data = d
		return shownRecord{Record: r, Cut: names}
	})
}

func (s *Service) listRecordCollections(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		SpaceID int64 `json:"space_id"`
		AppID   int64 `json:"app_id"`
		Offset  int   `json:"offset"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	at, err := s.recordPlace(ctx, c, a.SpaceID, a.AppID)
	if err != nil {
		return nil, err
	}
	list, err := s.o.RecordStore.List(ctx, c.User, at)
	if err != nil {
		return nil, recordRefusal(err)
	}
	list = list[min(max(a.Offset, 0), len(list)):]
	n, res, err := fitting(len(list), func(n int) any {
		if n < len(list) {
			return map[string]any{"collections": list[:n], "truncated": true, "next_offset": max(a.Offset, 0) + n}
		}
		return map[string]any{"collections": list}
	})
	if err == nil && n == 0 && len(list) > 0 {
		return nil, &Refusal{Status: http.StatusRequestEntityTooLarge, Message: "the declaration of " + list[0].Name + " is too large for one reply"}
	}
	return res, err
}

func (s *Service) declareRecordCollection(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		SpaceID     int64           `json:"space_id"`
		AppID       int64           `json:"app_id"`
		Name        string          `json:"name"`
		Declaration json.RawMessage `json:"declaration"`
		Version     int64           `json:"version"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	at, err := s.recordPlace(ctx, c, a.SpaceID, a.AppID)
	if err != nil {
		return nil, err
	}
	d, err := recordstore.ParseDeclaration(a.Declaration)
	if err != nil {
		return nil, recordRefusal(err)
	}
	var col recordstore.Collection
	if a.Version > 0 {
		col, err = s.o.RecordStore.Change(ctx, c.User, at, a.Name, a.Version, d)
	} else {
		col, err = s.o.RecordStore.Declare(ctx, c.User, at, a.Name, d)
	}
	if err != nil {
		return nil, recordRefusal(err)
	}
	return map[string]any{"id": col.ID, "name": col.Name, "version": col.Version}, nil
}

func (s *Service) listRecords(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		collectionRef
		Filters []struct {
			Field string          `json:"field"`
			Op    string          `json:"op"`
			Value json.RawMessage `json:"value"`
		} `json:"filters"`
		Sort   string `json:"sort"`
		Desc   bool   `json:"desc"`
		Limit  int    `json:"limit"`
		Cursor string `json:"cursor"`
	}
	at, err := s.recordArgs(ctx, c, args, &a, &a.collectionRef)
	if err != nil {
		return nil, err
	}
	q := recordstore.Query{Sort: a.Sort, Desc: a.Desc, Limit: a.Limit, Cursor: a.Cursor}
	for _, f := range a.Filters {
		var value any
		if len(f.Value) > 0 {
			dec := json.NewDecoder(bytes.NewReader(f.Value))
			dec.UseNumber()
			if err := dec.Decode(&value); err != nil {
				return nil, invalidf("a filter's value must be JSON")
			}
		}
		q.Filters = append(q.Filters, recordstore.Filter{Field: f.Field, Op: f.Op, Value: value})
	}
	for {
		page, err := s.o.RecordStore.Records().List(ctx, c.User, at, a.Collection, q)
		if err != nil {
			return nil, recordRefusal(err)
		}
		raw, err := json.Marshal(page)
		if err != nil {
			return nil, err
		}
		if len(raw) <= MaxResult {
			return page, nil
		}
		if len(page.Records) > 1 {
			q.Limit = len(page.Records) / 2
			continue
		}
		return fitData(MaxResult, page.Records[0].Data, func(d map[string]any, names []string) any {
			r := page.Records[0]
			r.Data = d
			return map[string]any{"records": []shownRecord{{Record: r, Cut: names}}, "count": page.Count, "scope": page.Scope, "next": page.Next}
		})
	}
}

func (s *Service) getRecord(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		collectionRef
		ID      int64 `json:"id"`
		History bool  `json:"history"`
	}
	at, err := s.recordArgs(ctx, c, args, &a, &a.collectionRef)
	if err != nil {
		return nil, err
	}
	if a.History {
		return s.recordHistory(ctx, c, at, a.Collection, a.ID)
	}
	r, err := s.o.RecordStore.Records().Get(ctx, c.User, at, a.Collection, a.ID)
	if err != nil {
		return nil, recordRefusal(err)
	}
	return fitRecord(MaxResult, r)
}

type shownEntry struct {
	recordstore.Entry
	Cut []string `json:"cut,omitempty"`
}

func (s *Service) recordHistory(ctx context.Context, c *call, at recordstore.Place, name string, id int64) (any, error) {
	entries, err := s.o.RecordStore.Records().History(ctx, c.User, at, name, id)
	if err != nil {
		return nil, recordRefusal(err)
	}
	shown := make([]any, len(entries))
	for i, e := range entries {
		if shown[i], err = fitData(MaxResult/4, e.Data, func(d map[string]any, names []string) any {
			e.Data = d
			return shownEntry{Entry: e, Cut: names}
		}); err != nil {
			return nil, err
		}
	}
	_, res, err := fitting(len(shown), func(n int) any {
		return map[string]any{"history": shown[len(shown)-n:], "omitted": len(shown) - n}
	})
	return res, err
}

func (s *Service) createRecord(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		collectionRef
		Fields    json.RawMessage `json:"fields"`
		ClientKey string          `json:"client_key"`
	}
	at, err := s.recordArgs(ctx, c, args, &a, &a.collectionRef)
	if err != nil {
		return nil, err
	}
	if a.ClientKey == "" {
		return nil, invalidf("client_key is required: a key of this create, the same when it is retried, so a retry makes no second record")
	}
	fields, err := fieldValues(a.Fields)
	if err != nil {
		return nil, err
	}
	r, err := s.o.RecordStore.Records().Create(ctx, c.recordActor(), at, a.Collection, fields, a.ClientKey)
	if err != nil {
		return nil, recordRefusal(err)
	}
	return fitRecord(MaxResult, r)
}

func (s *Service) updateRecord(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		collectionRef
		ID      int64           `json:"id"`
		Version int64           `json:"version"`
		Fields  json.RawMessage `json:"fields"`
	}
	at, err := s.recordArgs(ctx, c, args, &a, &a.collectionRef)
	if err != nil {
		return nil, err
	}
	fields, err := fieldValues(a.Fields)
	if err != nil {
		return nil, err
	}
	r, err := s.o.RecordStore.Records().Update(ctx, c.recordActor(), at, a.Collection, a.ID, a.Version, fields)
	if err != nil {
		return nil, recordRefusal(err)
	}
	return fitRecord(MaxResult, r)
}

func (s *Service) deleteRecord(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		collectionRef
		ID      int64 `json:"id"`
		Version int64 `json:"version"`
	}
	at, err := s.recordArgs(ctx, c, args, &a, &a.collectionRef)
	if err != nil {
		return nil, err
	}
	if err := s.o.RecordStore.Records().Delete(ctx, c.recordActor(), at, a.Collection, a.ID, a.Version); err != nil {
		return nil, recordRefusal(err)
	}
	return map[string]any{"deleted": a.ID}, nil
}

func recordRefusal(err error) error {
	var invalid *recordstore.Error
	var conflict *recordstore.ConflictError
	switch {
	case errors.As(err, &invalid):
		return apierr.New(http.StatusBadRequest, apierr.CodeRecordInvalid, invalid.Error(),
			apierr.Params{"field": invalid.Field, "reason": string(invalid.Reason)})
	case errors.As(err, &conflict):
		return apierr.New(http.StatusConflict, apierr.CodeRecordConflict,
			"the record changed since that version: it is now version "+strconv.FormatInt(conflict.Current.Version, 10)+"; read it again with get_record and decide again")
	case errors.Is(err, recordstore.ErrRecordNotFound):
		return apierr.New(http.StatusNotFound, apierr.CodeRecordNotFound, err.Error())
	case errors.Is(err, recordstore.ErrNotFound), errors.Is(err, access.ErrAppNotFound):
		return apierr.New(http.StatusNotFound, apierr.CodeRecordCollectionNotFound, recordstore.ErrNotFound.Error())
	case errors.Is(err, recordstore.ErrExists):
		return apierr.New(http.StatusConflict, apierr.CodeRecordCollectionExists, err.Error()+": change it with its version")
	case errors.Is(err, recordstore.ErrChanged):
		return apierr.New(http.StatusConflict, apierr.CodeRecordCollectionChanged, err.Error()+": list the collections again and decide again")
	case errors.Is(err, recordstore.ErrForbidden):
		return apierr.New(http.StatusForbidden, apierr.CodeRecordCollectionForbidden, err.Error())
	case errors.Is(err, recordaccess.ErrForbidden):
		return apierr.New(http.StatusForbidden, apierr.CodeRecordForbidden, err.Error())
	}
	return err
}
