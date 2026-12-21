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

const unionSearchBudget = 200000

type cover struct {
	bits []uint64
	size int64
	prop int64
}

func newCover(users []int64, index map[int64]int, words int, has map[int64]bool) cover {
	c := cover{bits: make([]uint64, words)}
	for _, id := range users {
		i, ok := index[id]
		if !ok || c.bits[i/64]&(1<<(i%64)) != 0 {
			continue
		}
		c.bits[i/64] |= 1 << (i % 64)
		c.size++
		if has[id] {
			c.prop++
		}
	}
	return c
}

func (c cover) disjoint(used []uint64) bool {
	for i, w := range c.bits {
		if w&used[i] != 0 {
			return false
		}
	}
	return true
}

func isolatesFew(rest, restProp, limit int64, property bool) bool {
	if rest == 0 {
		return false
	}
	if !property {
		return rest < limit
	}
	return restProp < limit || rest-restProp < limit
}

type unionSearch struct {
	sets       []cover
	candidates []int
	whole      int64
	wholeProp  int64
	limit      int64
	property   bool
	budget     int
	exhausted  bool
	witness    []int
	reachSize  []int64
	reachProp  []int64
}

func (s *unionSearch) reaches(from int, size, prop int64) bool {
	maxSize := size + s.reachSize[from]
	maxProp := prop + s.reachProp[from]
	if !s.property {
		return maxSize > s.whole-s.limit
	}
	return maxProp > s.wholeProp-s.limit || maxSize-maxProp > s.whole-s.wholeProp-s.limit
}

func (s *unionSearch) walk(from int, used []uint64, size, prop int64, chosen []int) bool {
	s.budget--
	if s.budget < 0 {
		s.exhausted = true
		return true
	}
	if len(chosen) > 0 && isolatesFew(s.whole-size, s.wholeProp-prop, s.limit, s.property) {
		s.witness = append([]int(nil), chosen...)
		return true
	}
	if !s.reaches(from, size, prop) {
		return false
	}
	for k := from; k < len(s.candidates); k++ {
		c := s.sets[s.candidates[k]]
		if !c.disjoint(used) {
			continue
		}
		next := make([]uint64, len(used))
		for i := range used {
			next[i] = used[i] | c.bits[i]
		}
		if s.walk(k+1, next, size+c.size, prop+c.prop, append(chosen, s.candidates[k])) {
			return true
		}
	}
	return false
}

func largest(sets []cover, among []int) int {
	best := among[0]
	for _, i := range among[1:] {
		if sets[i].size > sets[best].size {
			best = i
		}
	}
	return best
}

func GuardUnion(population []int64, groups [][]int64, shown []bool, has map[int64]bool, limit int64) {
	guardUnion(population, groups, shown, has, limit, unionSearchBudget)
}

func guardUnion(population []int64, groups [][]int64, shown []bool, has map[int64]bool, limit int64, budget int) {
	index := make(map[int64]int, len(population))
	for i, id := range population {
		index[id] = i
	}
	words := (len(population) + 63) / 64
	sets := make([]cover, len(groups))
	for i, g := range groups {
		sets[i] = newCover(g, index, words, has)
	}
	everyone := newCover(population, index, words, has)
	for {
		var candidates []int
		for i := range groups {
			if shown[i] && sets[i].size > 0 {
				candidates = append(candidates, i)
			}
		}
		if len(candidates) == 0 {
			return
		}
		reachSize := make([]int64, len(candidates)+1)
		reachProp := make([]int64, len(candidates)+1)
		for k := len(candidates) - 1; k >= 0; k-- {
			reachSize[k] = reachSize[k+1] + sets[candidates[k]].size
			reachProp[k] = reachProp[k+1] + sets[candidates[k]].prop
		}
		search := &unionSearch{
			reachSize:  reachSize,
			reachProp:  reachProp,
			sets:       sets,
			candidates: candidates,
			whole:      everyone.size,
			wholeProp:  everyone.prop,
			limit:      limit,
			property:   has != nil,
			budget:     budget,
		}
		if !search.walk(0, make([]uint64, words), 0, 0, nil) {
			return
		}
		among := search.witness
		if search.exhausted {
			among = candidates
		}
		shown[largest(sets, among)] = false
	}
}
