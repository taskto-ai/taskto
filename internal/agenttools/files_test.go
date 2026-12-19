package agenttools

import (
	"context"
	"encoding/json"
	"strings"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"testing"

	"taskto.ai/taskto/internal/integrations"
)

type fileToolsProbe struct {
	workspace, integration, user int64
	readID                       string
}

func (p *fileToolsProbe) FileSources(_ context.Context, workspace, user int64) ([]integrations.FileSource, error) {
	p.workspace, p.user = workspace, user
	return []integrations.FileSource{{ID: 7}}, nil
}

type scopedFileToolsProbe struct {
	fileToolsProbe
	query, scope, page string
}

func (p *scopedFileToolsProbe) SearchFilesScope(_ context.Context, workspace, integration, user int64, query, scope, page string) (integrations.FileList, error) {
	p.workspace, p.integration, p.user = workspace, integration, user
	p.query, p.scope, p.page = query, scope, page
	return integrations.FileList{Items: []integrations.FileItem{{ID: "item:ZDE:aXRlbQ"}}, Next: page}, nil
}

func TestSearchFilesScope(t *testing.T) {
	p := &scopedFileToolsProbe{}
	s := New(Options{FileService: p, Policy: policytest.Allowing{}})
	page := strings.Repeat("x", 2092)
	args, err := json.Marshal(map[string]any{"integration": 8, "query": "words", "scope": "drive:ZDE", "page": page})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Call(context.Background(), Caller{Workspace: 12, User: 34}, "search_files", args)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Next  string
		Items []struct{ Ref string }
	}
	if err := json.Unmarshal(got, &result); err != nil {
		t.Fatal(err)
	}
	if p.workspace != 12 || p.integration != 8 || p.user != 34 || p.query != "words" || p.scope != "drive:ZDE" || p.page != page || result.Next != page {
		t.Fatalf("scoped request or response lost: probe=%+v result=%s", p, got)
	}
	if len(result.Items) != 1 || result.Items[0].Ref != "drive:8:item:ZDE:aXRlbQ" {
		t.Fatalf("scoped search references: %+v", result.Items)
	}
	readArgs, err := json.Marshal(map[string]string{"ref": result.Items[0].Ref})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Call(t.Context(), Caller{Workspace: 12, User: 34}, "read_file", readArgs); err != nil {
		t.Fatalf("read file from scoped search: %v", err)
	}
	if p.readID != "item:ZDE:aXRlbQ" || p.workspace != 12 || p.integration != 8 || p.user != 34 {
		t.Fatalf("scoped search reference was not passed intact: %+v", p)
	}
	legacy := New(Options{FileService: &fileToolsProbe{}, Policy: policytest.Allowing{}})
	if _, err := legacy.Call(context.Background(), Caller{Workspace: 12, User: 34}, "search_files", args); err == nil {
		t.Fatal("scope accepted by a service without scoped search")
	}
}
func (p *fileToolsProbe) SearchFiles(_ context.Context, workspace, integration, user int64, _, _ string) (integrations.FileList, error) {
	p.workspace, p.integration, p.user = workspace, integration, user
	return integrations.FileList{Items: []integrations.FileItem{{ID: "abc", Name: "Report"}}, Next: "next-page"}, nil
}
func (p *fileToolsProbe) ReadFile(_ context.Context, workspace, integration, user int64, id string) (string, error) {
	p.workspace, p.integration, p.user = workspace, integration, user
	p.readID = id
	return "hello", nil
}
func TestFileToolsUseCaller(t *testing.T) {
	p := &fileToolsProbe{}
	s := New(Options{FileService: p, Policy: policytest.Allowing{}})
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

func TestSearchFilesReturnsReferences(t *testing.T) {
	s := New(Options{FileService: &fileToolsProbe{}, Policy: policytest.Allowing{}})
	c := Caller{Workspace: 12, User: 34}
	for _, tc := range []struct {
		args string
		ref  string
	}{
		{`{"query":"hello"}`, "drive:7:abc"},
		{`{"integration":8,"query":"hello"}`, "drive:8:abc"},
	} {
		got, err := s.Call(context.Background(), c, "search_files", json.RawMessage(tc.args))
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Items []struct{ ID, Name, Ref string }
			Next  string
		}
		if err := json.Unmarshal(got, &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != 1 || result.Items[0].ID != "abc" || result.Items[0].Name != "Report" ||
			result.Items[0].Ref != tc.ref || result.Next != "next-page" {
			t.Fatalf("search result = %s, want file abc with ref %s and next-page", got, tc.ref)
		}
	}
}
