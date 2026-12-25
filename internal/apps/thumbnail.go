package apps

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"

	"taskto.ai/taskto/internal/picture"
)

const ThumbSize = 320

func inspect(data []byte) (picture.Info, error) {
	info, err := picture.Inspect(data)
	if err != nil || info.Format == "webp" {
		return picture.Info{}, errNotPicture
	}
	return info, nil
}

func stripMetadata(data []byte, format string) ([]byte, error) {
	if format == "webp" {
		return nil, errNotPicture
	}
	out, err := picture.Strip(data, format)
	if err != nil {
		return nil, errNotPicture
	}
	return out, nil
}

func thumbnail(data []byte, format string) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errNotPicture
	}
	b := img.Bounds()
	scale := float64(ThumbSize) / float64(max(b.Dx(), b.Dy()))
	tw, th := b.Dx(), b.Dy()
	if scale < 1 {
		tw, th = max(1, int(float64(tw)*scale)), max(1, int(float64(th)*scale))
	}
	small := image.NewRGBA(image.Rect(0, 0, tw, th))
	const grid = 4
	for y := range th {
		y0, y1 := b.Min.Y+y*b.Dy()/th, b.Min.Y+(y+1)*b.Dy()/th
		for x := range tw {
			x0, x1 := b.Min.X+x*b.Dx()/tw, b.Min.X+(x+1)*b.Dx()/tw
			var r, g, bl, a, n uint64
			nx, ny := min(grid, max(1, x1-x0)), min(grid, max(1, y1-y0))
			for sy := range ny {
				for sx := range nx {
					px := min(x0+sx*(x1-x0)/nx, b.Max.X-1)
					py := min(y0+sy*(y1-y0)/ny, b.Max.Y-1)
					cr, cg, cb, ca := img.At(px, py).RGBA()
					r, g, bl, a, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), a+uint64(ca), n+1
				}
			}
			white := 0xffff*n - a
			small.SetRGBA(x, y, color.RGBA{
				R: uint8((r + white) / n >> 8 & 0xff), G: uint8((g + white) / n >> 8 & 0xff), B: uint8((bl + white) / n >> 8 & 0xff), A: 0xff,
			})
		}
	}
	out := orient(small, picture.Orientation(data, format))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 80}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func orient(img *image.RGBA, o int) image.Image {
	if o < 2 || o > 8 {
		return img
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range h {
		for x := range w {
			var nx, ny int
			switch o {
			case 2:
				nx, ny = w-1-x, y
			case 3:
				nx, ny = w-1-x, h-1-y
			case 4:
				nx, ny = x, h-1-y
			case 5:
				nx, ny = y, x
			case 6:
				nx, ny = h-1-y, x
			case 7:
				nx, ny = h-1-y, w-1-x
			case 8:
				nx, ny = y, w-1-x
			}
			out.SetRGBA(nx, ny, img.RGBAAt(x, y))
		}
	}
	return out
}
