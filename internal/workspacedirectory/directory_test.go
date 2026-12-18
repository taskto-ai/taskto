package workspacedirectory

import (
	"reflect"
	"testing"
)

func fieldNames(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		out = append(out, t.Field(i).Tag.Get("json"))
	}
	return out
}

func TestTheReplyHasNoFieldBeyondTheFourFigures(t *testing.T) {
	if got, want := fieldNames(reflect.TypeFor[Entry]()), []string{"name", "created_at", "members", "shared_spaces"}; !reflect.DeepEqual(got, want) {
		t.Errorf("an entry has fields %v, want %v", got, want)
	}
	if got, want := fieldNames(reflect.TypeFor[Directory]()), []string{"workspaces"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the directory has fields %v, want %v", got, want)
	}
}
