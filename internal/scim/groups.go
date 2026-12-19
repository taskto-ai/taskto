package scim

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/scimgroups"
)

const groupSchema = "urn:ietf:params:scim:schemas:core:2.0:Group"

type Groups interface {
	Create(ctx context.Context, workspace int64, in scimgroups.Input) (scimgroups.Group, error)
	Get(ctx context.Context, workspace, id int64) (scimgroups.Group, error)
	List(ctx context.Context, workspace int64, f scimgroups.Filter, offset, limit int) (scimgroups.Page, error)
	Change(ctx context.Context, workspace, id int64, ch scimgroups.Change) (scimgroups.Group, error)
	Delete(ctx context.Context, workspace, id int64) error
}

type memberResource struct {
	Value   string `json:"value"`
	Display string `json:"display"`
	Type    string `json:"type"`
	Ref     string `json:"$ref"`
}

type groupResource struct {
	Schemas     []string     `json:"schemas"`
	ID          string       `json:"id"`
	ExternalID  string       `json:"externalId,omitempty"`
	DisplayName string       `json:"displayName"`
	Members     any          `json:"members,omitempty"`
	Meta        metaResource `json:"meta"`
}

func groupsPath(workspace int64) string {
	return "/scim/v2/workspaces/" + strconv.FormatInt(workspace, 10) + "/Groups"
}

func groupOf(workspace int64, g scimgroups.Group, withMembers bool) groupResource {
	id := strconv.FormatInt(g.ID, 10)
	out := groupResource{
		Schemas:     []string{groupSchema},
		ID:          id,
		ExternalID:  g.ExternalID,
		DisplayName: g.Name,
		Meta:        metaResource{ResourceType: "Group", Created: g.CreatedAt, Location: groupsPath(workspace) + "/" + id},
	}
	if !withMembers {
		return out
	}
	members := []memberResource{}
	for _, m := range g.Members {
		user := strconv.FormatInt(m.ID, 10)
		members = append(members, memberResource{Value: user, Display: m.Name, Type: "User", Ref: usersPath(workspace) + "/" + user})
	}
	out.Members = members
	return out
}

func withoutMembers(r *http.Request) bool {
	for _, name := range strings.Split(r.URL.Query().Get("excludedAttributes"), ",") {
		if strings.EqualFold(strings.TrimSpace(name), "members") {
			return true
		}
	}
	return false
}

func groupID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Service) listGroups(w http.ResponseWriter, r *http.Request) {
	workspace, _ := WorkspaceFrom(r.Context())
	var filter scimgroups.Filter
	if raw := r.URL.Query().Get("filter"); raw != "" {
		attribute, value, ok := parseFilter(raw, "displayname", "externalid")
		if !ok {
			writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidFilter)
			return
		}
		if attribute == "displayname" {
			filter.DisplayName = value
		} else {
			filter.ExternalID = value
		}
	}
	start, okStart := queryNumber(r, "startIndex", 1)
	count, okCount := queryNumber(r, "count", defaultCount)
	if !okStart || !okCount {
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidValue)
		return
	}
	start = max(start, 1)
	count = min(max(count, 0), MaxResults)
	page, err := s.groups.List(r.Context(), workspace, filter, start-1, count)
	if err != nil {
		s.failed(w, r, err)
		return
	}
	out := listResponse{Schemas: []string{listSchema}, TotalResults: page.Total, StartIndex: start, ItemsPerPage: len(page.Groups), Resources: []any{}}
	members := !withoutMembers(r)
	for _, g := range page.Groups {
		out.Resources = append(out.Resources, groupOf(workspace, g, members))
	}
	writeResource(w, http.StatusOK, out)
}

func (s *Service) getGroup(w http.ResponseWriter, r *http.Request) {
	workspace, _ := WorkspaceFrom(r.Context())
	id, ok := groupID(r)
	if !ok {
		WriteError(w, http.StatusNotFound, apierr.CodeSCIMGroupNotFound)
		return
	}
	g, err := s.groups.Get(r.Context(), workspace, id)
	if err != nil {
		s.failed(w, r, err)
		return
	}
	writeResource(w, http.StatusOK, groupOf(workspace, g, !withoutMembers(r)))
}

type memberBody struct {
	Value string `json:"value"`
}

type groupBody struct {
	ExternalID  *string      `json:"externalId"`
	DisplayName *string      `json:"displayName"`
	Members     []memberBody `json:"members"`
}

func memberIDs(members []memberBody) ([]int64, bool) {
	ids := make([]int64, 0, len(members))
	for _, m := range members {
		id, err := strconv.ParseInt(m.Value, 10, 64)
		if err != nil || id <= 0 {
			return nil, false
		}
		ids = append(ids, id)
	}
	return ids, true
}

func readGroup(w http.ResponseWriter, r *http.Request) (groupBody, []int64, bool) {
	var body groupBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidSyntax)
		return body, nil, false
	}
	if body.DisplayName == nil {
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidValue)
		return body, nil, false
	}
	ids, ok := memberIDs(body.Members)
	if !ok {
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidValue)
		return body, nil, false
	}
	return body, ids, true
}

func (s *Service) createGroup(w http.ResponseWriter, r *http.Request) {
	workspace, _ := WorkspaceFrom(r.Context())
	body, ids, ok := readGroup(w, r)
	if !ok {
		return
	}
	g, err := s.groups.Create(r.Context(), workspace, scimgroups.Input{ExternalID: body.ExternalID, Name: *body.DisplayName, Members: ids})
	if err != nil {
		s.failed(w, r, err)
		return
	}
	resource := groupOf(workspace, g, true)
	w.Header().Set("Location", resource.Meta.Location)
	writeResource(w, http.StatusCreated, resource)
}

func (s *Service) replaceGroup(w http.ResponseWriter, r *http.Request) {
	workspace, _ := WorkspaceFrom(r.Context())
	id, ok := groupID(r)
	if !ok {
		WriteError(w, http.StatusNotFound, apierr.CodeSCIMGroupNotFound)
		return
	}
	body, ids, ok := readGroup(w, r)
	if !ok {
		return
	}
	s.changeGroup(w, r, workspace, id, scimgroups.Change{Name: body.DisplayName, ExternalID: body.ExternalID,
		Members: []scimgroups.MemberOp{{Kind: scimgroups.OpReplace, IDs: ids}}})
}

func (s *Service) changeGroup(w http.ResponseWriter, r *http.Request, workspace, id int64, ch scimgroups.Change) {
	g, err := s.groups.Change(r.Context(), workspace, id, ch)
	if err != nil {
		s.failed(w, r, err)
		return
	}
	writeResource(w, http.StatusOK, groupOf(workspace, g, true))
}

var memberPath = regexp.MustCompile(`(?i)^members\[\s*value\s+eq\s+("(?:[^"\\]|\\.)*")\s*\]$`)

func (s *Service) patchGroup(w http.ResponseWriter, r *http.Request) {
	workspace, _ := WorkspaceFrom(r.Context())
	id, ok := groupID(r)
	if !ok {
		WriteError(w, http.StatusNotFound, apierr.CodeSCIMGroupNotFound)
		return
	}
	var body patchBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Operations) == 0 {
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidSyntax)
		return
	}
	change, scimType := groupChange(body.Operations)
	if scimType != "" {
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, scimType)
		return
	}
	s.changeGroup(w, r, workspace, id, change)
}

func groupChange(ops []patchOperation) (scimgroups.Change, string) {
	var change scimgroups.Change
	for _, op := range ops {
		kind := strings.ToLower(op.Op)
		if kind != "add" && kind != "replace" && kind != "remove" {
			return change, typeInvalidSyntax
		}
		pairs := map[string]json.RawMessage{}
		switch {
		case op.Path != "":
			pairs[op.Path] = op.Value
		case len(op.Value) > 0 && kind != "remove":
			if err := json.Unmarshal(op.Value, &pairs); err != nil {
				return change, typeInvalidSyntax
			}
		}
		for path, value := range pairs {
			if typed := applyGroupPath(&change, kind, path, value); typed != "" {
				return change, typed
			}
		}
	}
	return change, ""
}

func applyGroupPath(change *scimgroups.Change, kind, path string, value json.RawMessage) string {
	path = strings.TrimPrefix(path, groupSchema+":")
	switch lower := strings.ToLower(path); {
	case lower == "displayname" && kind != "remove":
		return text(&change.Name, value)
	case lower == "externalid" && kind != "remove":
		return text(&change.ExternalID, value)
	case lower == "members":
		return memberOperation(change, kind, value)
	}
	if m := memberPath.FindStringSubmatch(path); m != nil && kind == "remove" {
		var raw string
		if json.Unmarshal([]byte(m[1]), &raw) != nil {
			return typeInvalidValue
		}
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
			change.Members = append(change.Members, scimgroups.MemberOp{Kind: scimgroups.OpRemove, IDs: []int64{id}})
		}
	}
	return ""
}

func memberOperation(change *scimgroups.Change, kind string, value json.RawMessage) string {
	var members []memberBody
	if len(value) > 0 && string(value) != "null" {
		if err := json.Unmarshal(value, &members); err != nil {
			return typeInvalidValue
		}
	}
	ids, ok := memberIDs(members)
	if kind == "remove" {
		if len(members) == 0 {
			change.Members = append(change.Members, scimgroups.MemberOp{Kind: scimgroups.OpReplace})
			return ""
		}
		ids = ids[:0]
		for _, m := range members {
			if id, err := strconv.ParseInt(m.Value, 10, 64); err == nil {
				ids = append(ids, id)
			}
		}
		change.Members = append(change.Members, scimgroups.MemberOp{Kind: scimgroups.OpRemove, IDs: ids})
		return ""
	}
	if !ok {
		return typeInvalidValue
	}
	op := scimgroups.OpAdd
	if kind == "replace" {
		op = scimgroups.OpReplace
	}
	change.Members = append(change.Members, scimgroups.MemberOp{Kind: op, IDs: ids})
	return ""
}

func (s *Service) deleteGroup(w http.ResponseWriter, r *http.Request) {
	workspace, _ := WorkspaceFrom(r.Context())
	id, ok := groupID(r)
	if !ok {
		WriteError(w, http.StatusNotFound, apierr.CodeSCIMGroupNotFound)
		return
	}
	if err := s.groups.Delete(r.Context(), workspace, id); err != nil {
		s.failed(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
