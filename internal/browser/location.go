package browser

type LocationKind string

const (
	OnServer   LocationKind = "server"
	OnComputer LocationKind = "computer"
)

type Location struct {
	Kind   LocationKind `json:"kind"`
	NodeID int64        `json:"node_id,omitempty"`
	Name   string       `json:"name,omitempty"`
	Online bool         `json:"online"`
	Gone   bool         `json:"gone,omitempty"`
}

type Computer struct {
	ID         int64
	Name       string
	Workspaces []int64
	Online     bool
}
