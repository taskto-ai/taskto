package democompany

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

const (
	signatureWidth  = 480
	signatureHeight = 160
)

func signature(name string) ([]byte, error) {
	img := image.NewNRGBA(image.Rect(0, 0, signatureWidth, signatureHeight))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	seed := 0.0
	for _, r := range name {
		seed = math.Mod(seed*1.7+float64(r), 97)
	}
	const steps = 6000
	for i := range steps {
		t := float64(i) / steps
		swing := 46 * (1 - 0.55*t)
		x := 40 + 390*t + 20*math.Sin(t*38+seed)
		y := 82 + swing*math.Sin(t*31+seed)*math.Cos(t*9+seed/3)
		dot(img, x, y)
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func dot(img *image.NRGBA, x, y float64) {
	ink := color.NRGBA{R: 0x1c, G: 0x2b, B: 0x4a, A: 0xff}
	for dx := -1; dx <= 1; dx++ {
		for dy := -1; dy <= 1; dy++ {
			img.SetNRGBA(int(x)+dx, int(y)+dy, ink)
		}
	}
}
