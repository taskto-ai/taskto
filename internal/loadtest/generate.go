package loadtest

import (
	"fmt"
	"math/rand/v2"
	"strings"
)

type Plan struct {
	Users  []string
	Spaces []SpacePlan
}

type SpacePlan struct {
	Name    string
	Members []Member
	Docs    []DocPlan
	Boards  []BoardPlan
}

type Member struct {
	User int
	Role string
}

type DocPlan struct {
	Path string
	Size int
	Seed uint64
}

type BoardPlan struct {
	Name  string
	Cards []string
}

var words = strings.Fields("orchard plan budget review launch ledger harvest roadmap invoice meeting notes draft " +
	"summary quarter policy onboarding research design archive schedule project customer release backlog " +
	"report minutes vendor contract travel roster inventory forecast checklist retro handover")

func Generate(p Profile, seed uint64) Plan {
	r := rand.New(rand.NewPCG(seed, 0x6c6f6164))
	plan := Plan{Users: make([]string, p.Users)}
	for i := range plan.Users {
		plan.Users[i] = fmt.Sprintf("Load User %d", i+1)
	}
	members := min(p.MembersPerSpace, p.Users)
	for s := 0; s < p.Spaces; s++ {
		space := SpacePlan{Name: fmt.Sprintf("Load Space %d", s+1)}
		for k := 0; k < members; k++ {
			role := "editor"
			if members >= 3 && (s*7+k)%members == members-1 {
				role = "viewer"
			}
			space.Members = append(space.Members, Member{User: (s*members + k) % p.Users, Role: role})
		}
		for d := 0; d < p.DocsPerSpace; d++ {
			space.Docs = append(space.Docs, DocPlan{
				Path: fmt.Sprintf("folder-%d/doc-%d.md", r.IntN(8), d),
				Size: SampleSize(r),
				Seed: r.Uint64(),
			})
		}
		for b := 0; b < p.BoardsPerSpace; b++ {
			board := BoardPlan{Name: fmt.Sprintf("Load Board %d", b+1)}
			for c := 0; c < p.CardsPerBoard; c++ {
				board.Cards = append(board.Cards, Sentence(r, 4))
			}
			space.Boards = append(space.Boards, board)
		}
		plan.Spaces = append(plan.Spaces, space)
	}
	ensureEveryUserEdits(plan)
	return plan
}

func ensureEveryUserEdits(plan Plan) {
	edits := make([]bool, len(plan.Users))
	for _, space := range plan.Spaces {
		for _, m := range space.Members {
			edits[m.User] = edits[m.User] || m.Role == "editor"
		}
	}
	for _, space := range plan.Spaces {
		for i, m := range space.Members {
			if !edits[m.User] {
				space.Members[i].Role = "editor"
				edits[m.User] = true
			}
		}
	}
}

func SampleSize(r *rand.Rand) int {
	switch n := r.IntN(100); {
	case n < 60:
		return 512 + r.IntN(1536)
	case n < 90:
		return 2048 + r.IntN(6144)
	case n < 99:
		return 8192 + r.IntN(57344)
	default:
		return 65536 + r.IntN(458752)
	}
}

func Sentence(r *rand.Rand, n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = words[r.IntN(len(words))]
	}
	return strings.Join(parts, " ")
}

func (d DocPlan) Body() string {
	return Text(rand.New(rand.NewPCG(d.Seed, 1)), d.Size)
}

func Text(r *rand.Rand, size int) string {
	var b strings.Builder
	b.Grow(size + 32)
	b.WriteString("# " + Sentence(r, 3) + "\n\n")
	for b.Len() < size {
		b.WriteString(Sentence(r, 12))
		b.WriteString(".\n")
	}
	return b.String()[:size]
}
