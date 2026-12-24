package export

import (
	"archive/zip"
	"bytes"
	"io"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/knowledge"
)

func TestTheExportCarriesAWhiteboardDocumentAsItIs(t *testing.T) {
	for name, board := range map[string]string{
		"the first format": `{"version":1,"shapes":[{"id":"one","type":"sticky","color":"amber","text":"shop list"}]}`,
		"the scene": `{"type":"excalidraw","version":2,"source":"taskto","elements":[
{"id":"one","type":"text","x":0,"y":0,"width":9,"height":9,"index":"a0","text":"shop list"}
],"appState":{},"files":{}}`,
	} {
		t.Run(name, func(t *testing.T) { exportsTheBoardAsItIs(t, []byte(board)) })
	}
}

func exportsTheBoardAsItIs(t *testing.T, board []byte) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	sqlDB, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	var ws, who int64
	if err := sqlDB.QueryRow(`INSERT INTO workspaces (name) VALUES ('W') RETURNING id`).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.QueryRow(`INSERT INTO users (email, name, password_hash) VALUES ('who@example.com', 'Who', 'x') RETURNING id`).Scan(&who); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, ws, who); err != nil {
		t.Fatal(err)
	}
	spaces := access.New(sqlDB, nil)
	readable, err := spaces.Readable(ctx, who, ws)
	if err != nil {
		t.Fatal(err)
	}
	var sp *access.Space
	for i := range readable {
		if readable[i].Kind == access.Private && readable[i].Role == access.RoleOwner {
			sp = &readable[i]
			break
		}
	}
	if sp == nil {
		t.Fatal("the member's private space was not found")
	}
	kb := knowledge.New(dir, knowledge.Options{})
	if _, err := kb.Put(ctx, *sp, "plan.whiteboard.json", board, "", knowledge.Author{Name: "Who", Email: "who@example.com"}, "note"); err != nil {
		t.Fatal(err)
	}
	s := New(sqlDB, spaces, kb, boards.New(sqlDB, spaces), apps.New(sqlDB, spaces), nil, nil, Options{})
	ex, err := s.prepare(ctx, auth.User{ID: who, Name: "Who", Email: "who@example.com"},
		auth.Membership{WorkspaceID: ws, WorkspaceName: "W"})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := ex.write(ctx, &buf); err != nil {
		t.Fatal(err)
	}
	if got := ex.mf.Counts["documents"]; got != 1 {
		t.Fatalf("the manifest counts %d documents, want 1", got)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var found []byte
	for _, f := range zr.File {
		if f.Name != "documents/plan.whiteboard.json" {
			continue
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		found, err = io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	if found == nil {
		t.Fatalf("the export has no documents/plan.whiteboard.json: %v", entryNames(zr))
	}
	if !bytes.Equal(found, board) {
		t.Fatalf("the exported whiteboard is %q, want the document as it was committed", found)
	}
}

func entryNames(zr *zip.Reader) []string {
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	return names
}
