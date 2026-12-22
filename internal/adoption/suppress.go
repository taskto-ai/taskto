package adoption

import "strconv"

const (
	DefaultMinGroup = 5
	MinGroupFloor   = 5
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

type Family int

const (
	Counted Family = iota
	Split
)

type atomGuard struct {
	family  Family
	limit   int64
	shown   []bool
	members [][]int
	vectors [][]int
	holds   []bool
	atomOf  []int
	atoms   map[string]int
	byAtom  [][]int
}

func GuardAtoms(family Family, population []int64, groups [][]int64, shown []bool, has map[int64]bool, limit int64) {
	a := newAtomGuard(family, population, groups, shown, has, limit)
	for a.hideOne() {
	}
}

func newAtomGuard(family Family, population []int64, groups [][]int64, shown []bool, has map[int64]bool, limit int64) *atomGuard {
	index := make(map[int64]int, len(population))
	var holds []bool
	for _, id := range population {
		if _, dup := index[id]; dup {
			continue
		}
		index[id] = len(holds)
		holds = append(holds, has[id])
	}
	a := &atomGuard{
		family:  family,
		limit:   limit,
		shown:   shown,
		members: make([][]int, len(groups)),
		vectors: make([][]int, len(holds)),
		holds:   holds,
		atomOf:  make([]int, len(holds)),
		atoms:   map[string]int{},
	}
	last := make([]int, len(holds))
	for gi, g := range groups {
		for _, id := range g {
			i, ok := index[id]
			if !ok || last[i] == gi+1 {
				continue
			}
			last[i] = gi + 1
			a.members[gi] = append(a.members[gi], i)
			if shown[gi] {
				a.vectors[i] = append(a.vectors[i], gi)
			}
		}
	}
	for i, v := range a.vectors {
		a.atomOf[i] = a.intern(v)
	}
	return a
}

func atomKey(vector []int) string {
	b := make([]byte, 0, len(vector)*4)
	for _, g := range vector {
		b = strconv.AppendInt(b, int64(g), 10)
		b = append(b, ',')
	}
	return string(b)
}

func without(vector []int, group int) []int {
	out := make([]int, 0, len(vector))
	for _, g := range vector {
		if g != group {
			out = append(out, g)
		}
	}
	return out
}

func (a *atomGuard) intern(vector []int) int {
	key := atomKey(vector)
	if id, ok := a.atoms[key]; ok {
		return id
	}
	id := len(a.byAtom)
	a.atoms[key] = id
	a.byAtom = append(a.byAtom, vector)
	return id
}

func (a *atomGuard) offends(size, prop int64) bool {
	if size == 0 {
		return false
	}
	if a.family == Counted {
		return size < a.limit
	}
	return prop < a.limit || size-prop < a.limit
}

func (a *atomGuard) hideOne() bool {
	size := make([]int64, len(a.byAtom))
	prop := make([]int64, len(a.byAtom))
	for i, id := range a.atomOf {
		size[id]++
		if a.holds[i] {
			prop[id]++
		}
	}
	smallest := int64(-1)
	var offending []int
	for id := range size {
		if !a.offends(size[id], prop[id]) {
			continue
		}
		switch {
		case smallest < 0 || size[id] < smallest:
			smallest = size[id]
			offending = []int{id}
		case size[id] == smallest:
			offending = append(offending, id)
		}
	}
	if len(offending) == 0 {
		return false
	}
	var touching []int
	for _, id := range offending {
		touching = append(touching, a.byAtom[id]...)
	}
	if len(touching) == 0 {
		for id, vector := range a.byAtom {
			if size[id] > 0 && len(vector) == 1 {
				touching = append(touching, vector[0])
			}
		}
	}
	if len(touching) == 0 {
		for g, ok := range a.shown {
			if ok && len(a.members[g]) > 0 {
				touching = append(touching, g)
			}
		}
	}
	if len(touching) == 0 {
		return false
	}
	a.hide(a.largest(touching))
	return true
}

func (a *atomGuard) largest(among []int) int {
	best := -1
	for _, g := range among {
		if best < 0 || len(a.members[g]) > len(a.members[best]) || (len(a.members[g]) == len(a.members[best]) && g < best) {
			best = g
		}
	}
	return best
}

func (a *atomGuard) hide(group int) {
	a.shown[group] = false
	for _, p := range a.members[group] {
		a.vectors[p] = without(a.vectors[p], group)
		a.atomOf[p] = a.intern(a.vectors[p])
	}
}
