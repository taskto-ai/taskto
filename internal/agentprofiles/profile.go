package agentprofiles

type Scope string

const (
	ScopeUser      Scope = "user"
	ScopeSpace     Scope = "space"
	ScopeWorkspace Scope = "workspace"
)

type Owner struct {
	Scope           Scope
	WorkspaceID     int64
	UserID          int64
	SpaceID         int64
	SpaceGeneration int64
}

type Profile struct {
	ID           int64   `json:"id"`
	Scope        Scope   `json:"scope"`
	SpaceID      *int64  `json:"space_id,omitempty"`
	Name         string  `json:"name"`
	Title        string  `json:"title"`
	Icon         string  `json:"icon"`
	Description  string  `json:"description"`
	Instructions string  `json:"instructions"`
	SkillsMode   string  `json:"skills_mode"`
	SkillIDs     []int64 `json:"skill_ids" apitypes:"nonnull"`
	Enabled      bool    `json:"enabled"`
	UpdatedAt    string  `json:"updated_at"`
}
