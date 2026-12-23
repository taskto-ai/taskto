package conversations

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/auth"
)

func TestAnAssistantsFilesAreBoundedBeforeAnythingStarts(t *testing.T) {
	s := &Service{}
	s.SetFileCheck(func(context.Context, int64, int64, FileRef) string { return "v" })
	s.SetAssistantTurns(func(context.Context, AssistantTurn) (AssistantTurnTools, error) {
		return AssistantTurnTools{Names: []string{"read_doc"}}, nil
	})
	a := auth.AssistantClient{User: 1, Token: auth.Token{WorkspaceID: 1, Assistant: &auth.AssistantGrant{Files: true, TurnFiles: true, Attach: true}}}
	files := func(n, pad int) []AssistantFile {
		out := make([]AssistantFile, n)
		for i := range out {
			out[i] = AssistantFile{Space: 1, Path: fmt.Sprintf("%s%d%s", FilesFolder, i, strings.Repeat("a", pad)), Version: "v"}
		}
		return out
	}
	for name, tc := range map[string]struct {
		files []AssistantFile
		want  error
	}{
		"ten":            {files(MaxFiles, 1), nil},
		"eleven":         {files(MaxFiles+1, 1), ErrAssistantFiles},
		"names too long": {files(4, 950), ErrAssistantFiles},
	} {
		if _, err := s.assistantFiles(t.Context(), a, tc.files); !errors.Is(err, tc.want) {
			t.Fatalf("%s = %v, want %v", name, err, tc.want)
		}
	}
}
