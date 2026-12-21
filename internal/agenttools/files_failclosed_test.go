package agenttools

import (
	"context"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/integrations"
)

type refusingFiles struct {
	fileToolsProbe
	err *apierr.Error
}

func (p *refusingFiles) SearchFiles(context.Context, int64, int64, int64, string, string) (integrations.FileList, error) {
	return integrations.FileList{Items: []integrations.FileItem{{ID: "stale", Name: "stale-result-name"}}}, p.err
}

func (p *refusingFiles) ReadFile(context.Context, int64, int64, int64, string) (string, error) {
	return "stale-file-text", p.err
}

func TestAFileToolPassesTheSourcesRefusalOnAndNothingElse(t *testing.T) {
	for _, refusal := range []*apierr.Error{
		apierr.New(http.StatusNotFound, apierr.CodeFilesItemNotFound, "file not found"),
		apierr.New(http.StatusConflict, apierr.CodeIntegrationConnectionExpired, "connect the account again"),
		apierr.New(http.StatusNotFound, apierr.CodeFilesNotConnected, "files connection not found"),
		apierr.New(http.StatusBadGateway, apierr.CodeIntegrationProviderRefused, "file request refused"),
	} {
		t.Run(string(refusal.Code), func(t *testing.T) {
			w := newWorld(t)
			w.tools.o.FileService = &refusingFiles{err: refusal}
			for name, args := range map[string]map[string]any{
				"read_file":    {"ref": "drive:7:abc"},
				"search_files": {"integration": 7, "query": "plan"},
			} {
				code, out := w.call(w.aliceConv, name, args)
				if code != refusal.Status || out["code"] != string(refusal.Code) {
					t.Errorf("%s = %d %v, want %d %s", name, code, out, refusal.Status, refusal.Code)
				}
				for _, key := range []string{"content", "items", "next", "next_offset"} {
					if _, ok := out[key]; ok {
						t.Errorf("%s answered %s beside its refusal: %v", name, key, out)
					}
				}
			}
			if w.ownerOnlyContent(w.aliceConv) {
				t.Fatal("a refused read marked the conversation as holding a file's text")
			}
		})
	}
}
