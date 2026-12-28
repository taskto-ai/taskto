package providers

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"regexp"
	"strconv"
)

var accountProviderRe = regexp.MustCompile(`^(ws|u)([0-9]+)-(.+)$`)

var ErrCredentialGone = errors.New("the provider account is gone")

type RowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func Fingerprint(ctx context.Context, q RowQuerier, provider string) (string, error) {
	m := accountProviderRe.FindStringSubmatch(provider)
	if m == nil || IsComputer(provider) {
		return "", nil
	}
	owner, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return "", ErrCredentialGone
	}
	column := "user_id"
	if m[1] == "ws" {
		column = "workspace_id"
	}
	var id int64
	var created, baseURL string
	var sealed []byte
	err = q.QueryRowContext(ctx, `SELECT id, created_at, base_url, api_key FROM provider_accounts WHERE `+column+` = ? AND name = ?`, owner, m[3]).Scan(&id, &created, &baseURL, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrCredentialGone
	}
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, part := range [][]byte{[]byte(strconv.FormatInt(id, 10)), []byte(created), []byte(baseURL), sealed} {
		h.Write([]byte(strconv.Itoa(len(part))))
		h.Write([]byte{0})
		h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
