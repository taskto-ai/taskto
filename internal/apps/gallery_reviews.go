package apps

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/galleryreview"
)

type GalleryPackage struct {
	ID      string   `json:"id"`
	Version int      `json:"version"`
	Entry   string   `json:"entry"`
	Guide   string   `json:"guide"`
	Images  []string `json:"images" apitypes:"nonnull"`
}

type GalleryReview struct {
	ID         int64             `json:"id"`
	Mine       bool              `json:"mine"`
	State      string            `json:"state"`
	Message    string            `json:"message"`
	Submission GallerySubmission `json:"submission"`
}

type GalleryReviews struct {
	Reviews []GalleryReview `json:"reviews" apitypes:"nonnull"`
	More    bool            `json:"more"`
}

func prepareSubmission(ctx context.Context, q queryer, req request, d App) (GallerySubmission, error) {
	out, err := submissionForm(d.Version, d.draftDef.Collection)
	if err != nil || out.Template == "" {
		return out, err
	}
	var version int
	var joined string
	err = q.QueryRowContext(ctx, `SELECT (SELECT created_at FROM memberships WHERE workspace_id=? AND user_id=?), coalesce(max(version),0)+1,count(*) FILTER (WHERE state='pending')>0 FROM gallery_reviews WHERE workspace_id=? AND author=? AND kind='app' AND source_id=?`, req.space.WorkspaceID, req.actor.UserID, req.space.WorkspaceID, req.actor.UserID, d.ID).Scan(&joined, &version, &out.Pending)
	if err != nil || out.Pending {
		return out, err
	}
	tpl, err := ParseTemplate([]byte(out.Template))
	if err != nil {
		return out, err
	}
	fingerprint := sha256.Sum256(fmt.Appendf(nil, "%d/%d/%s/%s", req.actor.UserID, d.ID, d.CreatedAt, joined))
	tpl.ID = fmt.Sprintf("form-%x", fingerprint[:12])
	tpl.Version = version
	tpl.Name = fmt.Sprintf("Entry form · %d fields", len(tpl.Definition.Collection.Fields))
	if len(tpl.Definition.Collection.Fields) == 1 {
		tpl.Name = "Single-field entry form"
	}
	raw, err := json.MarshalIndent(tpl, "", "  ")
	if err != nil {
		return out, err
	}
	out.Template = string(raw)
	entry, err := json.MarshalIndent(map[string]any{
		"id": tpl.ID, "version": version, "name": tpl.Name, "description": tpl.Description, "recommended_space": "private", "categories": []string{"forms"},
		"min_template_version": tpl.TemplateVersion, "path": fmt.Sprintf("apps/%s-%d.json", tpl.ID, version), "sha256": fmt.Sprintf("%x", sha256.Sum256(raw)), "size": len(raw),
	}, "", "  ")
	if err != nil {
		return out, err
	}
	out.Package = &GalleryPackage{ID: tpl.ID, Version: version, Entry: string(entry), Guide: "Start with a private draft. Rename the fields, replace sample choices and check the required fields with the installer. Test with sample entries before publishing.", Images: formImages(tpl.Definition.Collection.Fields)}
	snapshot, err := json.Marshal(out)
	if err != nil {
		return out, err
	}
	out.Revision = fmt.Sprintf("%x", sha256.Sum256(snapshot))
	return out, nil
}

func checkPendingLimit(ctx context.Context, q queryer, workspace, author int64) error {
	var pending int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM gallery_reviews WHERE workspace_id=? AND author=? AND state='pending'`, workspace, author).Scan(&pending); err != nil {
		return err
	}
	if pending >= galleryreview.MaxPending {
		return &fullError{
			msg:  fmt.Sprintf("at most %d gallery submissions waiting for review", galleryreview.MaxPending),
			code: apierr.CodeGalleryReviewsFull, params: apierr.Params{"max": galleryreview.MaxPending},
		}
	}
	return nil
}

func formImages(fields []Field) []string {
	images := []string{}
	for start := 0; start < len(fields); start += 6 {
		end := min(len(fields), start+6)
		var svg strings.Builder
		fmt.Fprintf(&svg, `<svg xmlns="http://www.w3.org/2000/svg" width="360" height="%d" font-family="sans-serif" fill="#193045"><rect width="100%%" height="100%%" fill="#f6f8fa"/><rect x="20" y="20" width="160" height="16" rx="4" fill="#193045"/>`, (end-start)*76+120)
		for i, f := range fields[start:end] {
			required := ""
			if f.Required {
				required = " *"
			}
			hint := map[string]string{TypeString: "Aa", TypeBoolean: "[ ]", TypeChoice: "A | B", TypeNumber: "123", TypeTime: "00:00", TypeDate: "0000-00-00"}[f.Type]
			fmt.Fprintf(&svg, `<g transform="translate(20 %d)" font-size="14"><text y="14">%d%s</text><rect y="22" width="320" height="36" rx="6" fill="white" stroke="#ccd6de"/><text x="10" y="45" fill="#526780">%s</text></g>`, 58+i*76, start+i+1, required, hint)
		}
		if end == len(fields) {
			fmt.Fprintf(&svg, `<g transform="translate(20 %d)"><rect width="320" height="38" rx="7" fill="#126256"/></g>`, (end-start)*76+58)
		}
		svg.WriteString("</svg>")
		images = append(images, base64.StdEncoding.EncodeToString([]byte(svg.String())))
	}
	return images
}

func (s *Service) handleGallerySubmit(w http.ResponseWriter, r *http.Request) {
	req, ok := parse(w, r, true)
	if !ok {
		return
	}
	var in struct {
		Revision string `json:"revision"`
		Confirm  bool   `json:"confirm"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	err := s.write(ctx, func(tx *sql.Tx) error {
		acc, err := appAccessBy(ctx, s.access.On(tx), req.actor, req.space.ID, req.app)
		if err != nil {
			return err
		}
		if err := need(acc, access.CapDesign); err != nil {
			return err
		}
		d, err := app(ctx, tx, req.space.ID, req.app)
		if err != nil {
			return err
		}
		out, err := prepareSubmission(ctx, tx, req, d)
		if err != nil {
			return err
		}
		if !in.Confirm || out.Package == nil || d.ArchivedAt != nil || out.Revision != in.Revision {
			return ErrStale
		}
		raw, err := json.Marshal(GallerySubmission{Template: out.Template, Package: out.Package})
		if err != nil {
			return err
		}
		if err := checkPendingLimit(ctx, tx, req.space.WorkspaceID, req.actor.UserID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO gallery_reviews(workspace_id,author,kind,source_id,version,package) VALUES(?,?,'app',?,?,?)`, req.space.WorkspaceID, req.actor.UserID, d.ID, out.Package.Version, string(raw))
		return err
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleGalleryReviews(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	workspace, user := approvalCaller(r)
	before, err := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	if r.URL.Query().Has("before") && (err != nil || before <= 0) {
		fail(w, r, invalidf("invalid review cursor"))
		return
	}
	out := GalleryReviews{Reviews: []GalleryReview{}}
	err = s.access.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
		operator, err := galleryreview.Operator(ctx, tx, workspace, user)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,author=?,state,message,package FROM gallery_reviews WHERE workspace_id=? AND kind='app' AND (? OR author=?) AND (?=0 OR id<?) ORDER BY id DESC LIMIT 11`, user, workspace, operator, user, before, before)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			if len(out.Reviews) == 10 {
				out.More = true
				break
			}
			var item GalleryReview
			var raw string
			if err := rows.Scan(&item.ID, &item.Mine, &item.State, &item.Message, &raw); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(raw), &item.Submission); err != nil {
				return err
			}
			out.Reviews = append(out.Reviews, item)
		}
		return rows.Err()
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handleGalleryDecision(w http.ResponseWriter, r *http.Request) {
	workspace, user := approvalCaller(r)
	id, err := strconv.ParseInt(r.PathValue("review"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, r, ErrNotFound)
		return
	}
	var in struct {
		State   string `json:"state"`
		Message string `json:"message"`
		Checked bool   `json:"checked"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Message = strings.TrimSpace(in.Message)
	if in.Message == "" || utf8.RuneCountInString(in.Message) > 500 || (in.State == galleryreview.Approved && !in.Checked) {
		fail(w, r, invalidf("review requires feedback and approval requires the checklist"))
		return
	}
	err = s.write(r.Context(), func(tx *sql.Tx) error {
		return galleryreview.Decide(r.Context(), tx, workspace, user, id, "app", in.State, in.Message)
	})
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleGalleryExport(w http.ResponseWriter, r *http.Request) {
	workspace, user := approvalCaller(r)
	id, err := strconv.ParseInt(r.PathValue("review"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, r, ErrNotFound)
		return
	}
	var copy GallerySubmission
	ctx := r.Context()
	err = s.access.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
		operator, err := galleryreview.Operator(ctx, tx, workspace, user)
		if err != nil {
			return err
		}
		if !operator {
			return ErrNotFound
		}
		var raw string
		err = tx.QueryRowContext(ctx, `SELECT package FROM gallery_reviews WHERE workspace_id=? AND id=? AND kind='app' AND state='approved'`, workspace, id).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(raw), &copy)
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	data, err := galleryArchive(copy)
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=gallery-app-%d.zip", id))
	_, _ = w.Write(data)
}

func galleryArchive(copy GallerySubmission) ([]byte, error) {
	p := copy.Package
	if p == nil || !templateID.MatchString(p.ID) {
		return nil, ErrNotFound
	}
	files := map[string]string{"entry.json": p.Entry, "INSTALL.txt": p.Guide, fmt.Sprintf("apps/%s-%d.json", p.ID, p.Version): copy.Template}
	for i, src := range p.Images {
		data, err := base64.StdEncoding.DecodeString(src)
		if err != nil {
			return nil, err
		}
		files[fmt.Sprintf("preview-%d.svg", i+1)] = string(data)
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, path := range sortedKeys(files) {
		f, err := z.Create(path)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(f, files[path]); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
