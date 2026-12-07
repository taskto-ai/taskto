package mcpserver

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/knowledge"
)

var pixelPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")

type imageReply struct {
	Result struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Data     []byte `json:"data"`
			MIMEType string `json:"mimeType"`
		} `json:"content"`
	} `json:"result"`
}

func (f *fixture) readImage(t *testing.T, h http.Handler, token string, space int64, path string) imageReply {
	t.Helper()
	rec := rpc(t, h, token, "tools/call", map[string]any{"name": "read_doc", "arguments": map[string]any{"space_id": space, "path": path}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var reply imageReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("reply %s: %v", rec.Body, err)
	}
	return reply
}

func TestReadDocImageIsMCPImageContent(t *testing.T) {
	f := newFixture(t)
	if _, err := f.kb.Put(t.Context(), access.Space{ID: f.spaceA, WorkspaceID: f.wsA, Access: access.Write}, "shots/pixel.png", pixelPNG, "", knowledge.Author{Name: "Alice", Email: "alice@example.com"}, ""); err != nil {
		t.Fatal(err)
	}

	for name, h := range map[string]http.Handler{
		"/mcp":     f.endpoint,
		"/cli-mcp": f.forTurns(false, f.callerA),
	} {
		token := tokenA
		if name == "/cli-mcp" {
			token = ""
		}
		reply := f.readImage(t, h, token, f.spaceA, "shots/pixel.png")
		if reply.Result.IsError || len(reply.Result.Content) != 2 {
			t.Fatalf("%s: %+v", name, reply)
		}
		if c := reply.Result.Content[0]; c.Type != "text" || c.Text == "" {
			t.Errorf("%s: first part = %+v", name, c)
		}
		if c := reply.Result.Content[1]; c.Type != "image" || c.MIMEType != "image/png" || !bytes.Equal(c.Data, pixelPNG) {
			t.Errorf("%s: second part = %+v", name, c)
		}
	}

	other := f.readImage(t, f.endpoint, tokenB, f.spaceA, "shots/pixel.png")
	if !other.Result.IsError {
		t.Fatalf("bob read alice's private image: %+v", other)
	}
	for _, c := range other.Result.Content {
		if c.Type == "image" {
			t.Fatalf("an image reached another person: %+v", c)
		}
	}
}
