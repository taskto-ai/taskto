package picture

import (
	"bytes"
	"encoding/binary"
)

const (
	webpAnimated = 0x02
	webpEXIF     = 0x08
	webpAlpha    = 0x10
	webpICC      = 0x20
	frameHeader  = 16
	maxChunks    = 1 << 16
)

type webp struct {
	width, height int
	orientation   int
	flags         byte
	extended      bool
	kept          []chunk
}

type chunk struct {
	kind string
	body []byte
}

func appendChunk(out []byte, c chunk) []byte {
	out = append(out, c.kind...)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(c.body)&0x7fffffff))
	out = append(out, c.body...)
	if len(c.body)%2 == 1 {
		out = append(out, 0)
	}
	return out
}

func chunksOf(data []byte) ([]chunk, error) {
	var out []chunk
	for len(data) > 0 {
		if len(data) < 8 || len(out) == maxChunks {
			return nil, ErrNotPicture
		}
		size := binary.LittleEndian.Uint32(data[4:])
		if int64(size) > int64(len(data)-8) {
			return nil, ErrNotPicture
		}
		body := data[8 : 8+int(size)]
		out = append(out, chunk{string(data[:4]), body})
		data = data[min(len(data), 8+int(size)+int(size)%2):]
	}
	return out, nil
}

func uint24(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 }

func readWebP(data []byte) (webp, error) {
	if len(data) < 20 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return webp{}, ErrNotPicture
	}
	size := binary.LittleEndian.Uint32(data[4:])
	if size < 12 || uint64(size)+8 > uint64(len(data)) {
		return webp{}, ErrNotPicture
	}
	chunks, err := chunksOf(data[12 : 8+int(size)])
	if err != nil || len(chunks) == 0 {
		return webp{}, ErrNotPicture
	}
	w := webp{orientation: 1}
	if chunks[0].kind != "VP8X" {
		w.width, w.height, err = bitstreamSize(chunks[0])
		w.kept = chunks[:1]
		return w, err
	}
	head := chunks[0].body
	if len(head) != 10 {
		return webp{}, ErrNotPicture
	}
	w.extended, w.flags = true, head[0]
	w.width, w.height = uint24(head[4:])+1, uint24(head[7:])+1
	return w, w.readExtended(chunks[1:])
}

func (w *webp) readExtended(chunks []chunk) error {
	animated, pictures := w.flags&webpAnimated != 0, 0
	seen := map[string]bool{}
	for _, c := range chunks {
		again := seen[c.kind]
		seen[c.kind] = true
		switch c.kind {
		case "ICCP":
			if again {
				return ErrNotPicture
			}
		case "ANIM":
			if again || !animated || len(c.body) != 6 {
				return ErrNotPicture
			}
		case "ANMF":
			frame, err := w.frame(c.body)
			if err != nil || !animated {
				return ErrNotPicture
			}
			c.body = frame
			pictures++
		case "ALPH":
			if again || animated {
				return ErrNotPicture
			}
		case "VP8 ", "VP8L":
			width, height, err := bitstreamSize(c)
			if err != nil || animated || width != w.width || height != w.height {
				return ErrNotPicture
			}
			pictures++
		case "EXIF":
			tiff, _ := bytes.CutPrefix(c.body, []byte("Exif\x00\x00"))
			w.orientation = max(1, tiffOrientation(tiff))
			continue
		default:
			continue
		}
		w.kept = append(w.kept, c)
	}
	if pictures == 0 || (!animated && pictures > 1) {
		return ErrNotPicture
	}
	return nil
}

func (w *webp) frame(body []byte) ([]byte, error) {
	if len(body) < frameHeader {
		return nil, ErrNotPicture
	}
	x, y := 2*uint24(body), 2*uint24(body[3:])
	width, height := uint24(body[6:])+1, uint24(body[9:])+1
	if x+width > w.width || y+height > w.height {
		return nil, ErrNotPicture
	}
	parts, err := chunksOf(body[frameHeader:])
	if err != nil {
		return nil, err
	}
	out, pictures, alphas := bytes.Clone(body[:frameHeader]), 0, 0
	for _, p := range parts {
		switch p.kind {
		case "ALPH":
			if alphas++; alphas > 1 {
				return nil, ErrNotPicture
			}
		case "VP8 ", "VP8L":
			pw, ph, err := bitstreamSize(p)
			if err != nil || pw != width || ph != height {
				return nil, ErrNotPicture
			}
			pictures++
		default:
			continue
		}
		out = appendChunk(out, p)
	}
	if pictures != 1 {
		return nil, ErrNotPicture
	}
	return out, nil
}

func bitstreamSize(c chunk) (width, height int, err error) {
	b := c.body
	switch c.kind {
	case "VP8 ":
		if len(b) < 10 || b[0]&1 != 0 || !bytes.Equal(b[3:6], []byte{0x9d, 0x01, 0x2a}) {
			return 0, 0, ErrNotPicture
		}
		return int(binary.LittleEndian.Uint16(b[6:]) & 0x3fff), int(binary.LittleEndian.Uint16(b[8:]) & 0x3fff), nil
	case "VP8L":
		if len(b) < 5 || b[0] != 0x2f {
			return 0, 0, ErrNotPicture
		}
		bits := binary.LittleEndian.Uint32(b[1:])
		if bits>>29 != 0 {
			return 0, 0, ErrNotPicture
		}
		return int(bits&0x3fff) + 1, int(bits>>14&0x3fff) + 1, nil
	}
	return 0, 0, ErrNotPicture
}

func stripWebP(data []byte) ([]byte, error) {
	w, err := readWebP(data)
	if err != nil {
		return nil, err
	}
	out := append(make([]byte, 0, len(data)), "RIFF\x00\x00\x00\x00WEBP"...)
	if w.extended {
		flags := w.flags & (webpICC | webpAlpha | webpAnimated)
		if w.orientation != 1 {
			flags |= webpEXIF
		}
		head := []byte{flags, 0, 0, 0}
		for _, side := range []int{w.width - 1, w.height - 1} {
			head = append(head, byte(side&0xff), byte(side>>8&0xff), byte(side>>16&0xff))
		}
		out = appendChunk(out, chunk{"VP8X", head})
	}
	for _, c := range w.kept {
		out = appendChunk(out, c)
	}
	if w.orientation != 1 {
		out = appendChunk(out, chunk{"EXIF", orientationTIFF(w.orientation)})
	}
	binary.LittleEndian.PutUint32(out[4:], uint32((len(out)-8)&0x7fffffff))
	return out, nil
}
