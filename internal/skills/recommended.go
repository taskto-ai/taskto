package skills

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"taskto.ai/taskto/internal/auth"
)

type Recommendation struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Body        string `json:"body"`
}

type Recommendations struct {
	Skills []Recommendation `json:"skills" apitypes:"nonnull"`
}

var packs = map[string][]Recommendation{
	"en": {
		{
			Name:        "taskto-meeting-notes",
			Title:       "Meeting notes",
			Description: "Turn a transcript or rough notes into decisions, next steps and open questions.",
			Body:        "Use only the notes supplied in the conversation. Group the result under Decisions, Next steps and Open questions. Include an owner and a due date for each step when stated. Mark missing details as unknown. Keep proposals separate from decisions. Reply in the conversation without changing documents or creating tasks.",
		},
		{
			Name:        "taskto-weekly-update",
			Title:       "Weekly update",
			Description: "Draft a short team update from the progress notes you provide.",
			Body:        "Work from the progress notes in the conversation. Start with one sentence on the most important outcome. Group the remaining points by completed work, blockers and next week. Identify what help is needed and from whom only when the notes say so. Return a draft in the conversation and leave sending to the person.",
		},
		{
			Name:        "taskto-plain-language",
			Title:       "Plain language",
			Description: "Make a draft easier to read while preserving its meaning and details.",
			Body:        "Rewrite the supplied draft in the same language. Lead with the main point. Use short sentences, explain necessary jargon and keep names, dates, numbers, caveats and commitments intact. Flag ambiguous details separately. Return the revised text here without editing any files.",
		},
	},
	"pt-BR": {
		{
			Name:        "taskto-meeting-notes",
			Title:       "Ata de reunião",
			Description: "Organize transcrições ou anotações em decisões, próximos passos e questões em aberto.",
			Body:        "Use apenas as anotações fornecidas na conversa. Organize o resultado em Decisões, Próximos passos e Questões em aberto. Inclua o responsável e o prazo de cada passo quando constarem nas notas. Indique quando faltarem dados. Separe propostas de decisões. Responda na conversa sem alterar documentos ou criar tarefas.",
		},
		{
			Name:        "taskto-weekly-update",
			Title:       "Resumo semanal",
			Description: "Prepare um resumo para a equipe com base nas suas anotações sobre o andamento do trabalho.",
			Body:        "Use as anotações sobre o andamento do trabalho fornecidas na conversa. Comece com uma frase sobre o resultado mais importante. Agrupe os demais pontos em trabalho concluído, impedimentos e próxima semana. Indique a ajuda necessária e quem pode ajudar apenas se isso constar nas notas. Apresente o rascunho na conversa e deixe o envio para a pessoa.",
		},
		{
			Name:        "taskto-plain-language",
			Title:       "Linguagem simples",
			Description: "Simplifique a leitura de um rascunho sem perder o sentido ou os detalhes.",
			Body:        "Reescreva o rascunho fornecido no mesmo idioma. Comece pelo ponto principal. Use frases curtas, explique termos técnicos necessários e preserve nomes, datas, números, ressalvas e compromissos. Destaque ambiguidades à parte. Apresente a revisão na conversa sem editar arquivos.",
		},
	},
}

func RecommendedPack(locale string) []Recommendation {
	return append([]Recommendation(nil), packs[locale]...)
}

const recommendedPrefix = "recommended:"

func recommendation(locale, name string) (Input, bool) {
	for _, item := range packs[locale] {
		if item.Name == name {
			return Input{Name: name, Title: item.Title, Description: item.Description, Body: item.Body, Origin: recommendedPrefix + locale + ":" + name}, true
		}
	}
	return Input{}, false
}

func currentRecommendation(sk Skill) Skill {
	if sk.Scope != ScopeUser || !strings.HasPrefix(sk.Origin, recommendedPrefix) {
		return sk
	}
	locale, name, _ := strings.Cut(strings.TrimPrefix(sk.Origin, recommendedPrefix), ":")
	item, ok := recommendation(locale, name)
	if !ok || name != sk.Name {
		sk.Enabled = false
		return sk
	}
	sk.Title, sk.Description, sk.Body = item.Title, item.Description, item.Body
	return sk
}

func customize(ctx context.Context, tx *sql.Tx, o Owner, id int64) error {
	sk, err := scan(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM skills WHERE id = ? AND `+ownerWhere, append([]any{id}, o.args()...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil || (!strings.HasPrefix(sk.Origin, recommendedPrefix) && !strings.HasPrefix(sk.Origin, "gallery:")) {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE skills SET title = ?, description = ?, body = ?, enabled = ?, origin = '' WHERE id = ?`, sk.Title, sk.Description, sk.Body, sk.Enabled, id)
	return err
}

func (s *Store) recommendedRoutes(mux *http.ServeMux, accounts *auth.Service, path string) {
	mux.Handle("GET "+path, accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pack, ok := packs[r.URL.Query().Get("locale")]
		if !ok {
			pack = packs["en"]
		}
		writeJSON(w, http.StatusOK, Recommendations{Skills: pack})
	})))
	mux.Handle("POST "+path, accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Locale string `json:"locale"`
			Name   string `json:"name"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		in, ok := recommendation(req.Locale, req.Name)
		if !ok {
			fail(w, r, ErrNotFound)
			return
		}
		owner, _ := personalOwner(w, r)
		created, err := s.Create(r.Context(), owner, caller(r), in)
		if err != nil {
			fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusCreated, created)
	})))
}
