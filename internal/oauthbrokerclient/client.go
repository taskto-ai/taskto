package oauthbrokerclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"taskto.ai/taskto/internal/brokercred"
	"taskto.ai/taskto/internal/egress"
)

var (
	ErrPending             = errors.New("broker handoff pending")
	ErrExpired             = errors.New("broker handoff invalid or expired")
	ErrAuthorizationFailed = errors.New("broker authorization failed")
	ErrUnavailable         = errors.New("broker unavailable")
	ErrGrantRefused        = errors.New("broker grant refused")
	ErrRateLimited         = errors.New("broker rate limited")
	ErrNoCredential        = errors.New("broker credential not set")
	ErrCredentialRefused   = errors.New("broker credential refused")
)

type CredentialSource func(ctx context.Context) (string, error)

const responseLimit = 32 << 10

type Client struct {
	origin     string
	http       *http.Client
	credential CredentialSource
}
type Start struct {
	AuthorizationURL string `json:"authorization_url"`
	Poll             string `json:"poll"`
}
type Tokens struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	TokenType    string    `json:"token_type"`
	ExpiresAt    time.Time `json:"expires_at"`
	Scope        *string   `json:"scope,omitempty"`
}

func New(origin string, policy egress.Policy, credential CredentialSource) (*Client, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(origin, "#") || u.Opaque != "" {
		return nil, ErrUnavailable
	}
	return &Client{origin: origin, http: policy.Client(15 * time.Second), credential: credential}, nil
}

func (c *Client) Origin() string { return c.origin }

func (c *Client) Start(ctx context.Context) (Start, error) {
	var out Start
	status, data, err := c.post(ctx, "/start", nil)
	if err != nil {
		return Start{}, err
	}
	if status != http.StatusOK || json.Unmarshal(data, &out) != nil || !validPoll(out.Poll) || !validConsent(out.AuthorizationURL) {
		return Start{}, ErrUnavailable
	}
	return out, nil
}

func (c *Client) Result(ctx context.Context, poll string) (Tokens, error) {
	if !validPoll(poll) {
		return Tokens{}, ErrExpired
	}
	body, _ := json.Marshal(struct {
		Poll string `json:"poll"`
	}{poll})
	status, data, err := c.post(ctx, "/result", body)
	if err != nil {
		return Tokens{}, err
	}
	switch status {
	case http.StatusAccepted, http.StatusTooManyRequests:
		return Tokens{}, ErrPending
	case http.StatusBadRequest:
		return Tokens{}, ErrExpired
	case http.StatusOK:
	default:
		return Tokens{}, ErrUnavailable
	}
	var result struct {
		Tokens
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &result) != nil {
		return Tokens{}, ErrUnavailable
	}
	if result.Error == "authorization_failed" && result.AccessToken == "" && result.RefreshToken == "" {
		return Tokens{}, ErrAuthorizationFailed
	}
	if result.Error != "" || !validToken(result.AccessToken) || !validToken(result.RefreshToken) || !strings.EqualFold(result.TokenType, "Bearer") || result.ExpiresAt.IsZero() || (result.Scope != nil && !validScope(*result.Scope)) {
		return Tokens{}, ErrUnavailable
	}
	return result.Tokens, nil
}

func (c *Client) Refresh(ctx context.Context, refreshToken string) (Tokens, error) {
	if !validToken(refreshToken) {
		return Tokens{}, ErrUnavailable
	}
	var encoded bytes.Buffer
	enc := json.NewEncoder(&encoded)
	enc.SetEscapeHTML(false)
	if enc.Encode(map[string]string{"refresh_token": refreshToken}) != nil {
		return Tokens{}, ErrUnavailable
	}
	body := bytes.TrimSuffix(encoded.Bytes(), []byte("\n"))
	status, data, err := c.post(ctx, "/refresh", body)
	if err != nil {
		return Tokens{}, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusBadRequest:
		var refusal struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &refusal) == nil && refusal.Error == "invalid_grant" {
			return Tokens{}, ErrGrantRefused
		}
		return Tokens{}, ErrUnavailable
	case http.StatusTooManyRequests:
		return Tokens{}, ErrRateLimited
	default:
		return Tokens{}, ErrUnavailable
	}
	var tokens Tokens
	if json.Unmarshal(data, &tokens) != nil || !validToken(tokens.AccessToken) || !validToken(tokens.RefreshToken) || !strings.EqualFold(tokens.TokenType, "Bearer") || tokens.ExpiresAt.IsZero() || (tokens.Scope != nil && !validScope(*tokens.Scope)) {
		return Tokens{}, ErrUnavailable
	}
	return tokens, nil
}

func validToken(token string) bool {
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

func (c *Client) bearer(ctx context.Context) (string, error) {
	if c.credential == nil {
		return "", ErrNoCredential
	}
	credential, err := c.credential(ctx)
	if err != nil {
		return "", ErrNoCredential
	}
	if _, _, ok := brokercred.Parse(credential); !ok {
		return "", ErrNoCredential
	}
	return credential, nil
}

func (c *Client) post(ctx context.Context, path string, body []byte) (int, []byte, error) {
	credential, err := c.bearer(ctx)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return 0, nil, ErrCredentialRefused
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
	if err != nil || len(data) > responseLimit {
		return 0, nil, ErrUnavailable
	}
	return resp.StatusCode, data, nil
}

func validPoll(poll string) bool {
	if len(poll) != base64.RawURLEncoding.EncodedLen(32) {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(poll)
	return err == nil && len(b) == 32
}
func validConsent(raw string) bool {
	if len(raw) > 4096 {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == "accounts.google.com" && u.User == nil && u.Path == "/o/oauth2/v2/auth" && u.RawPath == "" && u.Fragment == "" && u.Opaque == "" && u.RawQuery != ""
}
func validScope(scope string) bool {
	drive := false
	for _, s := range strings.Fields(scope) {
		switch s {
		case "https://www.googleapis.com/auth/drive.readonly":
			drive = true
		case "openid", "email", "https://www.googleapis.com/auth/userinfo.email":
		default:
			return false
		}
	}
	return drive
}
