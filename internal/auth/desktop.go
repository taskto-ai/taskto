package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

const (
	desktopCodeTTL     = time.Minute
	desktopAttempts    = 30
	desktopMinPort     = 1024
	desktopMaxPort     = 65535
	desktopCodePurpose = "desktop sign-in code v1"
)

var errDesktopSignIn = errors.New("this sign-in ran out of time or was already used: start again in the app")

type DesktopReturn struct {
	Redirect string `json:"redirect"`
}

type DesktopAccount struct {
	Name         string `json:"name"`
	Email        string `json:"email"`
	CurrentEmail string `json:"current_email"`
}

func (s *Service) desktopRoutes(mux *http.ServeMux) {
	if s.key == nil {
		return
	}
	mux.Handle("POST /api/desktop/sign-in/approve", refuseTokens(s.RequireUser(http.HandlerFunc(s.handleDesktopApprove)).ServeHTTP))
	mux.Handle("POST /api/desktop/sign-in/check", refuseTokens(s.handleDesktopCheck))
	mux.Handle("POST /api/desktop/sign-in/exchange", refuseTokens(s.handleDesktopExchange))
}

func decode256(raw string) ([]byte, bool) {
	b, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	return b, err == nil && len(b) == sha256.Size && len(raw) == base64.RawURLEncoding.EncodedLen(sha256.Size)
}

func desktopReturn(port int, answer url.Values) DesktopReturn {
	u := url.URL{Scheme: "http", Host: "127.0.0.1:" + strconv.Itoa(port), Path: "/signin", RawQuery: answer.Encode()}
	return DesktopReturn{Redirect: u.String()}
}

func (s *Service) handleDesktopApprove(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	var req struct {
		Challenge string `json:"challenge"`
		State     string `json:"state"`
		Port      int    `json:"port"`
		Allow     *bool  `json:"allow"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	challenge, challengeOK := decode256(req.Challenge)
	_, stateOK := decode256(req.State)
	if !challengeOK || !stateOK || req.Port < desktopMinPort || req.Port > desktopMaxPort || req.Allow == nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "invalid desktop sign-in request")
		return
	}
	if !*req.Allow {
		writeJSON(w, http.StatusOK, desktopReturn(req.Port, url.Values{"error": {"access_denied"}, "state": {req.State}}))
		return
	}
	if ok, wait := s.desktopPerUser.Take(strconv.FormatInt(u.ID, 10)); !ok {
		tooMany(w, wait)
		return
	}
	code, err := s.approveDesktop(r.Context(), u.ID, s.sessionToken(r), challenge)
	switch {
	case errors.Is(err, errSessionGone):
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "log in first")
		return
	case err != nil:
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, desktopReturn(req.Port, url.Values{"code": {code}, "state": {req.State}}))
}

func (s *Service) approveDesktop(ctx context.Context, userID int64, token string, challenge []byte) (string, error) {
	code, _ := newToken()
	now := s.now()
	err := s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM desktop_sign_ins WHERE expires_at <= ?`, stamp(now)); err != nil {
			return err
		}
		var session int64
		err := tx.QueryRowContext(ctx, `
			SELECT s.id FROM sessions s JOIN users u ON u.id = s.user_id
			WHERE s.token_hash = ? AND s.user_id = ? AND s.expires_at > ? AND u.disabled_at IS NULL`+sessionInPolicy,
			append([]any{hashToken(token), userID, stamp(now)}, s.policyArgs(now)...)...).Scan(&session)
		if errors.Is(err, sql.ErrNoRows) {
			return errSessionGone
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO desktop_sign_ins (session_id, code_mac, challenge, expires_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (session_id) DO UPDATE SET
				code_mac = excluded.code_mac, challenge = excluded.challenge, expires_at = excluded.expires_at`,
			session, s.desktopMAC(code), challenge, stamp(now.Add(desktopCodeTTL))); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Actor: userID, Action: audit.DesktopSignInApproved,
			TargetType: audit.TargetUser, Target: userID})
	})
	return code, err
}

func (s *Service) desktopMAC(code string) []byte {
	return s.key.MAC(desktopCodePurpose, []byte(code))
}

type desktopProof struct {
	mac, challenge []byte
}

func (s *Service) readDesktopProof(w http.ResponseWriter, r *http.Request) (desktopProof, bool) {
	var req struct {
		Code     string `json:"code"`
		Verifier string `json:"verifier"`
	}
	if !readJSON(w, r, &req) {
		return desktopProof{}, false
	}
	if ok, wait := s.desktopPerIP.Take(s.clientIP(r)); !ok {
		tooMany(w, wait)
		return desktopProof{}, false
	}
	if _, ok := decode256(req.Code); !ok || !verifierPattern.MatchString(req.Verifier) {
		desktopRefused(w)
		return desktopProof{}, false
	}
	sum := sha256.Sum256([]byte(req.Verifier))
	return desktopProof{mac: s.desktopMAC(req.Code), challenge: sum[:]}, true
}

func desktopRefused(w http.ResponseWriter) {
	apierr.Write(w, http.StatusBadRequest, apierr.CodeDesktopSignIn, errDesktopSignIn.Error())
}

func (s *Service) handleDesktopCheck(w http.ResponseWriter, r *http.Request) {
	proof, ok := s.readDesktopProof(w, r)
	if !ok {
		return
	}
	now := s.now()
	var out DesktopAccount
	err := s.db.QueryRowContext(r.Context(), `
		SELECT u.name, u.email FROM desktop_sign_ins d
		JOIN sessions s ON s.id = d.session_id JOIN users u ON u.id = s.user_id
		WHERE d.code_mac = ? AND d.challenge = ? AND d.expires_at > ? AND s.expires_at > ? AND u.disabled_at IS NULL`+sessionInPolicy,
		append([]any{proof.mac, proof.challenge, stamp(now), stamp(now)}, s.policyArgs(now)...)...).Scan(&out.Name, &out.Email)
	if errors.Is(err, sql.ErrNoRows) {
		desktopRefused(w)
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	s.desktopPerIP.Give(s.clientIP(r))
	current, signedIn, err := s.currentUser(r)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if signedIn {
		out.CurrentEmail = current.Email
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handleDesktopExchange(w http.ResponseWriter, r *http.Request) {
	proof, ok := s.readDesktopProof(w, r)
	if !ok {
		return
	}
	u, token, err := s.exchangeDesktop(r.Context(), proof)
	switch {
	case errors.Is(err, errDesktopSignIn):
		desktopRefused(w)
		return
	case errors.Is(err, errAccountDisabled):
		accountDisabled(w)
		return
	case err != nil:
		serverError(w, r, err)
		return
	}
	s.desktopPerIP.Give(s.clientIP(r))
	if old := s.sessionToken(r); old != "" {
		if err := s.deleteSession(r.Context(), old); err != nil {
			slog.WarnContext(r.Context(), "auth: deleting the replaced session", "err", err)
		}
	}
	s.setSessionCookie(w, token)
	s.writeMe(w, r, http.StatusOK, u)
}

func (s *Service) exchangeDesktop(ctx context.Context, proof desktopProof) (User, string, error) {
	var u User
	var token string
	err := s.write(ctx, func(tx *sql.Tx) error {
		now := s.now()
		var session int64
		err := tx.QueryRowContext(ctx, `
			DELETE FROM desktop_sign_ins WHERE code_mac = ? AND challenge = ? AND expires_at > ? RETURNING session_id`,
			proof.mac, proof.challenge, stamp(now)).Scan(&session)
		if errors.Is(err, sql.ErrNoRows) {
			return errDesktopSignIn
		}
		if err != nil {
			return err
		}
		var from sessionOrigin
		err = tx.QueryRowContext(ctx, `
			SELECT u.id, u.email, u.name, s.login_method, s.sso_binding, s.created_at, s.expires_at, s.public_id
			FROM sessions s JOIN users u ON u.id = s.user_id
			WHERE s.id = ? AND s.expires_at > ?`+sessionInPolicy,
			append([]any{session, stamp(now)}, s.policyArgs(now)...)...).
			Scan(&u.ID, &u.Email, &u.Name, &from.method, &from.binding, &from.created, &from.expires, &from.madeBy)
		if errors.Is(err, sql.ErrNoRows) {
			return errDesktopSignIn
		}
		if err != nil {
			return err
		}
		if token, err = s.insertSessionFrom(ctx, tx, u.ID, from); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Actor: u.ID, Action: audit.DesktopSignInUsed,
			TargetType: audit.TargetUser, Target: u.ID, Details: audit.Details{"method": from.method}})
	})
	return u, token, err
}
