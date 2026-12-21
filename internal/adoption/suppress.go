package adoption

const (
	DefaultMinGroup = 5
	MinGroupFloor   = 3
)

type Status string

const (
	StatusShown      Status = "shown"
	StatusSuppressed Status = "suppressed"
	StatusUnreported Status = "unreported"
)

type Figure struct {
	Status Status `json:"status"`
	Value  *int64 `json:"value"`
}

func EffectiveMin(n int64) int64 {
	if n < MinGroupFloor {
		return MinGroupFloor
	}
	return n
}

func LeavesFew(whole, own, limit int64) bool {
	rest := whole - own
	return rest > 0 && rest < limit
}

func GroupShown(members, limit int64) bool {
	return members >= limit
}

func SplitShown(own, whole, limit int64) bool {
	return own >= limit && whole-own >= limit
}

func GroupAgentsShown(agents, members, workspaceAgents, workspaceMembers, limit int64) bool {
	if !SplitShown(agents, members, limit) {
		return false
	}
	return workspaceMembers == members || SplitShown(workspaceAgents-agents, workspaceMembers-members, limit)
}

func number(v int64) Figure {
	return Figure{Status: StatusShown, Value: &v}
}

func hidden() Figure {
	return Figure{Status: StatusSuppressed}
}

func gated(shown bool, v int64) Figure {
	if !shown {
		return hidden()
	}
	return number(v)
}

func gatedTokens(shown bool, v *int64) Figure {
	if !shown {
		return hidden()
	}
	if v == nil {
		return Figure{Status: StatusUnreported}
	}
	return number(*v)
}
