package publish

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/recordstore"
)

const (
	KindAppForm = "app_form"

	MaxFormBody    = 64 << 10
	formClientHits = 10
	formClientSpan = 10 * time.Minute
	rowTime        = "2006-01-02T15:04:05.000Z"
	hourKey        = "2006010215"
	noticeMemory   = 48 * time.Hour
)

var (
	errFormInvalid     = apierr.New(http.StatusBadRequest, apierr.CodePublicationFormInvalid, "the form's answers were not accepted")
	errFormFull        = apierr.New(http.StatusConflict, apierr.CodePublicationFormFull, "the app can't take more records")
	errFormChanged     = apierr.New(http.StatusConflict, apierr.CodePublicationFormChanged, "the form changed since it was shown")
	errFormLimit       = apierr.New(http.StatusTooManyRequests, apierr.CodePublicationFormLimit, "this form has reached its limit for today")
	errFormNotEligible = apierr.New(http.StatusBadRequest, apierr.CodePublicationFormNotEligible, "this screen can't be published as a form")
	errFormForbidden   = apierr.New(http.StatusForbidden, apierr.CodeAppForbidden, "your role in this app doesn't allow this", apierr.Params{"capability": "publish"})
)

type Forms interface {
	PublicFormTx(ctx context.Context, tx *sql.Tx, spaceID, appID int64, screen string) (apps.PublicFormView, error)
	SubmitPublicFormTx(ctx context.Context, tx *sql.Tx, publicationID, spaceID, appID int64, screen string, values map[string]any) error
	HoldQuota(tx *sql.Tx) (commit func() error, done func())
}

type FormSubmission struct {
	Revision int64          `json:"revision"`
	Values   map[string]any `json:"values"`
	Website  string         `json:"website"`
}

func (s *Service) WithForms(forms Forms) *Service {
	s.forms = forms
	return s
}

func parseFormSubject(subject string) (appID int64, screen string, ok bool) {
	id, screen, found := strings.Cut(subject, ":")
	appID, err := strconv.ParseInt(id, 10, 64)
	return appID, screen, found && err == nil && appID > 0 && strconv.FormatInt(appID, 10) == id && screen != ""
}

func notFoundIfGone(err error) error {
	for _, gone := range []error{access.ErrNotFound, access.ErrAppNotFound, apps.ErrNotFound, apps.ErrOffline, apps.ErrNotPublished, apps.ErrNotPublicForm} {
		if errors.Is(err, gone) {
			return ErrNotFound
		}
	}
	return err
}

func (s *Service) formTargetTx(ctx context.Context, tx *sql.Tx, checker *access.Checker, v publicationVisitor) (appID int64, screen string, view apps.PublicFormView, err error) {
	appID, screen, ok := parseFormSubject(v.subject)
	if v.kind != KindAppForm || !ok || s.forms == nil {
		return 0, "", view, ErrNotFound
	}
	acc, err := checker.App(ctx, v.creator, v.space, appID)
	if err != nil {
		return 0, "", view, notFoundIfGone(err)
	}
	if !acc.Publish {
		return 0, "", view, ErrNotFound
	}
	view, err = s.forms.PublicFormTx(ctx, tx, v.space, appID, screen)
	return appID, screen, view, notFoundIfGone(err)
}

func (s *Service) mayPublishForm(ctx context.Context, tx *sql.Tx, actor int64, sp access.Space, subject string) error {
	appID, screen, ok := parseFormSubject(subject)
	if !ok || s.forms == nil {
		return errInvalid
	}
	acc, err := s.spaces.On(tx).App(ctx, actor, sp.ID, appID)
	if err != nil {
		return notFoundIfGone(err)
	}
	if !acc.View {
		return ErrNotFound
	}
	if !acc.Publish {
		return errFormForbidden
	}
	_, err = s.forms.PublicFormTx(ctx, tx, sp.ID, appID, screen)
	switch {
	case errors.Is(err, apps.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, apps.ErrOffline), errors.Is(err, apps.ErrNotPublished), errors.Is(err, apps.ErrNotPublicForm):
		return errFormNotEligible
	}
	return err
}

func formRefusal(err error) error {
	if err = notFoundIfGone(err); errors.Is(err, ErrNotFound) {
		return err
	}
	switch {
	case errors.Is(err, apps.ErrFull):
		return errFormFull
	case errors.Is(err, apps.ErrSystemField):
		return errFormInvalid
	case errors.Is(err, apps.ErrInvalid):
		if code, params, ok := apps.InvalidCode(err); ok {
			return apierr.New(http.StatusBadRequest, code, "the form's answers were not accepted", params)
		}
		return errFormInvalid
	}
	return err
}

func (s *Service) formView(ctx context.Context, checker *access.Checker, tx *sql.Tx, v publicationVisitor) (apps.PublicFormView, error) {
	_, _, view, err := s.formTargetTx(ctx, tx, checker, v)
	return view, err
}

func (s *Service) submit(ctx context.Context, token string, visitor func(context.Context, *sql.Tx) (int64, error), unlocked func(int64, string) bool, sub FormSubmission) error {
	return s.writeForm(ctx, func(tx *sql.Tx) error {
		v, err := s.findVisitorTx(ctx, tx, token)
		if err != nil {
			return err
		}
		appID, screen, view, err := s.formTargetTx(ctx, tx, s.spaces.On(tx), v)
		if err != nil {
			return err
		}
		userID, err := visitor(ctx, tx)
		if err != nil {
			return err
		}
		if err = s.authorizeVisitorTx(ctx, tx, v, userID, unlocked); err != nil {
			return err
		}
		if sub.Website != "" {
			return nil
		}
		if sub.Revision != view.Revision {
			return errFormChanged
		}
		at := s.now().UTC()
		var today, limit int
		if err = tx.QueryRowContext(ctx, `SELECT count(*), (SELECT public_form_daily_cap FROM workspaces WHERE id = ?) FROM `+recordstore.AppRecordsFrom+` WHERE c.app_id = ? AND r.created_publication = ? AND r.created_at >= ?`, v.workspace, appID, v.id, at.Add(-24*time.Hour).Format(rowTime)).Scan(&today, &limit); err != nil {
			return err
		}
		if today >= limit {
			return errFormLimit
		}
		if err = formRefusal(s.forms.SubmitPublicFormTx(ctx, tx, v.id, v.space, appID, screen, sub.Values)); err != nil {
			return err
		}
		return s.noticeOncePerHour(ctx, tx, v, appID, at)
	})
}

func (s *Service) writeForm(ctx context.Context, fn func(tx *sql.Tx) error) error {
	if s.forms == nil {
		return s.write(ctx, fn)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	commit, done := s.forms.HoldQuota(tx)
	defer done()
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return commit()
}

func (s *Service) noticeOncePerHour(ctx context.Context, tx *sql.Tx, v publicationVisitor, appID int64, at time.Time) error {
	hour := at.Format(hourKey)
	res, err := tx.ExecContext(ctx, `INSERT INTO publication_form_notices (publication_id, hour) VALUES (?, ?) ON CONFLICT DO NOTHING`, v.id, hour)
	if err != nil {
		return err
	}
	if made, err := res.RowsAffected(); err != nil || made == 0 {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM publication_form_notices WHERE publication_id = ? AND hour < ?`, v.id, at.Add(-noticeMemory).Format(hourKey)); err != nil {
		return err
	}
	return notifications.Add(ctx, tx, notifications.Notice{
		UserID: v.creator, WorkspaceID: v.workspace, Kind: notifications.KindPublicationForm,
		Ref: notifications.Ref{Space: v.space, App: appID, Publication: v.id},
	})
}

func readFormBody(w http.ResponseWriter, r *http.Request, v *FormSubmission) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxFormBody))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		_, err = dec.Token()
		if errors.Is(err, io.EOF) {
			return true
		}
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodePublicationFormInvalid, "the form's answers are too large")
		return false
	}
	apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
	return false
}

func (s *Service) handleSubmit(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	harden(w)
	if ok, wait := s.submitClients.Take("client:" + client(r)); !ok {
		tooManyReads(w, wait)
		return
	}
	token := r.PathValue("token")
	if !validToken(token) {
		apierr.WriteError(w, ErrNotFound)
		return
	}
	if ok, wait := s.submitTokens.Take("token:" + s.hash(token)); !ok {
		tooManyReads(w, wait)
		return
	}
	var sub FormSubmission
	if !readFormBody(w, r, &sub) {
		return
	}
	visitor := func(ctx context.Context, tx *sql.Tx) (int64, error) { return accounts.PublicationUserTx(ctx, tx, r) }
	err := s.submit(r.Context(), token, visitor, func(id int64, hash string) bool { return s.cookieValid(r, id, hash) }, sub)
	var refusal *apierr.Error
	switch {
	case err == nil:
		writeJSON(w, http.StatusCreated, struct{}{})
	case errors.Is(err, errPasswordRequired):
		apierr.Write(w, http.StatusUnauthorized, apierr.CodePublicationPasswordRequired, "password required")
	case errors.Is(err, errLoginRequired):
		apierr.Write(w, http.StatusUnauthorized, apierr.CodePublicationLoginRequired, "workspace login required")
	case errors.As(err, &refusal):
		apierr.WriteError(w, refusal)
	case r.Context().Err() == nil:
		slog.Error("publish: taking a form submission", "err", err)
		apierr.Internal(w)
	}
}
