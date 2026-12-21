package media

import (
	"image"
	"image/color"
	"image/draw"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

func toNRGBA(img image.Image) *image.NRGBA {
	if nrgba, ok := img.(*image.NRGBA); ok && nrgba.Bounds().Min == (image.Point{}) {
		return nrgba
	}
	bounds := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), img, bounds.Min, draw.Src)
	return dst
}

func drawScaled(dst *image.NRGBA, src image.Image) {
	bounds := src.Bounds()
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, bounds, xdraw.Src, nil)
}

func drawOver(dst *image.NRGBA, x, y int, src image.Image) {
	bounds := src.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	target := image.Rect(x, y, x+width, y+height).Intersect(dst.Bounds())
	if target.Empty() {
		return
	}
	draw.Draw(dst, target, src, bounds.Min.Add(image.Pt(target.Min.X-x, target.Min.Y-y)), draw.Over)
}

func drawLabel(dst *image.NRGBA, x, baseline int, label string) {
	if label == "" {
		return
	}
	maxChars := (dst.Bounds().Dx() - x) / 7
	if maxChars < 4 {
		return
	}
	if len(label) > maxChars {
		label = label[:maxChars]
	}
	drawer := font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(color.NRGBA{R: 226, G: 229, B: 236, A: 255}),
		Face: basicfont.Face7x13,
		Dot:  fixed.P(x, baseline),
	}
	drawer.DrawString(label)
}
