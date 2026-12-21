package starterpacks

import (
	"context"
	"database/sql"
	"net/http"
	"slices"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

type Counts struct {
	Spaces     int `json:"spaces"`
	Boards     int `json:"boards"`
	Glossaries int `json:"glossaries"`
	Skills     int `json:"skills"`
	Apps       int `json:"apps"`
}

type ListedItem struct {
	Key     string `json:"key"`
	Kind    Kind   `json:"kind"`
	Applied bool   `json:"applied"`
}

type PackSummary struct {
	ID          string       `json:"id"`
	Version     int          `json:"version"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Counts      Counts       `json:"counts"`
	Items       []ListedItem `json:"items" apitypes:"nonnull"`
}

type Listing struct {
	Locale string        `json:"locale"`
	Packs  []PackSummary `json:"packs" apitypes:"nonnull"`
}

var reasonCodes = map[Reason]apierr.Code{
	ReasonNotWritable:      apierr.CodeStarterPackReasonNotWritable,
	ReasonLimit:            apierr.CodeStarterPackReasonLimit,
	ReasonQuota:            apierr.CodeStarterPackReasonQuota,
	ReasonWorkspaceClosing: apierr.CodeStarterPackReasonWorkspaceClosing,
	ReasonTemplateMissing:  apierr.CodeStarterPackReasonTemplateMissing,
	ReasonNeedsItem:        apierr.CodeStarterPackReasonNeedsItem,
	ReasonNotSupportedYet:  apierr.CodeStarterPackReasonNotSupportedYet,
	ReasonWriteRefused:     apierr.CodeStarterPackReasonWriteRefused,
	ReasonWriteFailed:      apierr.CodeStarterPackReasonWriteFailed,
	ReasonTemplateNotSafe:  apierr.CodeStarterPackReasonTemplateNotAllowed,
	ReasonTemplateNoRoles:  apierr.CodeStarterPackReasonTemplateWithoutRoles,
	ReasonNeedsBoard:       apierr.CodeStarterPackReasonNeedsBoard,
}

func AllReasons() []Reason {
	out := make([]Reason, 0, len(reasonCodes))
	for r := range reasonCodes {
		out = append(out, r)
	}
	slices.Sort(out)
	return out
}

func (r Reason) Code() apierr.Code { return reasonCodes[r] }

func (s *Service) List(ctx context.Context, caller, workspace int64, locale string) (Listing, error) {
	if !slices.Contains(Locales, locale) {
		return Listing{}, apierr.New(http.StatusBadRequest, apierr.CodeStarterPackLocale, "a pack is listed in one of its languages")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Listing{}, err
	}
	defer func() { _ = tx.Rollback() }()
	role, member, err := auth.MemberRole(ctx, tx, workspace, caller)
	if err != nil {
		return Listing{}, err
	}
	if !member || role != auth.RoleAdmin {
		return Listing{}, apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	}
	packs, err := Packs()
	if err != nil {
		return Listing{}, err
	}
	templates, err := s.templates()
	if err != nil {
		return Listing{}, err
	}
	out := Listing{Locale: locale, Packs: make([]PackSummary, 0, len(packs))}
	for _, p := range packs {
		ledger, err := loadLedger(ctx, tx, workspace, p.ID)
		if err != nil {
			return Listing{}, err
		}
		name, _ := p.Name.In(locale)
		description, _ := p.Description.In(locale)
		sum := PackSummary{ID: p.ID, Version: p.Version, Name: name, Description: description, Items: []ListedItem{}}
		for _, it := range p.items(locale, templates) {
			e, done := ledger[it.Key]
			sum.Items = append(sum.Items, ListedItem{Key: it.Key, Kind: it.Kind, Applied: done && e.kind == it.Kind})
			sum.Counts.add(it.Kind)
		}
		out.Packs = append(out.Packs, sum)
	}
	return out, nil
}

func (c *Counts) add(k Kind) {
	switch k {
	case KindSpace:
		c.Spaces++
	case KindBoard:
		c.Boards++
	case KindGlossary:
		c.Glossaries++
	case KindSkill:
		c.Skills++
	case KindApp:
		c.Apps++
	}
}
