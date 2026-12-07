package knowledge

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"taskto.ai/taskto/internal/access"
)

const MaxImageBytes = 5 << 20

type Image struct {
	Entry
	MIME string
	Data []byte
}

func ImageMIME(content []byte) string {
	switch {
	case bytes.HasPrefix(content, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(content, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case bytes.HasPrefix(content, []byte("GIF87a")), bytes.HasPrefix(content, []byte("GIF89a")):
		return "image/gif"
	case len(content) >= 12 && bytes.Equal(content[:4], []byte("RIFF")) && bytes.Equal(content[8:12], []byte("WEBP")):
		return "image/webp"
	}
	return ""
}

func (s *Store) ReadImage(ctx context.Context, sp access.Space, name, at string) (Image, error) {
	entry, f, err := s.Open(ctx, sp, name, at)
	if err != nil {
		return Image{}, err
	}
	defer f.Close()
	if entry.Size > MaxImageBytes {
		return Image{}, fmt.Errorf("%w: %s is %d bytes: only images up to %d MiB can be read", ErrInvalid, name, entry.Size, MaxImageBytes>>20)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxImageBytes+1))
	if err != nil {
		return Image{}, err
	}
	if len(data) > MaxImageBytes {
		return Image{}, fmt.Errorf("%w: %s is over %d MiB: only images up to that size can be read", ErrInvalid, name, MaxImageBytes>>20)
	}
	mime := ImageMIME(data)
	if mime == "" {
		return Image{}, fmt.Errorf("%w: %s isn't a PNG, JPEG, GIF or WebP image", ErrInvalid, name)
	}
	return Image{Entry: entry, MIME: mime, Data: data}, nil
}
