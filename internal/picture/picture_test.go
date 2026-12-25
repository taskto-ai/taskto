package picture

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color/palette"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func sample(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name+".webp"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func encoded(t *testing.T, format string, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewPaletted(image.Rect(0, 0, w, h), palette.Plan9)
	err := map[string]func() error{
		"jpeg": func() error { return jpeg.Encode(&buf, img, nil) },
		"png":  func() error { return png.Encode(&buf, img) },
		"gif":  func() error { return gif.Encode(&buf, img, nil) },
	}[format]()
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func tiffWithSecret(orientation int) []byte {
	return append(orientationTIFF(orientation), "SECRET-GPS"...)
}

func riff(chunks ...chunk) []byte {
	out := []byte("RIFF\x00\x00\x00\x00WEBP")
	for _, c := range chunks {
		out = appendChunk(out, c)
	}
	binary.LittleEndian.PutUint32(out[4:], uint32((len(out)-8)&0x7fffffff))
	return out
}

func canvas(flags byte, w, h int) chunk {
	return chunk{"VP8X", []byte{flags, 0, 0, 0, byte((w - 1) & 0xff), byte((w - 1) >> 8 & 0xff), 0, byte((h - 1) & 0xff), byte((h - 1) >> 8 & 0xff), 0}}
}

func bitstream(t *testing.T, name string) chunk {
	t.Helper()
	w, err := readWebP(sample(t, name))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range w.kept {
		if c.kind == "VP8 " || c.kind == "VP8L" {
			return c
		}
	}
	t.Fatal("no bitstream")
	return chunk{}
}

func frameOf(t *testing.T, w, h int, extra ...chunk) chunk {
	t.Helper()
	body := []byte{0, 0, 0, 0, 0, 0, byte((w - 1) & 0xff), 0, 0, byte((h - 1) & 0xff), 0, 0, 100, 0, 0, 0}
	for _, c := range append(extra, bitstream(t, "lossy")) {
		body = appendChunk(body, c)
	}
	return chunk{"ANMF", body}
}

func TestEveryKindIsReadFromItsBytes(t *testing.T) {
	cases := map[string][]byte{"jpeg": encoded(t, "jpeg", 24, 16), "png": encoded(t, "png", 24, 16), "gif": encoded(t, "gif", 24, 16),
		"lossy": sample(t, "lossy"), "alpha": sample(t, "alpha"), "lossless": sample(t, "lossless")}
	for name, data := range cases {
		info, err := Inspect(data)
		if err != nil || info.Width != 24 || info.Height != 16 || Extension(info.ContentType) == "" {
			t.Errorf("%s: %+v, %v", name, info, err)
			continue
		}
		stored, err := Strip(data, info.Format)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if again, err := Inspect(stored); err != nil || again != info {
			t.Errorf("%s: stored as %+v, %v", name, again, err)
		}
		if twice, err := Strip(stored, info.Format); err != nil || !bytes.Equal(twice, stored) {
			t.Errorf("%s: stripping twice changes the bytes: %v", name, err)
		}
	}
	for name, data := range map[string][]byte{"svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), "html": []byte("<html>"), "nothing": nil,
		"half a picture": sample(t, "lossy")[:60], "bmp": []byte("BM\x00\x00\x00\x00\x00\x00\x00\x00\x36\x00\x00\x00\x28\x00\x00\x00")} {
		if _, err := Inspect(data); !errors.Is(err, ErrNotPicture) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMetadataIsRemovedAndTheOrientationKept(t *testing.T) {
	plain := encoded(t, "png", 24, 16)
	ihdr := len(pngSignature) + 25
	var chunks []byte
	chunks = appendPNGChunk(chunks, "eXIf", tiffWithSecret(6))
	chunks = appendPNGChunk(chunks, "tEXt", []byte("Comment\x00SECRET-TEXT"))
	chunks = appendPNGChunk(chunks, "prVt", []byte("SECRET-PRIVATE"))
	photo := encoded(t, "jpeg", 24, 16)
	exif := append([]byte("Exif\x00\x00"), tiffWithSecret(6)...)
	segment := append([]byte{0xff, 0xe1, 0, byte((len(exif) + 2) & 0xff)}, exif...)
	note := append([]byte{0xff, 0xfe, 0, 16}, "SECRET-COMMENT"...)
	tagged := map[string][]byte{
		"jpeg": bytes.Join([][]byte{photo[:2], segment, note, photo[2:], []byte("SECRET-TAIL")}, nil),
		"png":  bytes.Join([][]byte{plain[:ihdr], chunks, plain[ihdr:], []byte("SECRET-TAIL")}, nil),
		"webp": append(riff(canvas(webpEXIF|0x04, 24, 16), chunk{"ICCP", []byte("profile")}, bitstream(t, "lossy"),
			chunk{"EXIF", append([]byte("Exif\x00\x00"), tiffWithSecret(6)...)}, chunk{"XMP ", []byte("SECRET-XMP")}, chunk{"JUNK", []byte("SECRET-JUNK")}), "SECRET-TAIL"...),
		"animated webp": riff(canvas(webpAnimated|webpEXIF, 24, 16), chunk{"ANIM", make([]byte, 6)}, frameOf(t, 24, 16, chunk{"JUNK", []byte("SECRET-FRAME")}),
			frameOf(t, 24, 16), chunk{"EXIF", tiffWithSecret(6)}),
	}
	for name, data := range tagged {
		info, err := Inspect(data)
		if err != nil || info.Width != 16 || info.Height != 24 {
			t.Errorf("%s: %+v, %v", name, info, err)
			continue
		}
		stored, err := Strip(data, info.Format)
		if err != nil || bytes.Contains(stored, []byte("SECRET")) {
			t.Errorf("%s: %d bytes still with metadata, or %v", name, len(stored), err)
		}
		if again, err := Inspect(stored); err != nil || again != info || Orientation(stored, info.Format) != 6 {
			t.Errorf("%s: stored as %+v, %v", name, again, err)
		}
		if name == "webp" && !bytes.Contains(stored, []byte("ICCPprofile")[:4]) {
			t.Error("the colour profile was dropped")
		}
		if name == "animated webp" && bytes.Count(stored, []byte("ANMF")) != 2 {
			t.Error("the frames were not kept")
		}
	}
}

func TestAGIFsCommentIsRemoved(t *testing.T) {
	data := encoded(t, "gif", 24, 16)
	comment := append([]byte{0x21, 0xfe, 11}, "SECRET-NOTE\x00"...)
	at := bytes.IndexByte(data[13+768:], 0x2c) + 13 + 768
	tagged := bytes.Join([][]byte{data[:at], comment, data[at:]}, nil)
	if _, err := gif.DecodeAll(bytes.NewReader(tagged)); err != nil {
		t.Fatal(err)
	}
	stored, err := Strip(tagged, "gif")
	if err != nil || bytes.Contains(stored, []byte("SECRET")) {
		t.Errorf("%d bytes still with the comment, or %v", len(stored), err)
	}
	if _, err := gif.DecodeAll(bytes.NewReader(stored)); err != nil {
		t.Errorf("the stored gif can't be read: %v", err)
	}
}

func TestAPictureThatIsTooLargeOrLiesAboutItsSizeIsRefused(t *testing.T) {
	huge := encoded(t, "png", 24, 16)
	binary.BigEndian.PutUint32(huge[16:], 60_000)
	binary.BigEndian.PutUint32(huge[20:], 60_000)
	head := appendPNGChunk(nil, "IHDR", huge[16:29])
	copy(huge[8:], head)
	var size *SizeError
	if _, err := Inspect(huge); !errors.As(err, &size) || size.Width != 60_000 {
		t.Errorf("a png of 60000 x 60000: %v", err)
	}
	wide := canvas(0, 24, 16)
	wide.body[5], wide.body[8] = 0xff, 0xff
	for name, data := range map[string][]byte{
		"a canvas larger than its picture": riff(canvas(0, 25, 16), bitstream(t, "lossy")),
		"a huge canvas":                    riff(wide, bitstream(t, "lossy")),
		"a frame larger than its canvas":   riff(canvas(webpAnimated, 20, 16), chunk{"ANIM", make([]byte, 6)}, frameOf(t, 24, 16)),
		"a frame that lies about its size": riff(canvas(webpAnimated, 24, 16), chunk{"ANIM", make([]byte, 6)}, frameOf(t, 20, 16)),
		"frames in a still picture":        riff(canvas(0, 24, 16), frameOf(t, 24, 16)),
		"a canvas with no picture":         riff(canvas(0, 24, 16)),
		"a chunk past the end":             append(riff(bitstream(t, "lossy"))[:12], "VP8 \xff\xff\xff\x7f"...),
	} {
		if _, err := Inspect(data); !errors.Is(err, ErrNotPicture) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func FuzzStrip(f *testing.F) {
	for _, name := range []string{"lossy.webp", "alpha.webp", "lossless.webp", "progressive.jpg"} {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	f.Add([]byte(pngSignature))
	f.Fuzz(func(t *testing.T, data []byte) {
		info, err := Inspect(data)
		if err != nil {
			return
		}
		stored, err := Strip(data, info.Format)
		if err != nil {
			return
		}
		if again, err := Inspect(stored); err != nil || again != info {
			t.Fatalf("%+v became %+v, %v", info, again, err)
		}
	})
}
