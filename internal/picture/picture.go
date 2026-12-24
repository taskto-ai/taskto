package picture

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"net/http"

	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
)

const orientationTag = 0x0112

var ErrNotPicture = errors.New("not a picture of a kind and size that is accepted")

var MaxPixels = map[string]int{"jpeg": 50_000_000, "webp": 50_000_000, "png": 24_000_000, "gif": 24_000_000}

const MaxScans = 32

type Info struct {
	Format        string
	ContentType   string
	Width, Height int
}

func Extension(contentType string) string {
	return map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/gif": "gif", "image/webp": "webp"}[contentType]
}

type SizeError struct{ Width, Height int }

func (e *SizeError) Error() string { return "the picture has too many pixels" }

func (e *SizeError) Is(target error) bool { return target == ErrNotPicture }

func Inspect(data []byte) (Info, error) {
	contentType := http.DetectContentType(data[:min(len(data), 512)])
	format := map[string]string{"image/jpeg": "jpeg", "image/png": "png", "image/gif": "gif", "image/webp": "webp"}[contentType]
	info := Info{Format: format, ContentType: contentType}
	if format == "" {
		return Info{}, ErrNotPicture
	}
	if format == "webp" {
		parsed, err := readWebP(data)
		if err != nil {
			return Info{}, err
		}
		info.Width, info.Height = parsed.width, parsed.height
	} else {
		cfg, seen, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || seen != format {
			return Info{}, ErrNotPicture
		}
		info.Width, info.Height = cfg.Width, cfg.Height
	}
	if info.Width < 1 || info.Height < 1 {
		return Info{}, ErrNotPicture
	}
	if info.Width > MaxPixels[format]/info.Height {
		return info, &SizeError{info.Width, info.Height}
	}
	if Orientation(data, format) >= 5 {
		info.Width, info.Height = info.Height, info.Width
	}
	return info, nil
}

func Orientation(data []byte, format string) int {
	switch format {
	case "jpeg":
		return orientationOfJPEG(data)
	case "png":
		return orientationOfPNG(data)
	case "webp":
		if parsed, err := readWebP(data); err == nil {
			return parsed.orientation
		}
	}
	return 1
}

func orientationOfJPEG(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	i := 2
	for n := 0; n < 32 && i+4 <= len(data); n++ {
		if data[i] != 0xff {
			return 1
		}
		marker := data[i+1]
		if marker == 0xda || marker == 0xd9 {
			return 1
		}
		size := int(binary.BigEndian.Uint16(data[i+2:]))
		if size < 2 || i+2+size > len(data) {
			return 1
		}
		if marker == 0xe1 {
			if exif, ok := bytes.CutPrefix(data[i+4:i+2+size], []byte("Exif\x00\x00")); ok {
				if o := tiffOrientation(exif); o != 0 {
					return o
				}
			}
		}
		i += 2 + size
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 0
	}
	var order binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	ifd := int(order.Uint32(t[4:]))
	if ifd < 8 || ifd+2 > len(t) {
		return 0
	}
	count := int(order.Uint16(t[ifd:]))
	for e := range min(count, 64) {
		at := ifd + 2 + e*12
		if at+12 > len(t) {
			return 0
		}
		if order.Uint16(t[at:]) == orientationTag && order.Uint16(t[at+2:]) == 3 {
			if o := int(order.Uint16(t[at+8:])); o >= 1 && o <= 8 {
				return o
			}
			return 0
		}
	}
	return 0
}
