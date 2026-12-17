package gallery

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

func (s *Service) voteSource(ctx context.Context, q queryer, st State) (string, error) {
	var address string
	if err := q.QueryRowContext(ctx, `SELECT gallery_url FROM gallery_state WHERE id=1`).Scan(&address); err != nil {
		return "", err
	}
	if address == "" || canonicalAddress(address) != s.base {
		return "", nil
	}
	for _, key := range s.keys {
		sum := sha256.Sum256(key)
		if hex.EncodeToString(sum[:signatureKeyIDBytes]) == st.KeyID {
			return fmt.Sprintf("%x", sha256.Sum256([]byte(s.base+"\x00"+string(key)))), nil
		}
	}
	return "", nil
}

func voteRevision(source, hash, id string) string {
	return source + hash + fmt.Sprintf("%x", sha256.Sum256([]byte(source+hash+id)))
}

func (s *Service) popularity(ctx context.Context, workspace, user int64, out *Listing) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, member, err := auth.MemberRole(ctx, tx, workspace, user); err != nil {
		return err
	} else if !member {
		return sql.ErrNoRows
	}
	st, ok, err := s.stateOf(ctx, tx)
	if err != nil {
		return err
	}
	if !ok || st.CatalogSHA256 != out.catalog || st.KeyID != out.signer || st.Sequence != out.Sequence {
		return fail(CodeListingChanging, nil, "gallery changed")
	}
	source, err := s.voteSource(ctx, tx, st)
	if err != nil || source == "" {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT app,count(*),max(user_id=?) FROM gallery_votes WHERE workspace_id=? AND source=? GROUP BY app`, user, workspace, source)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	byID := map[string]*ListedApp{}
	for i := range out.Apps {
		a := &out.Apps[i]
		byID[a.ID] = a
	}
	for rows.Next() {
		var id string
		var votes int
		var voted bool
		if err := rows.Scan(&id, &votes, &voted); err != nil {
			return err
		}
		if a := byID[id]; a != nil {
			a.Votes = votes
			a.Voted = voted
		}
	}
	current := s.now().Before(st.ExpiresAt)
	for _, a := range byID {
		if current || a.Voted {
			a.VoteRevision = voteRevision(source, st.CatalogSHA256, a.ID)
		}
	}
	slices.SortStableFunc(out.Apps, func(a, b ListedApp) int { return cmp.Compare(b.Votes, a.Votes) })
	return rows.Err()
}

func (rt routes) vote(w http.ResponseWriter, r *http.Request) {
	if rt.svc == nil {
		apierr.Write(w, http.StatusConflict, apierr.CodeGalleryOff, "gallery unavailable")
		return
	}
	var in struct {
		Voted    *bool  `json:"voted"`
		Revision string `json:"revision"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || in.Voted == nil || in.Revision == "" {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "expected voted and revision")
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "expected one vote")
		return
	}
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	err := rt.svc.setVote(r.Context(), m.WorkspaceID, u.ID, r.PathValue("app"), in.Revision, *in.Voted)
	if errors.Is(err, sql.ErrNoRows) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeAppGalleryNotFound, "gallery app unavailable")
		return
	}
	if err != nil {
		apierr.Internal(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) setVote(ctx context.Context, workspace, user int64, id, revision string, voted bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, member, err := auth.MemberRole(ctx, tx, workspace, user)
	if err != nil {
		return err
	}
	if !member {
		return sql.ErrNoRows
	}
	if !voted {
		const size = sha256.Size * 2
		if len(revision) != 3*size || revision != voteRevision(revision[:size], revision[size:2*size], id) {
			return sql.ErrNoRows
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM gallery_votes WHERE workspace_id=? AND source=? AND app=? AND user_id=?`, workspace, revision[:size], id, user); err != nil {
			return err
		}
		return tx.Commit()
	}
	st, stored, err := s.stateOf(ctx, tx)
	if err != nil {
		return err
	}
	if !stored || !s.now().Before(st.ExpiresAt) {
		return sql.ErrNoRows
	}
	source, err := s.voteSource(ctx, tx, st)
	if err != nil {
		return err
	}
	if source == "" || revision != voteRevision(source, st.CatalogSHA256, id) {
		return sql.ErrNoRows
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM gallery_apps WHERE id=?)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return sql.ErrNoRows
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO gallery_votes(workspace_id,source,app,user_id) VALUES(?,?,?,?) ON CONFLICT DO NOTHING`, workspace, source, id, user)
	if err != nil {
		return err
	}
	return tx.Commit()
}
