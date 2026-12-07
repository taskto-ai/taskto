package agenttools

import (
	"context"
	"encoding/json"
	"path"
	"strings"

	"taskto.ai/taskto/internal/access"
)

const ImageReplyType = "application/vnd.taskto.image+json"

type Image struct {
	MIME string
	Data []byte
	Meta json.RawMessage
}

type Content struct {
	JSON  json.RawMessage
	Image *Image
}

type ImageReply struct {
	Meta  json.RawMessage `json:"meta"`
	Image struct {
		MIME string `json:"mime"`
		Data []byte `json:"data"`
	} `json:"image"`
}

func (c Content) Reply() ImageReply {
	var r ImageReply
	r.Meta = c.JSON
	r.Image.MIME = c.Image.MIME
	r.Image.Data = c.Image.Data
	return r
}

func imageName(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

func (s *Service) readImage(ctx context.Context, sp access.Space, name, at string) (any, error) {
	img, err := s.o.Knowledge.ReadImage(ctx, sp, name, at)
	if err != nil {
		return nil, err
	}
	reply := map[string]any{"path": img.Path, "version": img.Version, "size": img.Size, "mime": img.MIME}
	if at != "" {
		reply["at"] = at
	}
	meta, err := encode(reply)
	if err != nil {
		return nil, err
	}
	return &Image{MIME: img.MIME, Data: img.Data, Meta: meta}, nil
}
