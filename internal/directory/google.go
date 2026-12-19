package directory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/egress"
)

const (
	GoogleIssuer = "https://accounts.google.com"
	consentURL   = "https://accounts.google.com/o/oauth2/v2/auth"

	ScopeUsersReadonly = "https://www.googleapis.com/auth/admin.directory.user.readonly"

	callTimeout  = 30 * time.Second
	maxBodyBytes = 8 << 20
	pageSize     = 500
	maxPages     = 2000
	maxToken     = 4096
)

var (
	errConsentRevoked = errors.New("directory: the provider no longer accepts the consent")
	errRefused        = errors.New("directory: the provider refused the request")
	errUnavailable    = errors.New("directory: the provider could not be reached")
	errUnexpected     = errors.New("directory: the provider's reply was not understood")
)

var grantable = map[string]bool{
	ScopeUsersReadonly: true,
	"openid":           true,
	"email":            true,
	"profile":          true,
	"https://www.googleapis.com/auth/userinfo.email":   true,
	"https://www.googleapis.com/auth/userinfo.profile": true,
}

type Endpoints struct {
	Token  string
	Revoke string
	API    string
}

var DefaultEndpoints = Endpoints{
	Token:  "https://oauth2.googleapis.com/token",
	Revoke: "https://oauth2.googleapis.com/revoke",
	API:    "https://admin.googleapis.com",
}

type Person struct {
	ID        string
	Email     string
	Name      string
	Suspended bool
	Archived  bool
}

func (p Person) Active() bool { return !p.Suspended && !p.Archived }

type Google struct {
	http      *http.Client
	endpoints Endpoints
}

type pinned struct {
	base   http.RoundTripper
	scheme string
	hosts  map[string]bool
}

func (p pinned) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != p.scheme || !p.hosts[r.URL.Host] || r.URL.User != nil {
		return nil, errors.New("directory: the host is not one the connection is pinned to")
	}
	return p.base.RoundTrip(r)
}

func NewGoogle(policy egress.Policy, endpoints Endpoints) (*Google, error) {
	hosts := map[string]bool{}
	scheme := ""
	for _, raw := range []string{endpoints.Token, endpoints.Revoke, endpoints.API} {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || u.User != nil || (scheme != "" && scheme != u.Scheme) {
			return nil, errors.New("directory: the endpoints are not valid")
		}
		scheme = u.Scheme
		hosts[u.Host] = true
	}
	client := policy.Client(callTimeout)
	client.Transport = pinned{base: client.Transport, scheme: scheme, hosts: hosts}
	return &Google{http: client, endpoints: endpoints}, nil
}

type tokenReply struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
}

func ConsentURL(clientID, redirect, state, challenge string) string {
	query := url.Values{
		"client_id":              {clientID},
		"redirect_uri":           {redirect},
		"response_type":          {"code"},
		"scope":                  {ScopeUsersReadonly},
		"access_type":            {"offline"},
		"prompt":                 {"consent"},
		"include_granted_scopes": {"false"},
		"state":                  {state},
		"code_challenge":         {challenge},
		"code_challenge_method":  {"S256"},
	}
	return consentURL + "?" + query.Encode()
}

func (g *Google) Exchange(ctx context.Context, clientID string, clientSecret Secret, redirect, code, verifier string) (Secret, error) {
	form := url.Values{
		"client_id":     {clientID},
		"client_secret": {clientSecret.Reveal()},
		"redirect_uri":  {redirect},
		"code":          {code},
		"code_verifier": {verifier},
		"grant_type":    {"authorization_code"},
	}
	reply, err := g.token(ctx, form)
	if err != nil {
		return "", err
	}
	if reply.RefreshToken == "" || len(reply.RefreshToken) > maxToken {
		return "", errRefused
	}
	return Secret(reply.RefreshToken), nil
}

func (g *Google) Revoke(ctx context.Context, refreshToken Secret) error {
	form := url.Values{"token": {refreshToken.Reveal()}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoints.Revoke, strings.NewReader(form.Encode()))
	if err != nil {
		return errUnexpected
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	status, _, err := g.do(req)
	switch {
	case err != nil:
		return err
	case status == http.StatusOK:
		return nil
	}
	return unavailable(status)
}

func (g *Google) Access(ctx context.Context, clientID string, clientSecret, refreshToken Secret) (string, error) {
	form := url.Values{
		"client_id":     {clientID},
		"client_secret": {clientSecret.Reveal()},
		"refresh_token": {refreshToken.Reveal()},
		"grant_type":    {"refresh_token"},
	}
	reply, err := g.token(ctx, form)
	if err != nil {
		return "", err
	}
	return reply.AccessToken, nil
}

func (g *Google) token(ctx context.Context, form url.Values) (tokenReply, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoints.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenReply{}, errUnexpected
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	status, body, err := g.do(req)
	if err != nil {
		return tokenReply{}, err
	}
	var reply tokenReply
	_ = json.Unmarshal(body, &reply)
	switch {
	case status == http.StatusBadRequest && reply.Error == "invalid_grant":
		return tokenReply{}, errConsentRevoked
	case status == http.StatusBadRequest || status == http.StatusUnauthorized:
		return tokenReply{}, errRefused
	case status != http.StatusOK:
		return tokenReply{}, unavailable(status)
	}
	if reply.AccessToken == "" || len(reply.AccessToken) > maxToken {
		return tokenReply{}, errUnexpected
	}
	if err := checkScopes(reply.Scope); err != nil {
		return tokenReply{}, err
	}
	return reply, nil
}

func checkScopes(granted string) error {
	if granted == "" {
		return errRefused
	}
	readsUsers := false
	for scope := range strings.FieldsSeq(granted) {
		if !grantable[scope] {
			return errRefused
		}
		readsUsers = readsUsers || scope == ScopeUsersReadonly
	}
	if !readsUsers {
		return errRefused
	}
	return nil
}

func unavailable(status int) error {
	if status == http.StatusTooManyRequests || status >= http.StatusInternalServerError {
		return errUnavailable
	}
	return errRefused
}

func (g *Google) do(req *http.Request) (int, []byte, error) {
	resp, err := g.http.Do(req)
	if err != nil {
		if ctxErr := req.Context().Err(); ctxErr != nil {
			return 0, nil, ctxErr
		}
		return 0, nil, errUnavailable
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return 0, nil, errUnavailable
	}
	if len(body) > maxBodyBytes {
		return 0, nil, errUnexpected
	}
	return resp.StatusCode, body, nil
}

type userRecord struct {
	ID           string `json:"id"`
	PrimaryEmail string `json:"primaryEmail"`
	Suspended    bool   `json:"suspended"`
	Archived     bool   `json:"archived"`
	Name         struct {
		FullName string `json:"fullName"`
	} `json:"name"`
}

type userPage struct {
	Users         []userRecord `json:"users"`
	NextPageToken string       `json:"nextPageToken"`
}

const userFields = "nextPageToken,users(id,primaryEmail,suspended,archived,name/fullName)"

func (g *Google) Users(ctx context.Context, accessToken string) ([]Person, error) {
	return g.list(ctx, accessToken, false)
}

func (g *Google) DeletedIDs(ctx context.Context, accessToken string) (map[string]bool, error) {
	people, err := g.list(ctx, accessToken, true)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(people))
	for _, p := range people {
		ids[p.ID] = true
	}
	return ids, nil
}

func (g *Google) list(ctx context.Context, accessToken string, deleted bool) ([]Person, error) {
	var people []Person
	seen := map[string]bool{}
	token := ""
	for page := 0; page < maxPages; page++ {
		query := url.Values{
			"customer":    {"my_customer"},
			"maxResults":  {strconv.Itoa(pageSize)},
			"orderBy":     {"email"},
			"projection":  {"basic"},
			"showDeleted": {strconv.FormatBool(deleted)},
			"fields":      {userFields},
		}
		if token != "" {
			query.Set("pageToken", token)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.endpoints.API+"/admin/directory/v1/users?"+query.Encode(), nil)
		if err != nil {
			return nil, errUnexpected
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
		status, body, err := g.do(req)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, unavailable(status)
		}
		var reply userPage
		if err := json.Unmarshal(body, &reply); err != nil {
			return nil, errUnexpected
		}
		for _, u := range reply.Users {
			if u.ID == "" || seen[u.ID] {
				continue
			}
			seen[u.ID] = true
			people = append(people, Person{ID: u.ID, Email: u.PrimaryEmail, Name: u.Name.FullName, Suspended: u.Suspended, Archived: u.Archived})
		}
		if reply.NextPageToken == "" {
			return people, nil
		}
		if reply.NextPageToken == token || len(reply.NextPageToken) > maxToken {
			return nil, errUnexpected
		}
		token = reply.NextPageToken
	}
	return nil, fmt.Errorf("%w: more than %d pages", errUnexpected, maxPages)
}
