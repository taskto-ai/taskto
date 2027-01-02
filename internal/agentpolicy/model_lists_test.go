package agentpolicy

import (
	"reflect"
	"testing"
)

func TestOnlyAListOfNamesRefusesAWorkspacesModel(t *testing.T) {
	strictest := Policy{AllowAll: AllowAllNever}
	v := reflect.ValueOf(&strictest).Elem()
	for i := range v.NumField() {
		if v.Field(i).Kind() == reflect.Bool {
			v.Field(i).SetBool(true)
		}
	}
	ask := func(p Policy, narrowing []string, source Source, model string) bool {
		t.Helper()
		d, err := p.admit(Request{Workspace: 1, Kind: KindModelUse, Model: model, Source: source}, narrowing)
		if err != nil {
			t.Fatal(err)
		}
		return d.Allowed
	}
	if !ask(strictest, nil, SourceWorkspace, "ws1-team/small") {
		t.Fatal("a switch refuses a workspace's model with no list: the free models could then replace it without being named")
	}
	if ask(strictest, nil, SourcePersonalCLI, "cli-opencode/default") {
		t.Fatal("the free models pass the switch for personal sign-ins")
	}
	names := []string{"gateway/large"}
	if ask(Policy{AllowedModels: names}, nil, SourcePersonalCLI, "cli-opencode/default") || ask(Policy{}, names, SourcePersonalCLI, "cli-opencode/default") {
		t.Fatal("the free models pass a list that doesn't name them")
	}
}
