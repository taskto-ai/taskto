package oauthbroker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"taskto.ai/taskto/internal/egress"
)

const googleAuthorization = "https://accounts.google.com/o/oauth2/v2/auth"
const googleExchangeEndpoint = "https://oauth2.googleapis.com/token"
const googleDriveReadOnly = "https://www.googleapis.com/auth/drive.readonly"
const googleScopes = googleDriveReadOnly + " openid email"
const googleResponseLimit = 32 << 10

var errGoogleExchange = errors.New("google authorization failed")

var ErrGoogleGrantRefused = errors.New("google grant refused")

type Google struct {
	clientID, clientSecret, callback string
	client                           *http.Client
}

func NewGoogle(origin, clientID, clientSecret string, policy egress.Policy) (*Google, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || clientID == "" || clientSecret == "" {
		return nil, errors.New("invalid Google broker configuration")
	}
	return &Google{clientID: clientID, clientSecret: clientSecret, callback: u.String() + "/callback", client: policy.Client(15 * time.Second)}, nil
}

func (g *Google) AuthorizationURL(state, challenge string) string {
	q := url.Values{"client_id": {g.clientID}, "redirect_uri": {g.callback}, "response_type": {"code"}, "scope": {googleScopes}, "state": {state}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}, "access_type": {"offline"}, "prompt": {"consent"}}
	return googleAuthorization + "?" + q.Encode()
}

func (g *Google) Exchange(ctx context.Context, code, verifier string) ([]byte, error) {
	form := url.Values{"client_id": {g.clientID}, "client_secret": {g.clientSecret}, "code": {code}, "code_verifier": {verifier}, "grant_type": {"authorization_code"}, "redirect_uri": {g.callback}}
	return g.tokenRequest(ctx, form, "", false)
}

func (g *Google) Refresh(ctx context.Context, refreshToken string) ([]byte, error) {
	if !validGoogleToken(refreshToken) {
		return nil, errGoogleExchange
	}
	form := url.Values{"client_id": {g.clientID}, "client_secret": {g.clientSecret}, "refresh_token": {refreshToken}, "grant_type": {"refresh_token"}}
	return g.tokenRequest(ctx, form, refreshToken, true)
}

func (g *Google) tokenRequest(ctx context.Context, form url.Values, refreshToken string, refresh bool) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, googleExchangeEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, errGoogleExchange
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	startedAt := time.Now()
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, errGoogleExchange
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, googleResponseLimit+1))
	if err != nil || len(data) > googleResponseLimit {
		return nil, errGoogleExchange
	}
	if resp.StatusCode != http.StatusOK {
		var refusal struct {
			Error string `json:"error"`
		}
		if refresh && resp.StatusCode == http.StatusBadRequest && json.Unmarshal(data, &refusal) == nil && refusal.Error == "invalid_grant" {
			return nil, ErrGoogleGrantRefused
		}
		return nil, errGoogleExchange
	}
	var token struct {
		AccessToken  string    `json:"access_token"`
		RefreshToken string    `json:"refresh_token"`
		TokenType    string    `json:"token_type"`
		ExpiresIn    int64     `json:"expires_in,omitempty"`
		ExpiresAt    time.Time `json:"expires_at"`
		Scope        *string   `json:"scope,omitempty"`
	}
	if json.Unmarshal(data, &token) != nil {
		return nil, errGoogleExchange
	}
	if refresh && token.RefreshToken == "" {
		token.RefreshToken = refreshToken
	}
	if !validGoogleToken(token.AccessToken) || !validGoogleToken(token.RefreshToken) || !strings.EqualFold(token.TokenType, "Bearer") || token.ExpiresIn <= 0 || token.ExpiresIn > int64(365*24*time.Hour/time.Second) {
		return nil, errGoogleExchange
	}
	if token.Scope != nil && !validGoogleGrant(*token.Scope) {
		return nil, errGoogleExchange
	}
	token.ExpiresAt = startedAt.Add(time.Duration(token.ExpiresIn) * time.Second).UTC()
	token.ExpiresIn = 0
	result, err := json.Marshal(token)
	if err != nil || len(result) > googleResponseLimit {
		return nil, errGoogleExchange
	}
	return result, nil
}

func validGoogleGrant(scopes string) bool {
	readOnly := false
	for _, scope := range strings.Fields(scopes) {
		switch scope {
		case googleDriveReadOnly:
			readOnly = true
		case "openid", "email", "https://www.googleapis.com/auth/userinfo.email":
		default:
			return false
		}
	}
	return readOnly
}

func validGoogleToken(token string) bool {
	if len(token) == 0 || len(token) > 16<<10 {
		return false
	}
	for _, c := range token {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}
