package nodes

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/ratelimit"
)

type PairingAccount struct {
	Account string `json:"account"`
}

func (s *Service) accountOf(ctx context.Context, code string) (PairingAccount, error) {
	if !validPairCode(code) {
		return PairingAccount{}, ErrRefused
	}
	var found PairingAccount
	err := s.db.QueryRowContext(ctx, `SELECT u.email FROM node_pairings p JOIN users u ON u.id=p.user_id AND u.cli_identity=p.identity WHERE p.code_hash=? AND p.used_at IS NULL AND p.expires_at>? AND u.disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id)`, s.key.MAC("node pairing code v1", []byte(code)), s.now().UnixMilli()).Scan(&found.Account)
	if errors.Is(err, sql.ErrNoRows) {
		return PairingAccount{}, ErrRefused
	}
	return found, err
}

func fromComputers(serve func(w http.ResponseWriter, r *http.Request, addr string)) http.HandlerFunc {
	limit := ratelimit.New(10, 10*time.Minute, time.Now)
	return func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("Origin")) > 0 {
			nodeFail(w, ErrRefused)
			return
		}
		addr, key := clientAddr(r)
		if ok, _ := limit.Take(key); !ok {
			apierr.Write(w, http.StatusTooManyRequests, apierr.CodeBadRequest, "pairing refused")
			return
		}
		serve(w, r, addr)
	}
}

func (s *Service) pairingAccount(w http.ResponseWriter, r *http.Request, _ string) {
	var req struct {
		Code string `json:"code"`
	}
	if !nodeDecode(w, r, &req, 4096) {
		return
	}
	found, err := s.accountOf(r.Context(), req.Code)
	if err != nil {
		nodeFail(w, err)
		return
	}
	nodeJSON(w, http.StatusOK, found)
}
