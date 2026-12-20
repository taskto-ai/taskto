package agentpolicy

import (
	"errors"
	"slices"

	"taskto.ai/taskto/internal/providers"
)

const (
	AllowAllOwnerMay = "owner_may"
	AllowAllNever    = "never"

	MaxModels = 200
	MaxSpaces = 200
)

var classes = []string{"read", "write", "destructive", "external", "browser", "computer"}

func Classes() []string { return slices.Clone(classes) }

func ApprovableClasses() []string {
	return slices.DeleteFunc(slices.Clone(classes), func(c string) bool { return c == "read" })
}

type SpaceRef struct {
	ID         int64 `json:"id"`
	Generation int64 `json:"generation"`
}

type Policy struct {
	Version               int64      `json:"version"`
	DeniedClasses         []string   `json:"denied_classes" apitypes:"nonnull"`
	ApprovalClasses       []string   `json:"approval_classes" apitypes:"nonnull"`
	AllowedModels         []string   `json:"allowed_models" apitypes:"nonnull"`
	DenyPersonalProviders bool       `json:"deny_personal_providers"`
	DenyPersonalCLILogins bool       `json:"deny_personal_cli_logins"`
	AllowAll              string     `json:"allow_all"`
	DeniedSpaces          []SpaceRef `json:"denied_spaces" apitypes:"nonnull"`
	UpdatedAt             *string    `json:"updated_at"`
}

type Changed struct {
	Error   string `json:"error"`
	Code    string `json:"code"`
	Current Policy `json:"current"`
}

func Default() Policy {
	return Policy{DeniedClasses: []string{}, ApprovalClasses: []string{}, AllowedModels: []string{}, AllowAll: AllowAllOwnerMay, DeniedSpaces: []SpaceRef{}}
}

type Kind string

const (
	KindToolCall    Kind = "tool_call"
	KindModelUse    Kind = "model_use"
	KindAllowAll    Kind = "allow_all"
	KindSpaceAccess Kind = "space_access"
)

type Source string

const (
	SourceServer           Source = "server"
	SourceWorkspace        Source = "workspace"
	SourcePersonalProvider Source = "personal_provider"
	SourcePersonalCLI      Source = "personal_cli"
)

type Request struct {
	Workspace int64
	Kind      Kind
	Class     string
	Model     string
	Source    Source
	Space     int64
	User      int64
}

type Reason string

const (
	ReasonToolClass        Reason = "tool_class_denied"
	ReasonModel            Reason = "model_not_allowed"
	ReasonPersonalProvider Reason = "personal_provider_denied"
	ReasonPersonalCLI      Reason = "personal_cli_denied"
	ReasonAllowAll         Reason = "allow_all_never"
	ReasonSpace            Reason = "space_denied"
)

func Reasons() []Reason {
	return []Reason{ReasonToolClass, ReasonModel, ReasonPersonalProvider, ReasonPersonalCLI, ReasonAllowAll, ReasonSpace}
}

type Decision struct {
	Allowed       bool
	NeedsApproval bool
	Reason        Reason
}

var (
	allow         = Decision{Allowed: true}
	allowApproved = Decision{Allowed: true, NeedsApproval: true}

	ErrInvalidRequest = errors.New("agentpolicy: the request is not one of the closed kinds")
)

func deny(r Reason) Decision { return Decision{Reason: r} }

func (p Policy) Admit(req Request) (Decision, error) {
	return p.admit(req, nil)
}

func (p Policy) admit(req Request, narrowing []string) (Decision, error) {
	switch req.Kind {
	case KindToolCall:
		if !slices.Contains(classes, req.Class) {
			return Decision{}, ErrInvalidRequest
		}
		if slices.Contains(p.DeniedClasses, req.Class) {
			return deny(ReasonToolClass), nil
		}
		if slices.Contains(p.ApprovalClasses, req.Class) {
			return allowApproved, nil
		}
	case KindModelUse:
		return p.admitModel(req, narrowing)
	case KindAllowAll:
		if p.AllowAll == AllowAllNever {
			return deny(ReasonAllowAll), nil
		}
	case KindSpaceAccess:
		if req.Space <= 0 {
			return Decision{}, ErrInvalidRequest
		}
		if slices.ContainsFunc(p.DeniedSpaces, func(r SpaceRef) bool { return r.ID == req.Space }) {
			return deny(ReasonSpace), nil
		}
	default:
		return Decision{}, ErrInvalidRequest
	}
	return allow, nil
}

func (p Policy) admitModel(req Request, narrowing []string) (Decision, error) {
	switch req.Source {
	case SourceServer, SourceWorkspace, SourcePersonalProvider, SourcePersonalCLI:
	default:
		return Decision{}, ErrInvalidRequest
	}
	if req.Model != "" && !providers.ValidModelID(req.Model) {
		return Decision{}, ErrInvalidRequest
	}
	if req.Source == SourcePersonalProvider && p.DenyPersonalProviders {
		return deny(ReasonPersonalProvider), nil
	}
	if req.Source == SourcePersonalCLI && p.DenyPersonalCLILogins {
		return deny(ReasonPersonalCLI), nil
	}
	if len(p.AllowedModels) > 0 && !slices.Contains(p.AllowedModels, req.Model) {
		return deny(ReasonModel), nil
	}
	if narrowing != nil && !slices.Contains(narrowing, req.Model) {
		return deny(ReasonModel), nil
	}
	return allow, nil
}

func (p Policy) sameRules(q Policy) bool {
	return slices.Equal(p.DeniedClasses, q.DeniedClasses) && slices.Equal(p.ApprovalClasses, q.ApprovalClasses) && slices.Equal(p.AllowedModels, q.AllowedModels) &&
		p.DenyPersonalProviders == q.DenyPersonalProviders && p.DenyPersonalCLILogins == q.DenyPersonalCLILogins &&
		p.AllowAll == q.AllowAll && slices.Equal(p.DeniedSpaces, q.DeniedSpaces)
}
