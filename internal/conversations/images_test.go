package conversations

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/providers"
)

type imagesEnv struct {
	*filesEnv
	asked []int64
	bytes map[FileRef][]byte
}

func newImagesEnv(t *testing.T, images bool) (*imagesEnv, *client) {
	f, owner := newFilesEnv(t)
	f.runnable[0].Models[0].Images = images
	i := &imagesEnv{filesEnv: f, bytes: map[FileRef][]byte{}}
	f.svc.SetImageReader(func(_ context.Context, workspace, user int64, file FileRef) (ImageBytes, bool) {
		i.asked = append(i.asked, user)
		data, ok := i.bytes[FileRef{Space: file.Space, Path: file.Path}]
		return ImageBytes{MIME: "image/png", Data: data}, ok && workspace == f.ws && user == owner.id && file.Version == "file-version"
	})
	return i, owner
}

func (i *imagesEnv) png(path string, size int) FileRef {
	ref := i.file(path)
	i.bytes[ref] = bytes.Repeat([]byte{1}, size)
	return ref
}

func TestAnAttachedImageReachesAModelThatTakesImages(t *testing.T) {
	i, owner := newImagesEnv(t, true)
	current := owner.create(i.ws, nil)
	shot := i.png("attachments/d/shot.PNG", 10)
	note := i.file("attachments/d/notes.md")
	i.bytes[note] = []byte("# notes")

	if res := i.post(owner, current, "look", shot, note); res.code != http.StatusAccepted {
		t.Fatalf("the send = %d %s", res.code, res.body)
	}
	in := i.lastInput(current)
	if len(in.Images) != 1 || in.Images[0].MIME != "image/png" || len(in.Images[0].Data) != 10 {
		t.Fatalf("images = %+v, want only the picture", in.Images)
	}
	if len(i.asked) != 1 || i.asked[0] != owner.id {
		t.Fatalf("the reader was asked for %v, want one read as the owner", i.asked)
	}
	for _, want := range []string{"shot.PNG", "notes.md"} {
		if !bytes.Contains([]byte(in.Content), []byte(want)) {
			t.Fatalf("the text %q lost %s", in.Content, want)
		}
	}
}

func TestNoImageGoesToAModelThatTakesNone(t *testing.T) {
	i, owner := newImagesEnv(t, false)
	current := owner.create(i.ws, nil)
	shot := i.png("attachments/d/shot.png", 10)

	if res := i.post(owner, current, "look", shot); res.code != http.StatusAccepted {
		t.Fatalf("the send = %d %s", res.code, res.body)
	}
	in := i.lastInput(current)
	if len(in.Images) != 0 || len(i.asked) != 0 {
		t.Fatalf("images = %d, reads = %d, want none for a text-only model", len(in.Images), len(i.asked))
	}
	if !bytes.Contains([]byte(in.Content), []byte("attachments/d/shot.png (space_id 7)")) {
		t.Fatalf("the text listing is gone: %q", in.Content)
	}
}

func TestACLIEngineGetsNoImageBytes(t *testing.T) {
	i, owner := newImagesEnv(t, true)
	i.runnable = append(i.runnable, providers.Choice{Provider: "cli-claude", Models: []providers.ModelChoice{{ID: "opus", Images: true}}})
	current := owner.create(i.ws, nil)
	shot := i.png("attachments/d/shot.png", 10)
	p := Principal{Conversation: current.ID, Workspace: i.ws, User: owner.id}

	if i.svc.acceptsImages(context.Background(), p, agentrt.ModelRef{Provider: "cli-claude", ModelID: "opus"}) {
		t.Fatal("a CLI engine was offered image bytes: it reads them through read_doc")
	}
	if got := i.svc.attachedImages(context.Background(), p, agentrt.ModelRef{Provider: "cli-claude", ModelID: "opus"}, []FileRef{shot}); len(got) != 0 || len(i.asked) != 0 {
		t.Fatalf("images = %d, reads = %d", len(got), len(i.asked))
	}
	if !i.svc.acceptsImages(context.Background(), p, agentrt.ModelRef{Provider: "script", ModelID: "script-1"}) {
		t.Fatal("the model that takes images was refused")
	}
}

func TestImagesAreBoundedAndAnUnreadableOneIsSkipped(t *testing.T) {
	i, owner := newImagesEnv(t, true)
	current := owner.create(i.ws, nil)
	var files []FileRef
	for n := range MaxImages + 2 {
		files = append(files, i.png(fmt.Sprintf("attachments/d/%d.png", n), 1))
	}
	if res := i.post(owner, current, "many", files...); res.code != http.StatusAccepted {
		t.Fatalf("the send = %d %s", res.code, res.body)
	}
	if got := len(i.lastInput(current).Images); got != MaxImages {
		t.Fatalf("images = %d, want %d", got, MaxImages)
	}

	big := owner.create(i.ws, nil)
	first := i.png("attachments/e/a.png", MaxImageTotal-1)
	second := i.png("attachments/e/b.png", 2)
	gone := i.file("attachments/e/gone.png")
	if res := i.post(owner, big, "big", gone, first, second); res.code != http.StatusAccepted {
		t.Fatalf("the send = %d %s", res.code, res.body)
	}
	got := i.lastInput(big).Images
	if len(got) != 1 || len(got[0].Data) != MaxImageTotal-1 {
		t.Fatalf("images = %d, want the one that fits, the unreadable and the one over the total skipped", len(got))
	}
}
