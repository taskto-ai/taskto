package scim

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const schemaServiceProviderConfig = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"

type supported struct {
	Supported bool `json:"supported"`
}

type bulkSupport struct {
	Supported      bool `json:"supported"`
	MaxOperations  int  `json:"maxOperations"`
	MaxPayloadSize int  `json:"maxPayloadSize"`
}

type filterSupport struct {
	Supported  bool `json:"supported"`
	MaxResults int  `json:"maxResults"`
}

type authenticationScheme struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description"`
	SpecURI     string `json:"specUri"`
	Primary     bool   `json:"primary"`
}

type providerConfig struct {
	Schemas               []string               `json:"schemas"`
	Patch                 supported              `json:"patch"`
	Bulk                  bulkSupport            `json:"bulk"`
	Filter                filterSupport          `json:"filter"`
	ChangePassword        supported              `json:"changePassword"`
	Sort                  supported              `json:"sort"`
	ETag                  supported              `json:"etag"`
	AuthenticationSchemes []authenticationScheme `json:"authenticationSchemes"`
}

func configuration() providerConfig {
	return providerConfig{
		Schemas: []string{schemaServiceProviderConfig},
		Patch:   supported{Supported: true},
		Bulk:    bulkSupport{},
		Filter:  filterSupport{Supported: true, MaxResults: MaxResults},
		AuthenticationSchemes: []authenticationScheme{{
			Type:        "oauthbearertoken",
			Name:        "Workspace SCIM token",
			Description: "A bearer token made by a workspace admin in the workspace's settings.",
			SpecURI:     "https://www.rfc-editor.org/info/rfc6750",
			Primary:     true,
		}},
	}
}

func (s *Service) Routes(mux *http.ServeMux) {
	const base = "/scim/v2/workspaces/{workspace}"
	mux.Handle("GET "+base+"/ServiceProviderConfig", s.Authenticate(http.HandlerFunc(serviceProviderConfig)))
	if s.directory != nil {
		s.userRoutes(mux, base)
	}
	if s.groups != nil {
		s.groupRoutes(mux, base)
	}
	missing := s.Authenticate(http.HandlerFunc(notFound))
	mux.Handle(base, missing)
	mux.Handle(base+"/", missing)
	mux.Handle("/scim/v2", missing)
	mux.Handle("/scim/v2/", missing)
}

func serviceProviderConfig(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", ContentType)
	_ = json.NewEncoder(w).Encode(configuration())
}

func notFound(w http.ResponseWriter, _ *http.Request) {
	WriteError(w, http.StatusNotFound, apierr.CodeNotFound)
}

func (s *Service) AdminRoutes(mux *http.ServeMux, accounts *auth.Service) {
	const path = "/api/workspaces/{workspace}/scim/token"
	mux.Handle("GET "+path, guarded(accounts, s.status))
	mux.Handle("POST "+path, guarded(accounts, s.issue))
	mux.Handle("DELETE "+path, guarded(accounts, s.revoke))
	if s.directory != nil {
		mux.Handle("POST /api/workspaces/{workspace}/scim/members/{user}", guarded(accounts, s.adopt))
	}
}

func guarded(accounts *auth.Service, next http.HandlerFunc) http.Handler {
	admin := accounts.RequireAdmin(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		admin.ServeHTTP(w, r)
	})
}

func workspaceOf(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("workspace"), 10, 64)
	return id
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (s *Service) status(w http.ResponseWriter, r *http.Request) {
	status, err := s.tokens.State(r.Context(), workspaceOf(r))
	if err != nil {
		failed(w, r, err)
		return
	}
	reply(w, http.StatusOK, status)
}

type change struct {
	Current *string `json:"current"`
}

func readChange(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body change
	if !apierr.ReadJSON(w, r, &body, 1<<10) {
		return "", false
	}
	if body.Current == nil || len(*body.Current) > 64 {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "the current token's id is required")
		return "", false
	}
	return *body.Current, true
}

func (s *Service) issue(w http.ResponseWriter, r *http.Request) {
	current, ok := readChange(w, r)
	if !ok {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	value, err := s.tokens.Issue(r.Context(), workspaceOf(r), u.ID, current)
	if err != nil {
		failed(w, r, err)
		return
	}
	reply(w, http.StatusCreated, TokenIssued{Token: StateSet, Value: value})
}

func (s *Service) revoke(w http.ResponseWriter, r *http.Request) {
	current, ok := readChange(w, r)
	if !ok {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	if err := s.tokens.Revoke(r.Context(), workspaceOf(r), u.ID, current); err != nil {
		failed(w, r, err)
		return
	}
	reply(w, http.StatusOK, TokenStatus{Token: StateNotSet})
}

func failed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrTokenChanged) {
		apierr.Write(w, http.StatusConflict, apierr.CodeSCIMTokenChanged, "the SCIM token changed since it was read")
		return
	}
	if errors.Is(err, ErrNotAdmin) {
		apierr.Write(w, http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
		return
	}
	if r.Context().Err() == nil {
		slog.ErrorContext(r.Context(), "scim: changing the token", "err", err)
	}
	apierr.Internal(w)
}

func (s *Service) groupRoutes(mux *http.ServeMux, base string) {
	for pattern, handler := range map[string]http.HandlerFunc{
		"GET " + base + "/Groups":         s.listGroups,
		"POST " + base + "/Groups":        s.createGroup,
		"GET " + base + "/Groups/{id}":    s.getGroup,
		"PUT " + base + "/Groups/{id}":    s.replaceGroup,
		"PATCH " + base + "/Groups/{id}":  s.patchGroup,
		"DELETE " + base + "/Groups/{id}": s.deleteGroup,
	} {
		mux.Handle(pattern, s.Authenticate(handler))
	}
}

func (s *Service) userRoutes(mux *http.ServeMux, base string) {
	for pattern, handler := range map[string]http.HandlerFunc{
		"GET " + base + "/Users":         s.listUsers,
		"POST " + base + "/Users":        s.createUser,
		"GET " + base + "/Users/{id}":    s.getUser,
		"PUT " + base + "/Users/{id}":    s.replaceUser,
		"PATCH " + base + "/Users/{id}":  s.patchUser,
		"DELETE " + base + "/Users/{id}": s.deleteUser,
		"GET " + base + "/ResourceTypes": s.resourceTypes,
		"GET " + base + "/Schemas":       s.schemas,
	} {
		mux.Handle(pattern, s.Authenticate(handler))
	}
}

type resourceType struct {
	Schemas     []string     `json:"schemas"`
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Endpoint    string       `json:"endpoint"`
	Description string       `json:"description"`
	Schema      string       `json:"schema"`
	Meta        metaResource `json:"meta"`
}

func listOf(resources ...any) listResponse {
	return listResponse{Schemas: []string{listSchema}, TotalResults: len(resources), StartIndex: 1, ItemsPerPage: len(resources), Resources: resources}
}

func (s *Service) resourceTypes(w http.ResponseWriter, _ *http.Request) {
	types := []any{resourceType{
		Schemas:     []string{resourceTypeSchema},
		ID:          "User",
		Name:        "User",
		Endpoint:    "/Users",
		Description: "A person of the workspace.",
		Schema:      userSchema,
		Meta:        metaResource{ResourceType: "ResourceType"},
	}}
	if s.groups != nil {
		types = append(types, resourceType{
			Schemas:     []string{resourceTypeSchema},
			ID:          "Group",
			Name:        "Group",
			Endpoint:    "/Groups",
			Description: "A flat group of the workspace's people. It grants nothing until an admin maps it.",
			Schema:      groupSchema,
			Meta:        metaResource{ResourceType: "ResourceType"},
		})
	}
	writeResource(w, http.StatusOK, listOf(types...))
}

type attribute struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	MultiValued bool   `json:"multiValued"`
	Required    bool   `json:"required"`
	Mutability  string `json:"mutability"`
	Returned    string `json:"returned"`
	Uniqueness  string `json:"uniqueness"`
}

type schemaResource struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Attributes  []attribute  `json:"attributes"`
	Meta        metaResource `json:"meta"`
}

func (s *Service) schemas(w http.ResponseWriter, _ *http.Request) {
	attr := func(name, kind string, required bool, mutability, uniqueness string) attribute {
		return attribute{Name: name, Type: kind, Required: required, Mutability: mutability, Returned: "default", Uniqueness: uniqueness}
	}
	all := []any{schemaResource{
		ID:          userSchema,
		Name:        "User",
		Description: "The attributes of a person that the workspace uses; others are accepted and ignored.",
		Attributes: []attribute{
			attr("userName", "string", true, "readWrite", "server"),
			attr("externalId", "string", true, "immutable", "server"),
			attr("displayName", "string", false, "readWrite", "none"),
			attr("active", "boolean", false, "readWrite", "none"),
		},
		Meta: metaResource{ResourceType: "Schema"},
	}}
	if s.groups != nil {
		all = append(all, schemaResource{
			ID:          groupSchema,
			Name:        "Group",
			Description: "A flat group: a name and the people in it.",
			Attributes: []attribute{
				attr("displayName", "string", true, "readWrite", "server"),
				attr("externalId", "string", false, "readWrite", "none"),
				{Name: "members", Type: "complex", MultiValued: true, Mutability: "readWrite", Returned: "default", Uniqueness: "none"},
			},
			Meta: metaResource{ResourceType: "Schema"},
		})
	}
	writeResource(w, http.StatusOK, listOf(all...))
}
