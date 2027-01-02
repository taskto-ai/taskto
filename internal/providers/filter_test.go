package providers

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestTheFilterShapesTheModelsReplyAndItsDefault(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com", "member")
	e.modelsFeed(gatewayWithModels, claudeChoice)
	e.api.SetReadiness(cliNeedingSetup(ReasonCLINotConnected))
	var asked [][2]int64
	e.api.SetFilter(func(_ context.Context, workspace, user int64, choices []Choice) ([]Choice, error) {
		asked = append(asked, [2]int64{workspace, user})
		out := []Choice{}
		for _, c := range choices {
			if c.Provider != "gateway" {
				out = append(out, c)
			}
		}
		return out, nil
	})

	rec := member.do(http.MethodGet, wsPath(ws, "models"), nil)
	expect(t, rec, http.StatusOK)
	list := decode[ModelsReply](t, rec)
	for _, c := range list.Providers {
		if c.Provider == "gateway" {
			t.Fatalf("a filtered provider was listed: %+v", list.Providers)
		}
	}
	if !list.PolicyLeavesNone {
		t.Fatal("the reply doesn't say that the policy left no model to run")
	}
	if list.Default != nil {
		t.Fatalf("default = %+v, want none: the only ready model was filtered", list.Default)
	}
	if len(asked) != 1 || asked[0][0] != ws {
		t.Fatalf("filter asked %v", asked)
	}
	me := decode[struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}](t, member.do(http.MethodGet, "/api/me", nil))
	if me.User.ID == 0 || asked[0][1] != me.User.ID {
		t.Fatalf("filter asked for user %d, want the caller %d", asked[0][1], me.User.ID)
	}
}

func TestAFilterThatFailsAnswersServerErrorAndNeverTheFullList(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	e.modelsFeed(gatewayWithModels, claudeChoice)
	e.api.SetFilter(func(context.Context, int64, int64, []Choice) ([]Choice, error) {
		return nil, errors.New("policy unreadable")
	})
	rec := owner.do(http.MethodGet, wsPath(ws, "models"), nil)
	expect(t, rec, http.StatusInternalServerError)
	if body := rec.Body.String(); len(body) > 0 && (strings.Contains(body, "gateway") || strings.Contains(body, "m1")) {
		t.Fatalf("the reply leaked the list: %s", body)
	}
	if reach, err := e.api.Reach(t.Context(), ws, 1); err == nil || reach != ReachNone {
		t.Fatalf("Reach = %v, %v", reach, err)
	}
}

func TestTheModelsReplyBlamesThePolicyOnlyWhenItLeftNoModel(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	e.modelsFeed(gatewayWithModels, claudeChoice)
	e.api.SetReadiness(cliNeedingSetup(ReasonCLINotConnected))
	blames := func(keep func(Choice) bool) bool {
		e.api.SetFilter(func(_ context.Context, _, _ int64, choices []Choice) ([]Choice, error) {
			return slices.DeleteFunc(slices.Clone(choices), func(c Choice) bool { return !keep(c) }), nil
		})
		return decode[ModelsReply](t, owner.do(http.MethodGet, wsPath(ws, "models"), nil)).PolicyLeavesNone
	}
	if blames(func(Choice) bool { return true }) {
		t.Fatal("a policy that refuses nothing is blamed")
	}
	if blames(func(c Choice) bool { return c.Provider == "gateway" }) {
		t.Fatal("a policy that leaves a ready model is blamed")
	}
	if !blames(func(c Choice) bool { return c.Provider != "gateway" }) {
		t.Fatal("a policy that leaves no ready model is not named")
	}
}
