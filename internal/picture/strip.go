package picture

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"slices"
)

const (
	jfifHeader  = 14
	adobeHeader = 12
)

func Strip(data []byte, format string) ([]byte, error) {
	switch format {
	case "jpeg":
		return stripJPEG(data)
	case "png":
		return stripPNG(data)
	case "gif":
		return stripGIF(data)
	case "webp":
		return stripWebP(data)
	}
	return nil, ErrNotPicture
}

func stripJPEG(data []byte) ([]byte, error) {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return nil, ErrNotPicture
	}
	orientation := orientationOfJPEG(data)
	out := make([]byte, 0, len(data))
	out = append(out, data[:2]...)
	inserted := orientation == 1
	insert := func() {
		if !inserted {
			out = appendOrientation(out, orientation)
			inserted = true
		}
	}
	i := 2
	for {
		if i >= len(data) || data[i] != 0xff {
			return nil, ErrNotPicture
		}
		for i+1 < len(data) && data[i+1] == 0xff {
			i++
		}
		if i+1 >= len(data) {
			return nil, ErrNotPicture
		}
		marker := data[i+1]
		switch {
		case marker == 0xda:
			insert()
			return copyScans(out, data, i)
		case marker == 0x00 || marker == 0xd8 || marker == 0xd9 || (marker >= 0xd0 && marker <= 0xd7) || marker == 0x01:
			return nil, ErrNotPicture
		}
		if i+4 > len(data) {
			return nil, ErrNotPicture
		}
		size := int(binary.BigEndian.Uint16(data[i+2:]))
		if size < 2 || i+2+size > len(data) {
			return nil, ErrNotPicture
		}
		seg := keptJPEGSegment(marker, data[i:i+2+size])
		i += 2 + size
		if marker != 0xe0 && seg != nil {
			insert()
		}
		out = append(out, seg...)
	}
}

func copyScans(out, data []byte, i int) ([]byte, error) {
	for scans := 0; ; {
		if i+4 > len(data) {
			return nil, ErrNotPicture
		}
		marker := data[i+1]
		size := int(binary.BigEndian.Uint16(data[i+2:]))
		if size < 2 || i+2+size > len(data) {
			return nil, ErrNotPicture
		}
		out = append(out, keptJPEGSegment(marker, data[i:i+2+size])...)
		i += 2 + size
		if marker == 0xda {
			if scans++; scans > MaxScans {
				return nil, ErrNotPicture
			}
			start := i
			for {
				if i+1 >= len(data) {
					return nil, ErrNotPicture
				}
				if data[i] == 0xff && data[i+1] != 0x00 && data[i+1] != 0xff && (data[i+1] < 0xd0 || data[i+1] > 0xd7) {
					break
				}
				i++
			}
			out = append(out, data[start:i]...)
		}
		for i+1 < len(data) && data[i] == 0xff && data[i+1] == 0xff {
			i++
		}
		if i+1 >= len(data) || data[i] != 0xff {
			return nil, ErrNotPicture
		}
		switch m := data[i+1]; {
		case m == 0xd9:
			return append(out, 0xff, 0xd9), nil
		case m == 0x00 || m == 0x01 || m == 0xd8 || (m >= 0xd0 && m <= 0xd7):
			return nil, ErrNotPicture
		}
	}
}

func keptJPEGSegment(marker byte, whole []byte) []byte {
	body := whole[4:]
	switch {
	case marker >= 0xc0 && marker <= 0xcf, marker == 0xda, marker == 0xdb, marker == 0xdd:
		return whole
	case marker == 0xe0 && len(body) >= jfifHeader && string(body[:5]) == "JFIF\x00":
		return appendJPEGSegment(nil, marker, append(bytes.Clone(body[:jfifHeader-2]), 0, 0))
	case marker == 0xe2 && bytes.HasPrefix(body, []byte("ICC_PROFILE\x00")):
		return whole
	case marker == 0xee && len(body) >= adobeHeader && string(body[:5]) == "Adobe":
		return appendJPEGSegment(nil, marker, body[:adobeHeader])
	}
	return nil
}

func appendJPEGSegment(out []byte, marker byte, body []byte) []byte {
	out = append(out, 0xff, marker)
	out = binary.BigEndian.AppendUint16(out, uint16((len(body)+2)&0xffff))
	return append(out, body...)
}

func appendOrientation(out []byte, orientation int) []byte {
	exif := append([]byte("Exif\x00\x00"), orientationTIFF(orientation)...)
	out = append(out, 0xff, 0xe1)
	out = binary.BigEndian.AppendUint16(out, uint16((len(exif)+2)&0xffff))
	return append(out, exif...)
}

func orientationTIFF(orientation int) []byte {
	out := []byte("MM\x00\x2a")
	out = binary.BigEndian.AppendUint32(out, 8)
	out = binary.BigEndian.AppendUint16(out, 1)
	out = binary.BigEndian.AppendUint16(out, orientationTag)
	out = binary.BigEndian.AppendUint16(out, 3)
	out = binary.BigEndian.AppendUint32(out, 1)
	out = binary.BigEndian.AppendUint16(out, uint16(orientation&0xf))
	out = binary.BigEndian.AppendUint16(out, 0)
	return binary.BigEndian.AppendUint32(out, 0)
}

const pngSignature = "\x89PNG\r\n\x1a\n"

var pngKept = map[string]struct{ least, most int }{
	"IHDR": {13, 13}, "PLTE": {3, 768}, "IDAT": {0, 1<<31 - 1},
	"tRNS": {1, 256}, "cHRM": {32, 32}, "gAMA": {4, 4}, "iCCP": {1, 1<<31 - 1}, "sBIT": {1, 4}, "sRGB": {1, 1},
	"cICP": {4, 4}, "mDCV": {24, 24}, "cLLI": {8, 8}, "bKGD": {1, 6}, "pHYs": {9, 9},
	"acTL": {8, 8}, "fcTL": {26, 26}, "fdAT": {4, 1<<31 - 1},
}

var pngRepeats = []string{"IDAT", "fcTL", "fdAT"}

func eachPNGChunk(data []byte, visit func(kind string, whole []byte)) error {
	if !bytes.HasPrefix(data, []byte(pngSignature)) {
		return ErrNotPicture
	}
	for i := len(pngSignature); ; {
		if i+12 > len(data) {
			return ErrNotPicture
		}
		length := binary.BigEndian.Uint32(data[i:])
		if length > 1<<31-1 || uint64(i)+12+uint64(length) > uint64(len(data)) {
			return ErrNotPicture
		}
		end := i + 12 + int(length)
		kind := string(data[i+4 : i+8])
		visit(kind, data[i:end])
		i = end
		if kind == "IEND" {
			return nil
		}
	}
}

func stripPNG(data []byte) ([]byte, error) {
	orientation := orientationOfPNG(data)
	out := make([]byte, 0, len(data))
	out = append(out, pngSignature...)
	seen, last := map[string]bool{}, ""
	err := eachPNGChunk(data, func(kind string, whole []byte) {
		before := last
		last = kind
		if kind == "IEND" {
			out = appendPNGChunk(out, kind, nil)
			return
		}
		size, kept := pngKept[kind]
		if !kept || len(whole)-12 < size.least || len(whole)-12 > size.most {
			return
		}
		if seen[kind] && (!slices.Contains(pngRepeats, kind) || kind == "IDAT" && before != kind) {
			return
		}
		seen[kind] = true
		out = append(out, whole...)
		if kind == "IHDR" && orientation != 1 {
			out = appendPNGChunk(out, "eXIf", orientationTIFF(orientation))
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func appendPNGChunk(out []byte, kind string, body []byte) []byte {
	out = binary.BigEndian.AppendUint32(out, uint32(len(body)&0xffff))
	start := len(out)
	out = append(append(out, kind...), body...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(out[start:]))
}

func orientationOfPNG(data []byte) int {
	orientation := 1
	_ = eachPNGChunk(data, func(kind string, whole []byte) {
		if kind == "eXIf" {
			orientation = max(1, tiffOrientation(whole[8:len(whole)-4]))
		}
	})
	return orientation
}

func stripGIF(data []byte) ([]byte, error) {
	if len(data) < 13 || (string(data[:6]) != "GIF87a" && string(data[:6]) != "GIF89a") {
		return nil, ErrNotPicture
	}
	i := 13
	if data[10]&0x80 != 0 {
		i += 3 << (data[10]&7 + 1)
	}
	if i > len(data) {
		return nil, ErrNotPicture
	}
	out := append(make([]byte, 0, len(data)), data[:i]...)
	var control []byte
	for {
		if i >= len(data) {
			return nil, ErrNotPicture
		}
		switch data[i] {
		case 0x3b:
			return append(out, 0x3b), nil
		case 0x2c:
			start := i
			if i+10 > len(data) {
				return nil, ErrNotPicture
			}
			packed := data[i+9]
			i += 10
			if packed&0x80 != 0 {
				i += 3 << (packed&7 + 1)
			}
			i++
			if i > len(data) {
				return nil, ErrNotPicture
			}
			end, ok := skipSubBlocks(data, i)
			if !ok {
				return nil, ErrNotPicture
			}
			out = append(append(out, control...), data[start:end]...)
			control, i = nil, end
		case 0x21:
			if i+2 > len(data) {
				return nil, ErrNotPicture
			}
			end, ok := skipSubBlocks(data, i+2)
			if !ok {
				return nil, ErrNotPicture
			}
			whole := data[i:end]
			i = end
			switch whole[1] {
			case 0xf9:
				if len(whole) != 8 || whole[2] != 4 {
					return nil, ErrNotPicture
				}
				control = whole
			case 0x01:
				control = nil
			case 0xfe:
			case 0xff:
				if len(whole) < 15 || whole[2] != 11 {
					return nil, ErrNotPicture
				}
				out = append(out, loopOfGIF(whole)...)
			default:
				return nil, ErrNotPicture
			}
		default:
			return nil, ErrNotPicture
		}
	}
}

func loopOfGIF(extension []byte) []byte {
	name, rest := string(extension[3:14]), extension[14:]
	if (name != "NETSCAPE2.0" && name != "ANIMEXTS1.0") || len(rest) < 5 || rest[0] != 3 || rest[1] != 1 {
		return nil
	}
	return append(bytes.Clone(extension[:18]), 0)
}

func skipSubBlocks(data []byte, i int) (int, bool) {
	for {
		if i >= len(data) {
			return 0, false
		}
		n := int(data[i])
		i += 1 + n
		if n == 0 {
			return i, i <= len(data)
		}
	}
}
