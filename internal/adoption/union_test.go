package adoption

import (
	"math/rand"
	"testing"
)

func seq(from, to int64) []int64 {
	out := make([]int64, 0, to-from)
	for i := from; i < to; i++ {
		out = append(out, i)
	}
	return out
}

func flags(n int) []bool {
	out := make([]bool, n)
	for i := range out {
		out[i] = true
	}
	return out
}

func TestTheMembersOutsideEveryShownGroupAreNeverBetweenOneAndNMinusOne(t *testing.T) {
	for _, tc := range []struct {
		name   string
		people int64
		groups [][]int64
		want   []bool
	}{
		{"30 people, 14 and 15, one outside", 30, [][]int64{seq(0, 14), seq(14, 29)}, []bool{true, false}},
		{"two outside", 30, [][]int64{seq(0, 14), seq(14, 28)}, []bool{false, true}},
		{"four outside, one short of N", 30, [][]int64{seq(0, 13), seq(13, 26)}, []bool{false, true}},
		{"five outside, at N", 30, [][]int64{seq(0, 13), seq(13, 25)}, []bool{true, true}},
		{"nobody outside", 30, [][]int64{seq(0, 15), seq(15, 30)}, []bool{true, true}},
		{"three groups, one outside", 30, [][]int64{seq(0, 10), seq(10, 20), seq(20, 29)}, []bool{false, true, true}},
		{"a third group makes the outside whole", 30, [][]int64{seq(0, 14), seq(14, 29), seq(29, 30)}, []bool{true, false, true}},
		{"overlapping groups that cannot be added", 30, [][]int64{seq(0, 16), seq(10, 29)}, []bool{true, true}},
		{"an overlapping third group does not lift the guard", 30, [][]int64{seq(0, 14), seq(14, 29), seq(10, 18)}, []bool{true, false, true}},
		{"a group inside another is not a sum", 30, [][]int64{seq(0, 15), seq(0, 8), seq(15, 29)}, []bool{false, true, true}},
	} {
		got := flags(len(tc.groups))
		GuardUnion(seq(0, tc.people), tc.groups, got, nil, 5)
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s: shown = %v, want %v", tc.name, got, tc.want)
				break
			}
		}
	}
}

func property(ranges ...[2]int64) map[int64]bool {
	has := map[int64]bool{}
	for _, r := range ranges {
		for _, id := range seq(r[0], r[1]) {
			has[id] = true
		}
	}
	return has
}

func TestTheAgentUsersOutsideEveryShownGroupNeedNAndNOnEachSide(t *testing.T) {
	for _, tc := range []struct {
		name   string
		people int64
		groups [][]int64
		has    map[int64]bool
		want   []bool
	}{
		{"the one outside is not an agent user", 30, [][]int64{seq(0, 14), seq(14, 29)},
			property([2]int64{0, 7}, [2]int64{14, 22}), []bool{true, false}},
		{"the one outside is an agent user", 30, [][]int64{seq(0, 14), seq(14, 29)},
			property([2]int64{0, 7}, [2]int64{14, 21}, [2]int64{29, 30}), []bool{true, false}},
		{"five outside, two of them agent users", 30, [][]int64{seq(0, 13), seq(13, 25)},
			property([2]int64{0, 7}, [2]int64{13, 20}, [2]int64{25, 27}), []bool{false, true}},
		{"five outside, all of them agent users", 30, [][]int64{seq(0, 13), seq(13, 25)},
			property([2]int64{0, 7}, [2]int64{13, 20}, [2]int64{25, 30}), []bool{false, true}},
		{"ten outside, five of them agent users", 35, [][]int64{seq(0, 13), seq(13, 25)},
			property([2]int64{0, 7}, [2]int64{13, 20}, [2]int64{25, 30}), []bool{true, true}},
	} {
		got := flags(len(tc.groups))
		GuardUnion(seq(0, tc.people), tc.groups, got, tc.has, 5)
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s: shown = %v, want %v", tc.name, got, tc.want)
				break
			}
		}
	}
}

func TestAGuardThatRunsOutOfSearchHidesFiguresInsteadOfLettingThemThrough(t *testing.T) {
	groups := [][]int64{seq(0, 15), seq(15, 30)}
	shown := flags(len(groups))
	guardUnion(seq(0, 30), groups, shown, nil, 5, 1)
	if shown[0] && shown[1] {
		t.Fatalf("a search that gave up left %v shown", shown)
	}
	shown = flags(len(groups))
	guardUnion(seq(0, 30), groups, shown, nil, 5, unionSearchBudget)
	if !shown[0] || !shown[1] {
		t.Fatalf("a search that finished hid %v for a split with no one outside", shown)
	}
}

func TestManySmallGroupsThatLeaveTenOutsideKeepEveryGroup(t *testing.T) {
	people := seq(0, 210)
	var groups [][]int64
	for i := int64(0); i < 20; i++ {
		groups = append(groups, seq(i*10, i*10+10))
	}
	has := map[int64]bool{}
	for _, id := range people {
		if id%2 == 0 {
			has[id] = true
		}
	}
	for _, family := range []map[int64]bool{nil, has} {
		shown := flags(len(groups))
		GuardUnion(people, groups, shown, family, 5)
		for i, ok := range shown {
			if !ok {
				t.Fatalf("property=%v: group %d hidden though ten people stay outside every sum", family != nil, i)
			}
		}
	}
}

func TestASeededRunNeverLeavesAFewPeopleToASubtractionOfDisjointShownGroups(t *testing.T) {
	rng := rand.New(rand.NewSource(20261220))
	for run := 0; run < 4000; run++ {
		n := int64(8 + rng.Intn(40))
		limit := int64(3 + rng.Intn(4))
		people := seq(0, n)
		var groups [][]int64
		count := 2 + rng.Intn(6)
		for g := 0; g < count; g++ {
			var members []int64
			if rng.Intn(3) == 0 {
				for _, id := range people {
					if rng.Intn(3) == 0 {
						members = append(members, id)
					}
				}
			} else {
				cut := rng.Int63n(n + 1)
				start := rng.Int63n(n)
				for i := start; i < start+cut && i < n; i++ {
					members = append(members, i)
				}
			}
			groups = append(groups, members)
		}
		has := map[int64]bool{}
		density := 1 + rng.Intn(4)
		for _, id := range people {
			if rng.Intn(5) < density {
				has[id] = true
			}
		}
		for _, family := range []map[int64]bool{nil, has} {
			shown := make([]bool, len(groups))
			for i, g := range groups {
				shown[i] = int64(len(g)) >= limit
			}
			GuardUnion(people, groups, shown, family, limit)
			if rest, restHas, bad := isolatedBySubtraction(people, groups, shown, family, limit); bad {
				t.Fatalf("run %d, N=%d, property=%v: shown %v leave %d people with %d of the property", run, limit, family != nil, shown, rest, restHas)
			}
		}
	}
}

func isolatedBySubtraction(people []int64, groups [][]int64, shown []bool, has map[int64]bool, limit int64) (int64, int64, bool) {
	sets := make([]map[int64]bool, len(groups))
	for i, g := range groups {
		sets[i] = map[int64]bool{}
		for _, id := range g {
			sets[i][id] = true
		}
	}
	for mask := 1; mask < 1<<len(groups); mask++ {
		covered := map[int64]bool{}
		ok := true
		for i := range groups {
			if mask&(1<<i) == 0 {
				continue
			}
			if !shown[i] {
				ok = false
				break
			}
			for id := range sets[i] {
				if covered[id] {
					ok = false
				}
				covered[id] = true
			}
			if !ok {
				break
			}
		}
		if !ok {
			continue
		}
		var rest, restHas int64
		for _, id := range people {
			if covered[id] {
				continue
			}
			rest++
			if has[id] {
				restHas++
			}
		}
		if rest == 0 {
			continue
		}
		if has == nil && rest < limit {
			return rest, 0, true
		}
		if has != nil && (restHas < limit || rest-restHas < limit) {
			return rest, restHas, true
		}
	}
	return 0, 0, false
}
