package adoption

import (
	"fmt"
	"math/rand"
	"testing"
	"time"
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
		{"a third group makes the outside whole", 30, [][]int64{seq(0, 12), seq(12, 24), seq(24, 30)}, []bool{true, true, true}},
		{"overlapping groups that leave one outside", 30, [][]int64{seq(0, 16), seq(10, 29)}, []bool{true, false}},
		{"overlapping groups that leave ten outside", 30, [][]int64{seq(0, 12), seq(6, 18)}, []bool{true, true}},
		{"an overlapping third group does not lift the guard", 30, [][]int64{seq(0, 14), seq(14, 29), seq(10, 18)}, []bool{false, false, true}},
		{"a parent with two disjoint children and one person left", 30, [][]int64{seq(0, 17), seq(0, 8), seq(8, 16)}, []bool{false, true, true}},
		{"a group inside another is not a sum", 30, [][]int64{seq(0, 15), seq(0, 8), seq(15, 29)}, []bool{false, true, true}},
	} {
		got := initiallyShown(tc.groups, 5)
		GuardAtoms(Counted, seq(0, tc.people), tc.groups, got, nil, 5)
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
		got := initiallyShown(tc.groups, 5)
		GuardAtoms(Split, seq(0, tc.people), tc.groups, got, tc.has, 5)
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s: shown = %v, want %v", tc.name, got, tc.want)
				break
			}
		}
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
	for _, kind := range []Family{Counted, Split} {
		shown := flags(len(groups))
		GuardAtoms(kind, people, groups, shown, has, 5)
		for i, ok := range shown {
			if !ok {
				t.Fatalf("family %d: group %d hidden though ten people stay outside every sum", kind, i)
			}
		}
	}
}

func randomFamily(rng *rand.Rand, n int64, count int) ([][]int64, map[int64]bool) {
	people := seq(0, n)
	var groups [][]int64
	for g := 0; g < count; g++ {
		var members []int64
		switch rng.Intn(3) {
		case 0:
			for _, id := range people {
				if rng.Intn(3) == 0 {
					members = append(members, id)
				}
			}
		case 1:
			start := rng.Int63n(n)
			end := start + rng.Int63n(n-start+1)
			members = seq(start, end)
		default:
			if len(groups) > 0 {
				parent := groups[rng.Intn(len(groups))]
				for _, id := range parent {
					if rng.Intn(2) == 0 {
						members = append(members, id)
					}
				}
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
	return groups, has
}

func initiallyShown(groups [][]int64, limit int64) []bool {
	shown := make([]bool, len(groups))
	for i, g := range groups {
		shown[i] = int64(len(g)) >= limit
	}
	return shown
}

func TestNoSumOfShownFiguresIsolatesFewPeople(t *testing.T) {
	rng := rand.New(rand.NewSource(20261220))
	unguardedLeaks := 0
	for run := 0; run < 600; run++ {
		n := int64(8 + rng.Intn(33))
		limit := int64(3 + rng.Intn(4))
		people := seq(0, n)
		groups, has := randomFamily(rng, n, 2+rng.Intn(6))
		for _, kind := range []Family{Counted, Split} {
			family := map[int64]bool(nil)
			if kind == Split {
				family = has
			}
			if kind == Counted && n < limit || kind == Split && !SplitShown(int64(len(has)), n, limit) {
				continue
			}
			unguarded := initiallyShown(groups, limit)
			if _, bad := leakingCombination(people, groups, unguarded, family, limit); bad {
				unguardedLeaks++
			}
			shown := initiallyShown(groups, limit)
			GuardAtoms(kind, people, groups, shown, family, limit)
			if combo, bad := leakingCombination(people, groups, shown, family, limit); bad {
				t.Fatalf("run %d, N=%d, family %d: shown %v, the combination %v isolates a few people", run, limit, kind, shown, combo)
			}
		}
	}
	if unguardedLeaks == 0 {
		t.Fatal("the checker found no leak in any unguarded family, so it proves nothing")
	}
}

func leakingCombination(people []int64, groups [][]int64, shown []bool, has map[int64]bool, limit int64) ([]int, bool) {
	var live []int
	for i, ok := range shown {
		if ok && len(groups[i]) > 0 {
			live = append(live, i)
		}
	}
	member := make([]map[int64]bool, len(groups))
	for _, i := range live {
		member[i] = map[int64]bool{}
		for _, id := range groups[i] {
			member[i][id] = true
		}
	}
	var chosen []int
	var leak []int
	var walk func(from int) bool
	walk = func(from int) bool {
		{
			for mask := 0; mask < 1<<len(chosen); mask++ {
				for whole := -1; whole <= 1; whole++ {
					coefficients := make([]int, len(chosen))
					for k := range chosen {
						coefficients[k] = 1
						if mask&(1<<k) != 0 {
							coefficients[k] = -1
						}
					}
					if isolatesFew(people, member, chosen, coefficients, whole, has, limit) {
						leak = append([]int(nil), chosen...)
						return true
					}
				}
			}
		}
		if len(chosen) == 4 {
			return false
		}
		for k := from; k < len(live); k++ {
			chosen = append(chosen, live[k])
			if walk(k + 1) {
				return true
			}
			chosen = chosen[:len(chosen)-1]
		}
		return false
	}
	if walk(0) {
		return leak, true
	}
	return nil, false
}

func isolatesFew(people []int64, member []map[int64]bool, chosen, coefficients []int, whole int, has map[int64]bool, limit int64) bool {
	value := 0
	var size, holders int64
	for _, id := range people {
		c := whole
		for k, g := range chosen {
			if member[g][id] {
				c += coefficients[k]
			}
		}
		if c == 0 {
			continue
		}
		if value == 0 {
			value = c
		}
		if c != value {
			return false
		}
		size++
		if has[id] {
			holders++
		}
	}
	if size == 0 {
		return false
	}
	if has == nil {
		return size < limit
	}
	return holders < limit || size-holders < limit
}

func TestTheGuardDoesNotDependOnTheOrderOfTheGroups(t *testing.T) {
	rng := rand.New(rand.NewSource(1681))
	compared := 0
	for run := 0; run < 2000; run++ {
		n := int64(10 + rng.Intn(30))
		limit := int64(3 + rng.Intn(3))
		people := seq(0, n)
		groups, has := randomFamily(rng, n, 3+rng.Intn(5))
		sizes := map[int]bool{}
		distinct := true
		for _, g := range groups {
			if sizes[len(g)] {
				distinct = false
			}
			sizes[len(g)] = true
		}
		if !distinct {
			continue
		}
		compared++
		for _, kind := range []Family{Counted, Split} {
			family := map[int64]bool(nil)
			if kind == Split {
				family = has
			}
			want := map[string]bool{}
			shown := initiallyShown(groups, limit)
			GuardAtoms(kind, people, groups, shown, family, limit)
			for i, g := range groups {
				want[fmt.Sprint(g)] = shown[i]
			}
			order := rng.Perm(len(groups))
			shuffled := make([][]int64, len(groups))
			for i, j := range order {
				shuffled[i] = groups[j]
			}
			shuffledPeople := append([]int64(nil), people...)
			rng.Shuffle(len(shuffledPeople), func(i, j int) { shuffledPeople[i], shuffledPeople[j] = shuffledPeople[j], shuffledPeople[i] })
			again := initiallyShown(shuffled, limit)
			GuardAtoms(kind, shuffledPeople, shuffled, again, family, limit)
			for i, g := range shuffled {
				if again[i] != want[fmt.Sprint(g)] {
					t.Fatalf("run %d, family %d: group %v is shown=%v in one order and %v in another", run, kind, g, want[fmt.Sprint(g)], again[i])
				}
			}
		}
	}
	if compared < 50 {
		t.Fatalf("only %d families had groups of distinct sizes", compared)
	}
}

func TestTwoHundredGroupsOverThreeThousandPeopleAreGuardedInWellUnderASecond(t *testing.T) {
	rng := rand.New(rand.NewSource(3000))
	people := seq(0, 3000)
	has := map[int64]bool{}
	for _, id := range people {
		if rng.Intn(2) == 0 {
			has[id] = true
		}
	}
	var groups [][]int64
	for g := 0; g < 200; g++ {
		start := rng.Int63n(2900)
		groups = append(groups, seq(start, start+5+rng.Int63n(300)))
	}
	for _, kind := range []Family{Counted, Split} {
		shown := flags(len(groups))
		started := time.Now()
		GuardAtoms(kind, people, groups, shown, has, 5)
		if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
			t.Fatalf("family %d took %v", kind, elapsed)
		}
	}
}
