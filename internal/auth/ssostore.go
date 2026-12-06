package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/serverkey"
)

const (
	MaxScreenProviders   = 16
	maxSSOSecretBytes    = 1024
	maxSSOFieldChars     = 512
	SecretSet            = "set"
	SecretUnusable       = "unusable"
	googleExchangeOrigin = "https://oauth2.googleapis.com"
)

var (
	ErrSSOSecretRequired = errors.New("sso provider: a new client secret is required")
	ErrSSOTooMany        = errors.New("sso provider: too many providers")
	ErrSSONotFound       = errors.New("sso provider: not found")
	ErrSSOSecretInvalid  = errors.New("sso provider: the client secret can't be used")
)

type SSOFieldError struct{ Problem string }

func (e *SSOFieldError) Error() string { return "sso provider" + e.Problem }

type SSOStore struct {
	db  *sql.DB
	key *serverkey.Key
	now func() time.Time
}

func NewSSOStore(db *sql.DB, key *serverkey.Key) *SSOStore {
	return &SSOStore{db: db, key: key, now: time.Now}
}

type SSOQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type SSOExecer interface {
	SSOQuerier
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type SSORow struct {
	ID         string
	Name       string
	Issuer     string
	ClientID   string
	Scopes     []string
	TrustEmail bool
	Revision   string
	Secret     string

	provider SSOProvider
}

func (r SSORow) Usable() bool { return r.Secret == SecretSet && r.provider.ID != "" }

type SSOInput struct {
	ID           string
	Name         string
	Issuer       string
	ClientID     string
	ClientSecret *string
	Scopes       []string
	TrustEmail   bool
}

func lengthPrefixed(parts ...string) []byte {
	var out []byte
	for _, p := range parts {
		out = strconv.AppendInt(out, int64(len(p)), 10)
		out = append(out, ':')
		out = append(out, p...)
	}
	return out
}

func ssoSealAD(id, issuer, clientID string) []byte {
	return append([]byte("taskto sso_provider v1\x00"), lengthPrefixed(id, issuer, clientID)...)
}

func newRevision() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (st *SSOStore) List(ctx context.Context, q SSOQuerier) ([]SSORow, error) {
	rs, err := q.QueryContext(ctx, `SELECT id, name, issuer, client_id, client_secret, scopes, trust_email, revision FROM sso_providers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rs.Close() }()
	var out []SSORow
	for rs.Next() {
		var r SSORow
		var sealed []byte
		var scopes string
		if err := rs.Scan(&r.ID, &r.Name, &r.Issuer, &r.ClientID, &sealed, &scopes, &r.TrustEmail, &r.Revision); err != nil {
			return nil, err
		}
		r.Secret = SecretUnusable
		if err := json.Unmarshal([]byte(scopes), &r.Scopes); err == nil {
			r.open(st.key, sealed)
		}
		out = append(out, r)
	}
	return out, rs.Err()
}

func (r *SSORow) open(key *serverkey.Key, sealed []byte) {
	secret, err := key.Open(sealed, ssoSealAD(r.ID, r.Issuer, r.ClientID))
	if err != nil {
		return
	}
	p := SSOProvider{ID: r.ID, Name: r.Name, Issuer: r.Issuer, ClientID: r.ClientID, ClientSecret: string(secret),
		Scopes: r.Scopes, TrustEmail: r.TrustEmail, Screen: true}
	if p.normalize() != nil || screenProblem(p) != nil || p.ClientSecret == "" {
		return
	}
	r.provider, r.Secret = p, SecretSet
}

func screenProblem(p SSOProvider) error {
	switch {
	case p.ID == "" || p.ID[0] == '-':
		return &SSOFieldError{".id: a provider saved on the screen starts with a letter or a digit"}
	case utf8.RuneCountInString(p.Issuer) > maxSSOFieldChars:
		return &SSOFieldError{".issuer: want at most 512 characters"}
	case utf8.RuneCountInString(p.ClientID) > maxSSOFieldChars:
		return &SSOFieldError{".client_id: want at most 512 characters"}
	}
	if u, err := url.Parse(p.Issuer); err != nil || u.Scheme != "https" {
		return &SSOFieldError{".issuer: a provider saved on the screen needs an https URL"}
	}
	return nil
}

func Usable(rows []SSORow) []SSOProvider {
	var out []SSOProvider
	for _, r := range rows {
		if r.Usable() {
			out = append(out, r.provider)
		}
	}
	return out
}

func (st *SSOStore) Put(ctx context.Context, tx SSOExecer, actor int64, in SSOInput) (created, secretReplaced bool, err error) {
	p := SSOProvider{ID: in.ID, Name: strings.TrimSpace(in.Name), Issuer: in.Issuer, ClientID: in.ClientID, Scopes: in.Scopes, TrustEmail: in.TrustEmail}
	if err := p.normalize(); err != nil {
		return false, false, &SSOFieldError{err.Error()}
	}
	if err := screenProblem(p); err != nil {
		return false, false, err
	}
	var oldIssuer, oldClient string
	var oldSealed []byte
	err = tx.QueryRowContext(ctx, `SELECT issuer, client_id, client_secret FROM sso_providers WHERE id = ?`, p.ID).Scan(&oldIssuer, &oldClient, &oldSealed)
	exists := !errors.Is(err, sql.ErrNoRows)
	if err != nil && exists {
		return false, false, err
	}
	var sealed []byte
	switch {
	case in.ClientSecret != nil:
		secret := *in.ClientSecret
		if secret == "" || len(secret) > maxSSOSecretBytes || strings.ContainsAny(secret, "\x00\r\n") {
			return false, false, ErrSSOSecretInvalid
		}
		if sealed, err = st.key.Seal([]byte(secret), ssoSealAD(p.ID, p.Issuer, p.ClientID)); err != nil {
			return false, false, err
		}
		secretReplaced = true
	case exists && oldIssuer == p.Issuer && oldClient == p.ClientID:
		if _, err := st.key.Open(oldSealed, ssoSealAD(p.ID, oldIssuer, oldClient)); err != nil {
			return false, false, ErrSSOSecretRequired
		}
		sealed = oldSealed
	default:
		return false, false, ErrSSOSecretRequired
	}
	if !exists {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sso_providers`).Scan(&n); err != nil {
			return false, false, err
		}
		if n >= MaxScreenProviders {
			return false, false, ErrSSOTooMany
		}
	}
	scopes, err := json.Marshal(p.Scopes)
	if err != nil {
		return false, false, err
	}
	revision, err := newRevision()
	if err != nil {
		return false, false, err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO sso_providers (id, name, issuer, client_id, client_secret, scopes, trust_email, revision, updated_by, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, issuer = excluded.issuer, client_id = excluded.client_id,
			client_secret = excluded.client_secret, scopes = excluded.scopes, trust_email = excluded.trust_email,
			revision = excluded.revision, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		p.ID, p.Name, p.Issuer, p.ClientID, sealed, string(scopes), p.TrustEmail, revision, actor, st.now().UTC().Format("2006-01-02T15:04:05Z"))
	return !exists, secretReplaced, err
}

func (st *SSOStore) Delete(ctx context.Context, tx SSOExecer, id string) error {
	res, err := tx.ExecContext(ctx, `DELETE FROM sso_providers WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, ErrSSONotFound)
	}
	return nil
}

func screenTokenOriginAllowed(issuer, tokenURL string) bool {
	i, err := url.Parse(issuer)
	if err != nil {
		return false
	}
	t, err := url.Parse(tokenURL)
	if err != nil {
		return false
	}
	if sameOrigin(i, t) {
		return true
	}
	return strings.TrimSuffix(issuer, "/") == googleIssuer && t.Scheme+"://"+t.Host == googleExchangeOrigin
}
