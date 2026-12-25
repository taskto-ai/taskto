package picture

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/gif"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func segment(marker byte, body ...[]byte) []byte {
	return appendJPEGSegment(nil, marker, bytes.Join(body, nil))
}

func scansOf(side, scans int) []byte {
	const run = 1 << 14
	steps := bytes.Repeat([]byte{1}, 65)
	steps[0] = 0
	frame := binary.BigEndian.AppendUint16([]byte{8}, uint16(side&0xffff))
	frame = binary.BigEndian.AppendUint16(frame, uint16(side&0xffff))
	table := make([]byte, 17)
	table[0], table[1] = 0x10, 1
	out := bytes.Join([][]byte{{0xff, 0xd8}, segment(0xdb, steps), segment(0xc2, frame, []byte{1, 1, 0x11, 0}), segment(0xc4, table, []byte{0xe0})}, nil)
	blocks := ((side + 7) / 8) * ((side + 7) / 8)
	scan := append(segment(0xda, []byte{1, 1, 0, 1, 1, 0}), make([]byte, ((blocks/run+1)*15+7)/8)...)
	return append(append(out, bytes.Repeat(scan, scans)...), 0xff, 0xd9)
}

func TestAJPEGWithScansWithoutEndIsRefused(t *testing.T) {
	within, over := scansOf(64, MaxScans), scansOf(64, MaxScans+1)
	stored, err := Strip(within, "jpeg")
	if err != nil {
		t.Fatalf("%d scans: %v", MaxScans, err)
	}
	if _, _, err := image.Decode(bytes.NewReader(stored)); err != nil {
		t.Fatalf("%d scans can't be read: %v", MaxScans, err)
	}
	if _, _, err := image.Decode(bytes.NewReader(over)); err != nil {
		t.Fatalf("the picture that is refused must be a readable one: %v", err)
	}
	if _, err := Strip(over, "jpeg"); !errors.Is(err, ErrNotPicture) {
		t.Errorf("%d scans: %v", MaxScans+1, err)
	}
}

func TestAProgressiveJPEGOfACommonEncoderIsKept(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "progressive.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(data, []byte{0xff, 0xda}); n != 10 {
		t.Fatalf("%d scans", n)
	}
	stored, err := Strip(data, "jpeg")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := image.Decode(bytes.NewReader(stored)); err != nil {
		t.Fatal(err)
	}
}

func stillThere(t *testing.T, name string, data []byte, format string) []byte {
	t.Helper()
	info, err := Inspect(data)
	if err != nil {
		t.Errorf("%s: %v", name, err)
		return nil
	}
	stored, err := Strip(data, format)
	if err != nil {
		t.Errorf("%s: %v", name, err)
		return nil
	}
	if bytes.Contains(stored, []byte("SECRET")) {
		t.Errorf("%s: kept", name)
	}
	if again, err := Inspect(stored); err != nil || again != info {
		t.Errorf("%s: stored as %+v, %v", name, again, err)
	}
	if format != "webp" {
		if _, _, err := image.Decode(bytes.NewReader(stored)); err != nil {
			t.Errorf("%s: can't be read: %v", name, err)
		}
	}
	return stored
}

func TestAJPEGKeepsOnlyTheSegmentsItIsShownWith(t *testing.T) {
	plain := encoded(t, "jpeg", 24, 16)
	with := func(segments ...[]byte) []byte {
		return bytes.Join([][]byte{plain[:2], bytes.Join(segments, nil), plain[2:]}, nil)
	}
	jfif := []byte("JFIF\x00\x01\x02\x01\x00\x48\x00\x48")
	for name, data := range map[string][]byte{
		"a thumbnail in JFIF":      with(segment(0xe0, jfif, []byte{2, 2}, []byte("SECRET-THUMB"))),
		"a thumbnail in JFXX":      with(segment(0xe0, []byte("JFXX\x00\x10SECRET-THUMB"))),
		"any other APP0":           with(segment(0xe0, []byte("SECRET-ANY"))),
		"the previews of MPF":      with(segment(0xe2, []byte("MPF\x00SECRET-MPF"))),
		"FlashPix":                 with(segment(0xe2, []byte("FPXR\x00SECRET-FPXR"))),
		"any other APP14":          with(segment(0xee, []byte("SECRET-APP14"))),
		"more than Adobe's header": with(segment(0xee, []byte("Adobe\x00\x64\x00\x00\x00\x00\x01SECRET"))),
		"after the picture":        append(bytes.Clone(plain), "SECRET-VIDEO"...),
	} {
		stillThere(t, name, data, "jpeg")
	}
	adobe, profile := segment(0xee, []byte("Adobe\x00\x64\x00\x00\x00\x00\x01")), segment(0xe2, []byte("ICC_PROFILE\x00\x01\x01colours"))
	stored := stillThere(t, "what is needed", with(segment(0xe0, jfif, []byte{1, 1, 0, 0, 0}), adobe, profile), "jpeg")
	for name, want := range map[string][]byte{"the JFIF header": segment(0xe0, jfif, []byte{0, 0}), "Adobe's colours": adobe, "the profile": profile} {
		if !bytes.Contains(stored, want) {
			t.Errorf("%s isn't kept", name)
		}
	}
}

func TestAPNGKeepsOnlyTheChunksItIsShownWith(t *testing.T) {
	plain := encoded(t, "png", 24, 16)
	first, end := 8+25, len(plain)-12
	with := func(kind, body string) []byte {
		return bytes.Join([][]byte{plain[:first], appendPNGChunk(nil, kind, []byte(body)), plain[first:]}, nil)
	}
	for name, data := range map[string][]byte{
		"a time":                 with("tIME", "SECRET!"),
		"a suggested palette":    with("sPLT", "SECRET\x00\x08"),
		"a histogram":            with("hIST", "SECRET"),
		"a private chunk":        with("prVt", "SECRET"),
		"a resolution too long":  with("pHYs", "\x00\x00\x00\x01\x00\x00\x00\x01\x01SECRET"),
		"a second resolution":    bytes.Join([][]byte{plain[:first], appendPNGChunk(nil, "pHYs", make([]byte, 9)), appendPNGChunk(nil, "pHYs", []byte("SECRET\x00\x00\x01")), plain[first:]}, nil),
		"in the end":             append(bytes.Clone(plain[:end]), appendPNGChunk(nil, "IEND", []byte("SECRET"))...),
		"data after the picture": bytes.Join([][]byte{plain[:end], appendPNGChunk(nil, "tEXt", []byte("x")), appendPNGChunk(nil, "IDAT", []byte("SECRET")), plain[end:]}, nil),
		"after the picture":      append(bytes.Clone(plain), "SECRET"...),
	} {
		stillThere(t, name, data, "png")
	}
	if stored := stillThere(t, "a resolution", with("pHYs", "\x00\x00\x0b\x13\x00\x00\x0b\x13\x01"), "png"); !bytes.Contains(stored, []byte("pHYs")) {
		t.Error("the resolution isn't kept")
	}
}

func TestAGIFKeepsOnlyItsFramesAndTheirLoop(t *testing.T) {
	plain := encoded(t, "gif", 24, 16)
	first := 13 + 3<<(plain[10]&7+1)
	with := func(blocks ...string) []byte {
		body := []byte{}
		for _, b := range blocks {
			body = append(body, b...)
		}
		return bytes.Join([][]byte{plain[:first], body, plain[first:]}, nil)
	}
	const control, loop = "\x21\xf9\x04\x00\x0a\x00\x00\x00", "\x21\xff\x0bNETSCAPE2.0\x03\x01\x05\x00\x00"
	text := "\x21\x01\x0c" + string(make([]byte, 12)) + "\x06SECRET\x00"
	for name, data := range map[string][]byte{
		"plain text":              with(text),
		"plain text and its time": with(control, text),
		"another program's block": with("\x21\xff\x0bXMP DataXMP\x06SECRET\x00"),
		"more in the loop":        with("\x21\xff\x0bNETSCAPE2.0\x03\x01\x05\x00\x06SECRET\x00"),
		"after the picture":       append(bytes.Clone(plain), "SECRET"...),
	} {
		stillThere(t, name, data, "gif")
	}
	stored := stillThere(t, "an animation", with(loop, control), "gif")
	all, err := gif.DecodeAll(bytes.NewReader(stored))
	if err != nil || all.LoopCount != 5 || all.Delay[0] != 10 {
		t.Errorf("the animation became %+v, %v", all, err)
	}
	if stored := stillThere(t, "a time of a text", with(control, text), "gif"); bytes.Contains(stored, []byte(control)) {
		t.Error("the time of a removed text is left to the next frame")
	}
}

func TestAWebPKeepsOnlyTheChunksItIsShownWith(t *testing.T) {
	picture, colours := bitstream(t, "lossy"), chunk{"ICCP", []byte("colours")}
	stored := stillThere(t, "an unknown chunk", append(riff(canvas(0xff&^webpAnimated&^webpEXIF, 24, 16), colours, chunk{"SECR", []byte("SECRET")}, picture), "SECRET"...), "webp")
	if !bytes.Contains(stored, []byte("ICCP")) || stored[20] != webpICC|webpAlpha {
		t.Errorf("the profile isn't kept, or the flags are %#x", stored[20])
	}
	alpha := chunk{"ALPH", []byte("SECRET")}
	for name, data := range map[string][]byte{
		"two profiles":               riff(canvas(webpICC, 24, 16), colours, chunk{"ICCP", []byte("SECRET")}, picture),
		"two transparencies":         riff(canvas(webpAlpha, 24, 16), alpha, alpha, picture),
		"two in a frame":             riff(canvas(webpAnimated, 24, 16), chunk{"ANIM", make([]byte, 6)}, frameOf(t, 24, 16, alpha, alpha)),
		"two starts of an animation": riff(canvas(webpAnimated, 24, 16), chunk{"ANIM", make([]byte, 6)}, chunk{"ANIM", []byte("SECRET")}, frameOf(t, 24, 16)),
		"chunks without end":         riff(append([]chunk{canvas(0, 24, 16), picture}, slices.Repeat([]chunk{{"SKIP", nil}}, maxChunks)...)...),
	} {
		if _, err := Inspect(data); !errors.Is(err, ErrNotPicture) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
