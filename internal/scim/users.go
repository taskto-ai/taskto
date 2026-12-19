package scim

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/scimgroups"
)

const (
	userSchema         = "urn:ietf:params:scim:schemas:core:2.0:User"
	listSchema         = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	resourceTypeSchema = "urn:ietf:params:scim:schemas:core:2.0:ResourceType"

	defaultCount = 100
	MaxResults   = 200

	typeInvalidFilter = "invalidFilter"
	typeInvalidValue  = "invalidValue"
	typeInvalidSyntax = "invalidSyntax"
	typeUniqueness    = "uniqueness"
	typeMutability    = "mutability"
)

type Directory interface {
	ProvisionUser(ctx context.Context, workspace int64, in auth.ProvisionInput) (auth.ProvisionedUser, bool, error)
	ProvisionedUser(ctx context.Context, workspace, user int64) (auth.ProvisionedUser, error)
	ProvisionedUsers(ctx context.Context, workspace int64, email string, offset, limit int) (auth.ProvisionedPage, error)
	UpdateProvisionedUser(ctx context.Context, workspace, user int64, change auth.ProvisionChange) (auth.ProvisionedUser, error)
	RemoveProvisionedUser(ctx context.Context, workspace, user int64) error
	AdoptMember(ctx context.Context, workspace, admin, user int64, issuer, externalID string) error
	SSOIssuers() []string
}

type emailResource struct {
	Value   string `json:"value"`
	Type    string `json:"type"`
	Primary bool   `json:"primary"`
}

type nameResource struct {
	Formatted string `json:"formatted"`
}

type metaResource struct {
	ResourceType string `json:"resourceType"`
	Created      string `json:"created,omitempty"`
	Location     string `json:"location,omitempty"`
}

type userResource struct {
	Schemas     []string        `json:"schemas"`
	ID          string          `json:"id"`
	ExternalID  string          `json:"externalId"`
	UserName    string          `json:"userName"`
	Name        nameResource    `json:"name"`
	DisplayName string          `json:"displayName"`
	Emails      []emailResource `json:"emails"`
	Active      bool            `json:"active"`
	Meta        metaResource    `json:"meta"`
}

func usersPath(workspace int64) string {
	return "/scim/v2/workspaces/" + strconv.FormatInt(workspace, 10) + "/Users"
}

func resourceOf(workspace int64, u auth.ProvisionedUser) userResource {
	id := strconv.FormatInt(u.ID, 10)
	return userResource{
		Schemas:     []string{userSchema},
		ID:          id,
		ExternalID:  u.ExternalID,
		UserName:    u.Email,
		Name:        nameResource{Formatted: u.Name},
		DisplayName: u.Name,
		Emails:      []emailResource{{Value: u.Email, Type: "work", Primary: true}},
		Active:      u.Active,
		Meta:        metaResource{ResourceType: "User", Created: u.CreatedAt, Location: usersPath(workspace) + "/" + id},
	}
}

func writeResource(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", ContentType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

type listResponse struct {
	Schemas      []string `json:"schemas"`
	TotalResults int      `json:"totalResults"`
	StartIndex   int      `json:"startIndex"`
	ItemsPerPage int      `json:"itemsPerPage"`
	Resources    []any    `json:"Resources"`
}

var equalityFilter = regexp.MustCompile(`(?i)^\s*([A-Za-z]+)\s+eq\s+("(?:[^"\\]|\\.)*")\s*$`)

func parseFilter(raw string, attributes ...string) (string, string, bool) {
	m := equalityFilter.FindStringSubmatch(raw)
	if m == nil {
		return "", "", false
	}
	attribute := strings.ToLower(m[1])
	if !slices.Contains(attributes, attribute) {
		return "", "", false
	}
	var value string
	if err := json.Unmarshal([]byte(m[2]), &value); err != nil {
		return "", "", false
	}
	return attribute, value, true
}

func queryNumber(r *http.Request, name string, fallback int) (int, bool) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return fallback, true
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil
}

func (s *Service) listUsers(w http.ResponseWriter, r *http.Request) {
	workspace, _ := WorkspaceFrom(r.Context())
	var email string
	if filter := r.URL.Query().Get("filter"); filter != "" {
		_, value, ok := parseFilter(filter, "username")
		if !ok {
			writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidFilter)
			return
		}
		email = value
	}
	start, okStart := queryNumber(r, "startIndex", 1)
	count, okCount := queryNumber(r, "count", defaultCount)
	if !okStart || !okCount {
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidValue)
		return
	}
	start = max(start, 1)
	count = min(max(count, 0), MaxResults)
	page, err := s.directory.ProvisionedUsers(r.Context(), workspace, email, start-1, count)
	if err != nil {
		s.failed(w, r, err)
		return
	}
	out := listResponse{Schemas: []string{listSchema}, TotalResults: page.Total, StartIndex: start, ItemsPerPage: len(page.Users), Resources: []any{}}
	for _, u := range page.Users {
		out.Resources = append(out.Resources, resourceOf(workspace, u))
	}
	writeResource(w, http.StatusOK, out)
}

func userID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Service) getUser(w http.ResponseWriter, r *http.Request) {
	workspace, _ := WorkspaceFrom(r.Context())
	id, ok := userID(r)
	if !ok {
		WriteError(w, http.StatusNotFound, apierr.CodeSCIMUserNotFound)
		return
	}
	u, err := s.directory.ProvisionedUser(r.Context(), workspace, id)
	if err != nil {
		s.failed(w, r, err)
		return
	}
	writeResource(w, http.StatusOK, resourceOf(workspace, u))
}

type userBody struct {
	ExternalID  *string         `json:"externalId"`
	UserName    *string         `json:"userName"`
	DisplayName *string         `json:"displayName"`
	Name        *nameBody       `json:"name"`
	Active      json.RawMessage `json:"active"`
}

type nameBody struct {
	Formatted  *string `json:"formatted"`
	GivenName  *string `json:"givenName"`
	FamilyName *string `json:"familyName"`
}

func (n *nameBody) full() *string {
	if n == nil {
		return nil
	}
	if n.Formatted != nil {
		return n.Formatted
	}
	if n.GivenName == nil && n.FamilyName == nil {
		return nil
	}
	var parts []string
	for _, p := range []*string{n.GivenName, n.FamilyName} {
		if p != nil && strings.TrimSpace(*p) != "" {
			parts = append(parts, strings.TrimSpace(*p))
		}
	}
	joined := strings.Join(parts, " ")
	return &joined
}

func (b userBody) displayName() *string {
	if b.DisplayName != nil {
		return b.DisplayName
	}
	return b.Name.full()
}

func parseActive(raw json.RawMessage) (*bool, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, true
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return &b, true
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil, false
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true":
		b = true
	case "false":
		b = false
	default:
		return nil, false
	}
	return &b, true
}

func readUser(w http.ResponseWriter, r *http.Request) (userBody, bool) {
	var body userBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidSyntax)
		return body, false
	}
	return body, true
}

func (s *Service) issuer(w http.ResponseWriter) (string, bool) {
	issuers := s.directory.SSOIssuers()
	if len(issuers) != 1 {
		WriteError(w, http.StatusConflict, apierr.CodeSCIMProviderRequired)
		return "", false
	}
	return issuers[0], true
}

func (s *Service) createUser(w http.ResponseWriter, r *http.Request) {
	workspace, _ := WorkspaceFrom(r.Context())
	body, ok := readUser(w, r)
	if !ok {
		return
	}
	active, valid := parseActive(body.Active)
	if !valid || body.UserName == nil || body.ExternalID == nil {
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidValue)
		return
	}
	issuer, ok := s.issuer(w)
	if !ok {
		return
	}
	in := auth.ProvisionInput{Issuer: issuer, ExternalID: *body.ExternalID, Email: *body.UserName, Active: active == nil || *active}
	if name := body.displayName(); name != nil {
		in.Name = *name
	}
	u, created, err := s.directory.ProvisionUser(r.Context(), workspace, in)
	if err != nil {
		s.failed(w, r, err)
		return
	}
	resource := resourceOf(workspace, u)
	if !created {
		writeResource(w, http.StatusOK, resource)
		return
	}
	w.Header().Set("Location", resource.Meta.Location)
	writeResource(w, http.StatusCreated, resource)
}

func (s *Service) replaceUser(w http.ResponseWriter, r *http.Request) {
	workspace, _ := WorkspaceFrom(r.Context())
	id, ok := userID(r)
	if !ok {
		WriteError(w, http.StatusNotFound, apierr.CodeSCIMUserNotFound)
		return
	}
	body, ok := readUser(w, r)
	if !ok {
		return
	}
	active, valid := parseActive(body.Active)
	if !valid {
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidValue)
		return
	}
	if body.ExternalID != nil {
		current, err := s.directory.ProvisionedUser(r.Context(), workspace, id)
		if err != nil {
			s.failed(w, r, err)
			return
		}
		if current.ExternalID != *body.ExternalID {
			writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeMutability)
			return
		}
	}
	s.update(w, r, workspace, id, auth.ProvisionChange{Email: body.UserName, Name: body.displayName(), Active: active})
}

func (s *Service) update(w http.ResponseWriter, r *http.Request, workspace, id int64, change auth.ProvisionChange) {
	u, err := s.directory.UpdateProvisionedUser(r.Context(), workspace, id, change)
	if err != nil {
		s.failed(w, r, err)
		return
	}
	writeResource(w, http.StatusOK, resourceOf(workspace, u))
}

type patchBody struct {
	Operations []patchOperation `json:"Operations"`
}

type patchOperation struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

func (s *Service) patchUser(w http.ResponseWriter, r *http.Request) {
	workspace, _ := WorkspaceFrom(r.Context())
	id, ok := userID(r)
	if !ok {
		WriteError(w, http.StatusNotFound, apierr.CodeSCIMUserNotFound)
		return
	}
	var body patchBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Operations) == 0 {
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidSyntax)
		return
	}
	change, scimType := patchChange(body.Operations)
	if scimType != "" {
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, scimType)
		return
	}
	s.update(w, r, workspace, id, change)
}

func patchChange(ops []patchOperation) (auth.ProvisionChange, string) {
	var change auth.ProvisionChange
	for _, op := range ops {
		switch strings.ToLower(op.Op) {
		case "add", "replace":
		case "remove":
			continue
		default:
			return change, typeInvalidSyntax
		}
		pairs := map[string]json.RawMessage{}
		if op.Path != "" {
			pairs[op.Path] = op.Value
		} else if err := json.Unmarshal(op.Value, &pairs); err != nil {
			return change, typeInvalidSyntax
		}
		for path, value := range pairs {
			if typed := applyPath(&change, path, value); typed != "" {
				return change, typed
			}
		}
	}
	return change, ""
}

func applyPath(change *auth.ProvisionChange, path string, value json.RawMessage) string {
	path = strings.TrimPrefix(strings.ToLower(path), strings.ToLower(userSchema)+":")
	switch path {
	case "active":
		active, ok := parseActive(value)
		if !ok || active == nil {
			return typeInvalidValue
		}
		change.Active = active
	case "username":
		return text(&change.Email, value)
	case "displayname", "name.formatted":
		return text(&change.Name, value)
	case "name":
		var name nameBody
		if json.Unmarshal(value, &name) != nil {
			return typeInvalidValue
		}
		if full := name.full(); full != nil {
			change.Name = full
		}
	}
	return ""
}

func text(into **string, value json.RawMessage) string {
	var s string
	if json.Unmarshal(value, &s) != nil {
		return typeInvalidValue
	}
	*into = &s
	return ""
}

func (s *Service) deleteUser(w http.ResponseWriter, r *http.Request) {
	workspace, _ := WorkspaceFrom(r.Context())
	id, ok := userID(r)
	if !ok {
		WriteError(w, http.StatusNotFound, apierr.CodeSCIMUserNotFound)
		return
	}
	if err := s.directory.RemoveProvisionedUser(r.Context(), workspace, id); err != nil {
		s.failed(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) failed(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, scimgroups.ErrNotFound):
		WriteError(w, http.StatusNotFound, apierr.CodeSCIMGroupNotFound)
	case errors.Is(err, scimgroups.ErrExists):
		writeTyped(w, http.StatusConflict, apierr.CodeSCIMGroupExists, typeUniqueness)
	case errors.Is(err, scimgroups.ErrInvalid), errors.Is(err, scimgroups.ErrUnknownMember):
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidValue)
	case errors.Is(err, auth.ErrProvisionedNotFound):
		WriteError(w, http.StatusNotFound, apierr.CodeSCIMUserNotFound)
	case errors.Is(err, auth.ErrProvisionedExists):
		writeTyped(w, http.StatusConflict, apierr.CodeSCIMUserExists, typeUniqueness)
	case errors.Is(err, auth.ErrProvisionInvalid):
		writeTyped(w, http.StatusBadRequest, apierr.CodeSCIMInvalid, typeInvalidValue)
	case errors.Is(err, auth.ErrLastAdmin):
		WriteError(w, http.StatusConflict, apierr.CodeSCIMLastAdmin)
	case errors.Is(err, auth.ErrDeletionPending):
		WriteError(w, http.StatusConflict, apierr.CodeDeletionPending)
	default:
		if r.Context().Err() == nil {
			slog.ErrorContext(r.Context(), "scim: provisioning", "err", err)
		}
		WriteError(w, http.StatusInternalServerError, apierr.CodeInternal)
	}
}

type adoption struct {
	ExternalID *string `json:"external_id"`
}

func (s *Service) adopt(w http.ResponseWriter, r *http.Request) {
	var body adoption
	if !apierr.ReadJSON(w, r, &body, 1<<10) {
		return
	}
	user, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
	if err != nil {
		apierr.Write(w, http.StatusNotFound, apierr.CodeMemberNotFound, "member not found")
		return
	}
	if body.ExternalID == nil || *body.ExternalID == "" || len(*body.ExternalID) > 255 {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "external_id is required")
		return
	}
	issuers := s.directory.SSOIssuers()
	if len(issuers) != 1 {
		apierr.Write(w, http.StatusConflict, apierr.CodeSCIMProviderRequired, "provisioning needs exactly one single sign-on provider")
		return
	}
	admin, _ := auth.UserFrom(r.Context())
	err = s.directory.AdoptMember(r.Context(), workspaceOf(r), admin.ID, user, issuers[0], *body.ExternalID)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, auth.ErrNotAdmin):
		apierr.Write(w, http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	case errors.Is(err, auth.ErrAdoptElsewhere):
		apierr.Write(w, http.StatusForbidden, apierr.CodeSCIMAdoptElsewhere, "the member belongs to a workspace you don't administer")
	case errors.Is(err, auth.ErrProvisionedExists):
		apierr.Write(w, http.StatusConflict, apierr.CodeSCIMUserExists, "the identity belongs to another account")
	case errors.Is(err, auth.ErrProvisionInvalid):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "external_id is required")
	case errors.Is(err, auth.ErrAccountDisabled):
		auth.WriteAccountDisabled(w)
	case errors.Is(err, auth.ErrProvisionedNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeMemberNotFound, "member not found")
	default:
		if r.Context().Err() == nil {
			slog.ErrorContext(r.Context(), "scim: handing a member to the directory", "err", err)
		}
		apierr.Internal(w)
	}
}
