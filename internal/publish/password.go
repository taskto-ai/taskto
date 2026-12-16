package publish

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

type PublicationUpdate struct {
	Automatic    *bool `json:"automatic,omitempty"`
	Indexable    *bool `json:"indexable,omitempty"`
	MemberAccess *bool `json:"member_access,omitempty"`

	Access   string  `json:"access"`
	Password *string `json:"password,omitempty"`
}
type UnlockRequest struct {
	Password string `json:"password"`
}

func (s *Service) passwordHash(ctx context.Context, mode string, password *string) (any, error) {
	if mode != "password" {
		if password != nil {
			return nil, errInvalid
		}
		return nil, nil
	}
	if password == nil || !utf8.ValidString(*password) || utf8.RuneCountInString(*password) < 8 || utf8.RuneCountInString(*password) > 128 || len(*password) > 512 {
		return nil, errInvalid
	}
	return s.accounts.HashSecret(ctx, *password)
}

func (s *Service) handleAccess(w http.ResponseWriter, r *http.Request) {
	var req PublicationUpdate
	if !readJSON(w, r, &req) {
		return
	}
	reply(w, r, http.StatusNoContent, nil, s.changeAccess(r.Context(), caller(r), spaceOf(r), publicationID(r), req))
}
func (s *Service) changeAccess(ctx context.Context, actor int64, sp access.Space, id int64, req PublicationUpdate) error {
	if req.Access != "public" && req.Access != "team" && req.Access != "password" {
		return errInvalid
	}
	// A nil password retains the existing password only when already in password mode.
	var hash any
	var err error
	if req.Password != nil || req.Access != "password" {
		hash, err = s.passwordHash(ctx, req.Access, req.Password)
		if err != nil {
			return err
		}
	}
	return s.writeSpace(ctx, actor, sp, req.Access != "team", func(tx *sql.Tx) error {
		if err := s.mustPublisher(ctx, tx, actor, sp, id); err != nil {
			return err
		}
		var tokenHash string
		var tokenSealed []byte
		p, err := live(ctx, tx, id, sp, `, token_hash, token_sealed`, &tokenHash, &tokenSealed)
		if err != nil {
			return err
		}
		if p.Ended {
			return ErrNotFound
		}
		if err := formManagedBy(ctx, s.spaces.On(tx), actor, p, access.CapPublish); err != nil {
			return err
		}
		if p.Kind == KindAppForm && (req.Automatic != nil || req.Indexable != nil || req.MemberAccess != nil) {
			return errInvalid
		}
		if req.Automatic != nil {
			p.Automatic = *req.Automatic
		}
		if req.Indexable != nil {
			p.Indexable = *req.Indexable
		} else if req.Access != "public" {
			p.Indexable = false
		}
		if req.MemberAccess != nil {
			p.MemberAccess = *req.MemberAccess
		} else if req.Access != "password" {
			p.MemberAccess = false
		}
		if p.Indexable && req.Access != "public" || p.MemberAccess && req.Access != "password" {
			return errInvalid
		}
		if req.Access == "password" && req.Password == nil {
			if p.Access != "password" {
				return errInvalid
			}
			if err = tx.QueryRowContext(ctx, `SELECT password_hash FROM publications WHERE id = ?`, id).Scan(&hash); err != nil {
				return err
			}
			if hash == nil {
				return errInvalid
			}
		}
		if (p.Access == "public") != (req.Access == "public") {
			token, err := s.key.Open(tokenSealed, []byte(tokenHash))
			if err != nil {
				return err
			}
			tokenHash = s.hashForMode(string(token), req.Access)
			tokenSealed, err = s.key.Seal(token, []byte(tokenHash))
			if err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `UPDATE publications SET revision=revision+1,automatic=?,indexable=?,member_access=?, access = ?, password_hash = ?, token_hash = ?, token_sealed = ?, updated_at = `+now+` WHERE id = ?`, p.Automatic, p.Indexable, p.MemberAccess, req.Access, hash, tokenHash, tokenSealed, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: sp.WorkspaceID, Actor: actor, Action: audit.PublicationAccessChanged, TargetType: audit.TargetPublication, Target: id, Details: audit.Details{"access": req.Access, "password_changed": req.Password != nil, "automatic": p.Automatic, "indexable": p.Indexable, "member_access": p.MemberAccess}})
	})
}
func (s *Service) cookieMAC(id int64, hash string, expiry int64) string {
	msg := fmt.Sprintf("%d|%s|%d", id, hash, expiry)
	return base64.RawURLEncoding.EncodeToString(s.key.MAC("publication-unlock", []byte(msg)))
}
func (s *Service) cookieValid(r *http.Request, id int64, hash string) bool {
	c, err := r.Cookie(fmt.Sprintf("taskto_pub_%d", id))
	if err != nil {
		return false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 2 {
		return false
	}
	expiry, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || expiry <= time.Now().Unix() || expiry > time.Now().Add(12*time.Hour).Unix() {
		return false
	}
	return hmac.Equal([]byte(parts[1]), []byte(s.cookieMAC(id, hash, expiry)))
}
func (s *Service) handleUnlock(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	harden(w)
	var req UnlockRequest
	if !readJSON(w, r, &req) {
		return
	}
	token := r.PathValue("token")
	tooLong := len(req.Password) > 512
	if tooLong {
		req.Password = req.Password[:512]
	}
	clientKey := client(r)
	tokenKey := s.hash(token)
	okClient, waitClient := s.unlockClients.Take(clientKey)
	okToken, waitToken := s.unlockPublications.Take(tokenKey)
	if !okClient || !okToken {
		if okClient {
			s.unlockClients.Give(clientKey)
		}
		if okToken {
			s.unlockPublications.Give(tokenKey)
		}
		tooManyReads(w, max(waitClient, waitToken))
		return
	}
	var hash string
	var id int64
	if validToken(token) {
		_, _, _ = s.page(r.Context(), token, anonymous, func(n int64, h string) bool { id = n; hash = h; return false })
	}
	if hash == "" {
		accounts.BurnSecret(r.Context(), req.Password)
		apierr.WriteError(w, ErrNotFound)
		return
	}
	valid, err := accounts.VerifySecret(r.Context(), req.Password, hash)
	if err != nil {
		apierr.Internal(w)
		return
	}
	if !valid || tooLong {
		apierr.Write(w, http.StatusUnauthorized, apierr.CodePublicationPasswordRequired, "password required")
		return
	}
	// The publication and hash must still be live after the expensive verification.
	_, _, err = s.page(r.Context(), token, anonymous, func(n int64, h string) bool { return n == id && h == hash })
	if err != nil {
		apierr.WriteError(w, ErrNotFound)
		return
	}
	s.unlockClients.Give(clientKey)
	s.unlockPublications.Give(tokenKey)
	expiry := time.Now().Add(12 * time.Hour)
	http.SetCookie(w, &http.Cookie{Name: fmt.Sprintf("taskto_pub_%d", id), Value: fmt.Sprintf("%d.%s", expiry.Unix(), s.cookieMAC(id, hash, expiry.Unix())), Path: "/api/public/p/", Expires: expiry, MaxAge: 43200, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	w.WriteHeader(http.StatusNoContent)
}
