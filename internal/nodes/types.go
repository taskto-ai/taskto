package nodes

import "time"

type NodePairing struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Node struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	OS         string  `json:"os"`
	Version    string  `json:"version"`
	Address    string  `json:"address"`
	Phrase     string  `json:"phrase"`
	Install    string  `json:"install"`
	CreatedAt  string  `json:"created_at"`
	Confirmed  bool    `json:"confirmed"`
	Workspaces []int64 `json:"workspaces" apitypes:"nonnull"`

	Behind      bool        `json:"behind"`
	Online      bool        `json:"online"`
	LastSeenAt  *string     `json:"last_seen_at"`
	LastAddress *string     `json:"last_address"`
	Doctor      *NodeDoctor `json:"doctor"`
}

type NodeList struct {
	Nodes         []Node  `json:"nodes" apitypes:"nonnull"`
	WorkspacesOff []int64 `json:"workspaces_off" apitypes:"nonnull"`
}

type PairedNode struct {
	NodeID     int64  `json:"node_id"`
	UserID     int64  `json:"user_id"`
	Identity   string `json:"identity"`
	Credential string `json:"credential"`
	Phrase     string `json:"phrase"`
}

type workspaceSet struct {
	Workspaces *[]int64 `json:"workspaces"`
}
