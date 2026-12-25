package whiteboard

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/whiteboard/scene"
)

func (s *Service) WriteDocument(ctx context.Context, w io.Writer, sp access.Space, path string, content []byte) error {
	var ids []string
	state, err := scene.Parse(content)
	if err == nil {
		ids = state.Images()
	}
	if len(ids) == 0 {
		_, err := w.Write(content)
		return err
	}
	if err := s.settleImages(ctx, sp, path, ids); err != nil {
		return err
	}
	encoded, err := scene.Encode(state)
	if err != nil {
		return err
	}
	head, whole := bytes.CutSuffix(encoded, []byte("{}}\n"))
	if !whole {
		return errors.New("whiteboard: an encoded board doesn't end with its files")
	}
	out := bufio.NewWriterSize(w, 64<<10)
	_, _ = out.Write(head)
	_ = out.WriteByte('{')
	comma := ""
	for _, id := range ids {
		written, err := s.writeImageFile(ctx, out, sp, path, id, comma)
		if err != nil {
			return err
		}
		if written {
			comma = ","
		}
	}
	_, _ = out.WriteString("}}\n")
	return out.Flush()
}

func (s *Service) writeImageFile(ctx context.Context, out *bufio.Writer, sp access.Space, path, id, comma string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	f, err := s.openImage(ctx, sp, path, id)
	if refusal := (*apierr.Error)(nil); errors.As(err, &refusal) && refusal.Code == apierr.CodeWhiteboardImageMissing {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	fmt.Fprintf(out, "%s\n%q:{\"mimeType\":%q,\"id\":%q,\"dataURL\":\"data:%s;base64,", comma, id, f.ContentType, id, f.ContentType)
	enc := base64.NewEncoder(base64.StdEncoding, out)
	if _, err := io.Copy(enc, f); err != nil {
		return false, err
	}
	if err := enc.Close(); err != nil {
		return false, err
	}
	_, err = fmt.Fprintf(out, "\",\"created\":%d}", f.Created.UnixMilli())
	return true, err
}
