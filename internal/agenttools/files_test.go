package agenttools

import (
	"context"
	"encoding/json"
	"testing"

	"taskto.ai/taskto/internal/integrations"
)

type fileToolsProbe struct{ workspace, integration, user int64 }

func (p *fileToolsProbe) FileSources(_ context.Context, workspace, user int64) ([]integrations.FileSource, error) {
	p.workspace, p.user = workspace, user
	return []integrations.FileSource{{ID: 7}}, nil
}
func (p *fileToolsProbe) SearchFiles(_ context.Context, workspace, integration, user int64, _, _ string) (integrations.FileList, error) {
	p.workspace, p.integration, p.user = workspace, integration, user
	return integrations.FileList{}, nil
}
func (p *fileToolsProbe) ReadFile(_ context.Context, workspace, integration, user int64, _ string) (string, error) {
	p.workspace, p.integration, p.user = workspace, integration, user
	return "hello", nil
}
func TestFileToolsUseCaller(t *testing.T) {
	p := &fileToolsProbe{}
	s := New(Options{FileService: p})
	c := Caller{Workspace: 12, User: 34}
	for _, tc := range []struct{ name, args string }{{"list_file_sources", `{}`}, {"search_files", `{"query":"hello"}`}, {"read_file", `{"ref":"drive:7:abc"}`}} {
		if _, err := s.Call(context.Background(), c, tc.name, json.RawMessage(tc.args)); err != nil {
			t.Fatal(err)
		}
		if p.workspace != 12 || p.user != 34 {
			t.Fatalf("%s used wrong caller: %+v", tc.name, p)
		}
		if tc.name != "list_file_sources" && p.integration != 7 {
			t.Fatalf("%s used wrong integration", tc.name)
		}
	}
}
