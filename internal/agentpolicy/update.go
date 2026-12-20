package agentpolicy

import (
	"cmp"
	"net/http"
	"slices"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/providers"
)

type Update struct {
	Version               *int64      `json:"version"`
	DeniedClasses         *[]string   `json:"denied_classes"`
	ApprovalClasses       *[]string   `json:"approval_classes"`
	AllowedModels         *[]string   `json:"allowed_models"`
	DenyPersonalProviders *bool       `json:"deny_personal_providers"`
	DenyPersonalCLILogins *bool       `json:"deny_personal_cli_logins"`
	AllowAll              *string     `json:"allow_all"`
	DeniedSpaces          *[]SpaceRef `json:"denied_spaces"`
}

type InvalidReason string

const (
	InvalidMissingField  InvalidReason = "missing_field"
	InvalidVersion       InvalidReason = "version"
	InvalidClass         InvalidReason = "unknown_class"
	InvalidApprovalClass InvalidReason = "approval_class"
	InvalidModel         InvalidReason = "model"
	InvalidTooManyModels InvalidReason = "too_many_models"
	InvalidAllowAll      InvalidReason = "allow_all"
	InvalidTooManySpaces InvalidReason = "too_many_spaces"
	InvalidSpace         InvalidReason = "space"
	InvalidSpaceChanged  InvalidReason = "space_changed"
)

type InvalidError struct{ Reason InvalidReason }

func (e *InvalidError) Error() string { return "invalid agent policy: " + string(e.Reason) }

func (e *InvalidError) API() *apierr.Error {
	return apierr.New(http.StatusBadRequest, apierr.CodeAgentPolicyInvalid, "that agent policy can't be saved", apierr.Params{"reason": string(e.Reason)})
}

type checked struct {
	version int64
	rules   Policy
}

func (u Update) check() (checked, error) {
	if u.Version == nil || u.DeniedClasses == nil || u.ApprovalClasses == nil || u.AllowedModels == nil || u.DenyPersonalProviders == nil ||
		u.DenyPersonalCLILogins == nil || u.AllowAll == nil || u.DeniedSpaces == nil {
		return checked{}, &InvalidError{InvalidMissingField}
	}
	if *u.Version < 0 {
		return checked{}, &InvalidError{InvalidVersion}
	}
	rules := Default()
	rules.DenyPersonalProviders = *u.DenyPersonalProviders
	rules.DenyPersonalCLILogins = *u.DenyPersonalCLILogins
	for _, c := range *u.DeniedClasses {
		if !slices.Contains(classes, c) {
			return checked{}, &InvalidError{InvalidClass}
		}
	}
	rules.DeniedClasses = sortedUnique(*u.DeniedClasses)
	approvable := ApprovableClasses()
	for _, c := range *u.ApprovalClasses {
		if !slices.Contains(approvable, c) {
			return checked{}, &InvalidError{InvalidApprovalClass}
		}
	}
	rules.ApprovalClasses = sortedUnique(*u.ApprovalClasses)
	if len(*u.AllowedModels) > MaxModels {
		return checked{}, &InvalidError{InvalidTooManyModels}
	}
	for _, m := range *u.AllowedModels {
		if !providers.ValidModelID(m) {
			return checked{}, &InvalidError{InvalidModel}
		}
	}
	rules.AllowedModels = sortedUnique(*u.AllowedModels)
	switch *u.AllowAll {
	case AllowAllOwnerMay, AllowAllNever:
		rules.AllowAll = *u.AllowAll
	default:
		return checked{}, &InvalidError{InvalidAllowAll}
	}
	if len(*u.DeniedSpaces) > MaxSpaces {
		return checked{}, &InvalidError{InvalidTooManySpaces}
	}
	for _, ref := range *u.DeniedSpaces {
		if ref.ID <= 0 || ref.Generation <= 0 {
			return checked{}, &InvalidError{InvalidSpace}
		}
	}
	spaces := slices.Clone(*u.DeniedSpaces)
	slices.SortFunc(spaces, func(a, b SpaceRef) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Generation, b.Generation))
	})
	spaces = slices.Compact(spaces)
	for i := 1; i < len(spaces); i++ {
		if spaces[i].ID == spaces[i-1].ID {
			return checked{}, &InvalidError{InvalidSpace}
		}
	}
	rules.DeniedSpaces = spaces
	return checked{version: *u.Version, rules: rules}, nil
}

func sortedUnique(in []string) []string {
	out := slices.Clone(in)
	if out == nil {
		out = []string{}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
