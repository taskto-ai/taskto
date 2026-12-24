package picture

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"slices"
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
		seg := data[i : i+2+size]
		i += 2 + size
		if dropsJPEGSegment(marker) {
			continue
		}
		if marker != 0xe0 {
			insert()
		}
		out = append(out, seg...)
	}
}

func copyScans(out, data []byte, i int) ([]byte, error) {
	for {
		if i+4 > len(data) {
			return nil, ErrNotPicture
		}
		marker := data[i+1]
		size := int(binary.BigEndian.Uint16(data[i+2:]))
		if size < 2 || i+2+size > len(data) {
			return nil, ErrNotPicture
		}
		if !dropsJPEGSegment(marker) {
			out = append(out, data[i:i+2+size]...)
		}
		i += 2 + size
		if marker == 0xda {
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

func dropsJPEGSegment(marker byte) bool {
	switch {
	case marker == 0xe1, marker >= 0xe3 && marker <= 0xed, marker == 0xef, marker == 0xfe:
		return true
	}
	return false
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

var pngKept = []string{"IHDR", "PLTE", "IDAT", "IEND", "tRNS", "cHRM", "gAMA", "iCCP", "sBIT", "sRGB", "cICP", "mDCV", "cLLI",
	"bKGD", "hIST", "pHYs", "sPLT", "acTL", "fcTL", "fdAT"}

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
	err := eachPNGChunk(data, func(kind string, whole []byte) {
		if !slices.Contains(pngKept, kind) {
			return
		}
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
	out := make([]byte, 0, len(data))
	out = append(out, data[:i]...)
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
			out = append(out, data[start:end]...)
			i = end
		case 0x21:
			if i+2 > len(data) {
				return nil, ErrNotPicture
			}
			start, label := i, data[i+1]
			end, ok := skipSubBlocks(data, i+2)
			if !ok {
				return nil, ErrNotPicture
			}
			switch label {
			case 0xf9, 0x01:
			case 0xfe:
				i = end
				continue
			case 0xff:
				if i+14 > end || data[i+2] != 11 {
					return nil, ErrNotPicture
				}
				switch string(data[i+3 : i+14]) {
				case "NETSCAPE2.0", "ANIMEXTS1.0":
				default:
					i = end
					continue
				}
			default:
				return nil, ErrNotPicture
			}
			out = append(out, data[start:end]...)
			i = end
		default:
			return nil, ErrNotPicture
		}
	}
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
