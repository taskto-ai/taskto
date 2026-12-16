package skills

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/galleryreview"
	"taskto.ai/taskto/internal/serverkey"
)

type SkillPackage struct {
	ID          string `json:"id"`
	Version     int    `json:"version"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Body        string `json:"body"`
	Entry       string `json:"entry"`
}

type SubmissionPreview struct {
	Pending  bool          `json:"pending"`
	Revision string        `json:"revision"`
	Package  *SkillPackage `json:"package,omitempty"`
}

type Review struct {
	ID      int64        `json:"id"`
	Mine    bool         `json:"mine"`
	State   string       `json:"state"`
	Message string       `json:"message"`
	Package SkillPackage `json:"package"`
}

type ReviewList struct {
	Reviews []Review `json:"reviews" apitypes:"nonnull"`
	More    bool     `json:"more"`
}

type instruction struct {
	match                 *regexp.Regexp
	title, titulo, en, pt string
}

var instructions = []instruction{
	{regexp.MustCompile(`summari[sz]|summary|resum[oaie]|síntese`), "Summarize key points", "Resumir pontos principais", "Summarize the main points, decisions and open questions separately.", "Separe no resumo os pontos principais, as decisões e as perguntas em aberto."},
	{regexp.MustCompile(`compar|versus|diferen|differ`), "Compare alternatives", "Comparar alternativas", "Compare the alternatives against the same criteria and explain the trade-offs.", "Compare as alternativas pelos mesmos critérios e explique as vantagens e desvantagens."},
	{regexp.MustCompile(`table|tabela|column|coluna|planilha|spreadsheet`), "Build a table", "Criar uma tabela", "Organize the result as a table with descriptive column names. Leave unknown values blank.", "Organize o resultado em uma tabela com colunas descritivas. Deixe valores desconhecidos em branco."},
	{regexp.MustCompile(`checklist|tasks?|tarefas?|next steps|próximos passos`), "List next steps", "Listar próximos passos", "List next steps in order. Include an owner or deadline only when supplied.", "Liste os próximos passos em ordem. Inclua responsáveis e prazos apenas quando informados."},
	{regexp.MustCompile(`e-?mail|reply|respost|mensagem|message`), "Draft a message", "Redigir uma mensagem", "Draft a short message with a subject, the relevant facts and a clear request. Leave it for review without sending.", "Escreva um rascunho curto com assunto, fatos relevantes e um pedido claro. Deixe para revisão sem enviar."},
	{regexp.MustCompile(`meeting|reunião|minutes|pauta`), "Organize meeting notes", "Organizar notas da reunião", "Group the meeting notes by topic and distinguish decisions from proposals.", "Agrupe as notas da reunião por assunto e diferencie decisões de propostas."},
	{regexp.MustCompile(`translat|tradu|idioma|language`), "Translate a text", "Traduzir um texto", "Ask for the target language and translate the text while preserving meaning and formatting.", "Pergunte o idioma de destino e traduza o texto mantendo o sentido e a formatação."},
	{regexp.MustCompile(`report|relatório|status|weekly|semanal`), "Prepare a report", "Preparar um relatório", "Structure the report around progress, risks and next steps. State which period it covers.", "Organize o relatório por avanços, riscos e próximos passos. Indique o período coberto."},
	{regexp.MustCompile(`review|revis|verifi|validat|proofread`), "Check a draft", "Revisar um rascunho", "Check each claim against the supplied material and flag anything that needs verification.", "Confira cada afirmação com o material fornecido e destaque o que precisa de verificação."},
	{regexp.MustCompile(`quote|orçamento|proposta|proposal`), "Prepare a proposal", "Preparar uma proposta", "Separate the proposed scope, assumptions, costs and exclusions. Ask about missing amounts.", "Separe o escopo proposto, as premissas, os custos e as exclusões. Pergunte pelos valores que faltam."},
	{regexp.MustCompile(`code|código|debug|testes?|tests?`), "Review code", "Revisar código", "Describe the expected behavior, check edge cases and suggest a test for each finding. Do not run commands.", "Descreva o comportamento esperado, verifique casos extremos e sugira um teste para cada achado. Não execute nada."},
}

func genericCopy(sk Skill, pt bool) SkillPackage {
	text := strings.ToLower(sk.Body + "\n" + sk.Title + "\n" + sk.Description)
	type step struct {
		at          int
		title, line string
	}
	var steps []step
	for _, rule := range instructions {
		if match := rule.match.FindStringIndex(text); match != nil {
			title, line := rule.title, rule.en
			if pt {
				title, line = rule.titulo, rule.pt
			}
			steps = append(steps, step{match[0], title, line})
		}
	}
	slices.SortStableFunc(steps, func(a, b step) int { return a.at - b.at })
	title := "Prepare a draft"
	intro := "Ask for the intended audience, goal and source material. Use only the information provided."
	fallback := "Organize the material into a concise draft. Separate facts, assumptions and unanswered questions."
	if pt {
		title = "Preparar um rascunho"
		intro = "Pergunte pelo público, pelo objetivo e pelo material de referência. Use apenas as informações fornecidas."
		fallback = "Organize o material em um rascunho conciso. Separe fatos, premissas e perguntas sem resposta."
	}
	if len(steps) == 0 {
		steps = append(steps, step{0, title, fallback})
	}
	lines := []string{intro, ""}
	for _, v := range steps {
		lines = append(lines, "- "+v.line)
	}
	return SkillPackage{Title: steps[0].title, Description: steps[0].line, Body: strings.Join(lines, "\n") + "\n"}
}

type reviewService struct {
	*Store
	key *serverkey.Key
}

func (s *Store) ReviewRoutes(mux *http.ServeMux, accounts *auth.Service, key *serverkey.Key) {
	if key == nil {
		return
	}
	rs := reviewService{s, key}
	const source = "/api/me/workspaces/{workspace}/skills/{skill}/submission"
	const queue = "/api/workspaces/{workspace}/skill-reviews"
	mux.Handle("GET "+source, accounts.RequireMember(http.HandlerFunc(rs.preview)))
	mux.Handle("POST "+source, accounts.RequireMember(http.HandlerFunc(rs.submit)))
	mux.Handle("GET "+queue, accounts.RequireMember(http.HandlerFunc(rs.reviews)))
	mux.Handle("POST "+queue+"/{review}", accounts.RequireOperator(http.HandlerFunc(rs.decide)))
	mux.Handle("GET "+queue+"/{review}/package", accounts.RequireOperator(http.HandlerFunc(rs.download)))
}

func (s reviewService) prepare(ctx context.Context, tx *sql.Tx, o Owner, id int64, locale string) (SubmissionPreview, error) {
	var out SubmissionPreview
	if _, err := s.authorize(ctx, tx, o, o.UserID); err != nil {
		return out, err
	}
	sk, err := scan(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM skills WHERE id=? AND origin='' AND `+ownerWhere, append([]any{id}, o.args()...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	var version int
	err = tx.QueryRowContext(ctx, `SELECT coalesce(max(version),0)+1,count(*) FILTER(WHERE state='pending')>0 FROM gallery_reviews
  WHERE workspace_id=? AND author=? AND kind='skill' AND source_id=?`, o.WorkspaceID, o.UserID, id).Scan(&version, &out.Pending)
	if err != nil || out.Pending {
		return out, err
	}
	p := genericCopy(sk, locale == "pt-BR")
	fingerprint := s.key.MAC("skill-gallery-id", fmt.Appendf(nil, "%d/%d/%d", o.WorkspaceID, o.UserID, id))
	p.ID = fmt.Sprintf("skill-%x", fingerprint[:12])
	p.Version = version
	entry, err := json.MarshalIndent(map[string]any{"id": p.ID, "version": version, "title": p.Title, "description": p.Description, "categories": []string{"writing"}, "path": p.path(), "sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(p.Body))), "size": len(p.Body)}, "", "  ")
	if err != nil {
		return out, err
	}
	p.Entry = string(entry)
	snapshot, err := json.Marshal([]any{sk, p})
	if err != nil {
		return out, err
	}
	out.Revision = fmt.Sprintf("%x", s.key.MAC("skill-gallery-review", snapshot))
	out.Package = &p
	return out, nil
}

func (p SkillPackage) path() string { return fmt.Sprintf("skills/%s-%d.md", p.ID, p.Version) }

func (s reviewService) preview(w http.ResponseWriter, r *http.Request) {
	o, _ := personalOwner(w, r)
	var out SubmissionPreview
	err := s.spaces.Snapshot(r.Context(), func(_ *access.Checker, tx *sql.Tx) error {
		var err error
		out, err = s.prepare(r.Context(), tx, o, skillID(r), r.URL.Query().Get("locale"))
		return err
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

func (s reviewService) submit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Confirm  bool   `json:"confirm"`
		Revision string `json:"revision"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	o, _ := personalOwner(w, r)
	ctx := r.Context()
	err := s.write(ctx, o, o.UserID, func(tx *sql.Tx) error {
		out, err := s.prepare(ctx, tx, o, skillID(r), r.URL.Query().Get("locale"))
		if err != nil {
			return err
		}
		if !in.Confirm || out.Package == nil || out.Revision != in.Revision {
			return apierr.New(409, apierr.CodeSkillPreviewStale, "review the current copy")
		}
		raw, err := json.Marshal(out.Package)
		if err != nil {
			return err
		}
		if err := galleryreview.CheckPending(ctx, tx, o.WorkspaceID, o.UserID); err != nil {
			return err
		}
		var review int64
		err = tx.QueryRowContext(ctx, `INSERT INTO gallery_reviews(workspace_id,author,kind,source_id,version,package) VALUES(?,?,'skill',?,?,?) RETURNING id`, o.WorkspaceID, o.UserID, skillID(r), out.Package.Version, string(raw)).Scan(&review)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: o.WorkspaceID, Actor: o.UserID, Action: audit.GallerySkillSubmitted, TargetType: audit.TargetWorkspace, Target: o.WorkspaceID, Details: audit.Details{"submission": review}})
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(204)
}

func (s reviewService) reviews(w http.ResponseWriter, r *http.Request) {
	o, _ := personalOwner(w, r)
	q := r.URL.Query()
	before, err := strconv.ParseInt(q.Get("before"), 10, 64)
	if q.Has("before") && (err != nil || before <= 0) {
		fail(w, r, ErrNotFound)
		return
	}
	queue := q.Get("queue") == "1"
	out := ReviewList{Reviews: []Review{}}
	ctx := r.Context()
	err = s.spaces.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
		if _, err := s.authorize(ctx, tx, o, o.UserID); err != nil {
			return err
		}
		if queue {
			ok, err := galleryreview.Operator(ctx, tx, o.WorkspaceID, o.UserID)
			if err != nil {
				return err
			}
			if !ok {
				return ErrNotFound
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,author=?,state,message,package FROM gallery_reviews WHERE workspace_id=? AND kind='skill' AND (author<>?)=? AND (?=0 OR id<?) ORDER BY id DESC LIMIT 11`, o.UserID, o.WorkspaceID, o.UserID, queue, before, before)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if len(out.Reviews) == 10 {
				out.More = true
				break
			}
			var item Review
			var raw string
			if err := rows.Scan(&item.ID, &item.Mine, &item.State, &item.Message, &raw); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(raw), &item.Package); err != nil {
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
	writeJSON(w, 200, out)
}

func (s reviewService) decide(w http.ResponseWriter, r *http.Request) {
	var in struct {
		State   string `json:"state"`
		Message string `json:"message"`
		Checked bool   `json:"checked"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Message = strings.TrimSpace(in.Message)
	if in.Message == "" || utf8.RuneCountInString(in.Message) > 500 || in.State == galleryreview.Approved && !in.Checked {
		apierr.Write(w, 400, apierr.CodeBadRequest, "missing review")
		return
	}
	o, _ := personalOwner(w, r)
	id, _ := strconv.ParseInt(r.PathValue("review"), 10, 64)
	err := s.write(r.Context(), o, o.UserID, func(tx *sql.Tx) error {
		return galleryreview.Decide(r.Context(), tx, o.WorkspaceID, o.UserID, id, "skill", in.State, in.Message)
	})
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(204)
}

func (s reviewService) download(w http.ResponseWriter, r *http.Request) {
	o, _ := personalOwner(w, r)
	id, _ := strconv.ParseInt(r.PathValue("review"), 10, 64)
	var p SkillPackage
	ctx := r.Context()
	err := s.spaces.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
		ok, err := galleryreview.Operator(ctx, tx, o.WorkspaceID, o.UserID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		var raw string
		err = tx.QueryRowContext(ctx, `SELECT package FROM gallery_reviews WHERE workspace_id=? AND kind='skill' AND id=? AND state='approved'`, o.WorkspaceID, id).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(raw), &p)
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	data, err := p.archive()
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=gallery-skill-%d.zip", id))
	_, _ = w.Write(data)
}

func (p SkillPackage) archive() ([]byte, error) {
	if validName(p.ID) != nil || p.Version < 1 {
		return nil, ErrNotFound
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for path, data := range map[string]string{"entry.json": p.Entry, p.path(): p.Body} {
		f, err := z.Create(path)
		if err != nil {
			return nil, err
		}
		if _, err = io.WriteString(f, data); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
