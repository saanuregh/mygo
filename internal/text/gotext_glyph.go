package text

import (
	"bytes"
	"image"
	"image/png"
	"math"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"
	"golang.org/x/image/draw"
)

// slant is how far right of its baseline a made-up italic leans per unit of
// height.
const slant = 0.2

// maxGlyph is the largest side of a glyph's bitmap, in pixels.
const maxGlyph = 2048

// glyph draws a glyph from its color layers (COLR version 0), its PNG
// bitmap, or its outline, in that order.
func (e *gotextEngine) glyph(f *Font, id uint32, scale, dx float32, _ Shade, _ bool) bitmap {
	face := e.byID[f.native]
	gid := font.GID(id)
	if face == nil || gid == font.EmptyGlyph {
		return bitmap{}
	}
	ppem := f.Size * scale
	if face.src.hasColor {
		if paint, ok := face.face.GlyphDataColor(gid); ok {
			if layers, ok := paint.Paint.(tables.PaintColrLayersResolved); ok {
				return e.layers(face, layers, ppem, dx)
			}
		}
	}
	if face.src.hasBitmaps {
		if b, ok := face.bitmap(gid, ppem, dx); ok {
			return b
		}
	}
	o, ok := face.face.GlyphDataOutline(gid)
	if !ok {
		return bitmap{}
	}
	box := outlineBox(face, o, ppem, dx)
	if face.embolden {
		box.Max.X++
	}
	if box.Empty() || box.Dx() > maxGlyph || box.Dy() > maxGlyph {
		return bitmap{}
	}
	pix := e.fill(face, o, ppem, dx, box)
	if face.embolden {
		// The glyph again a pixel to the right.
		for y := range box.Dy() {
			row := pix[y*box.Dx():][:box.Dx()]
			for x := len(row) - 1; x > 0; x-- {
				row[x] = max(row[x], row[x-1])
			}
		}
	}
	return bitmap{left: box.Min.X, top: box.Min.Y, w: box.Dx(), h: box.Dy(), pix: pix}
}

// place returns where a point of an outline, in font units with y up, goes
// in pixels from the glyph's origin, y down.
func place(f *gtFace, p font.SegmentPoint, k, dx float32) (float32, float32) {
	x := p.X
	if f.oblique {
		x += slant * p.Y
	}
	return x*k + dx, -p.Y * k
}

// points returns how many points a segment has.
func points(op ot.SegmentOp) int {
	switch op {
	case ot.SegmentOpQuadTo:
		return 2
	case ot.SegmentOpCubeTo:
		return 3
	}
	return 1
}

// outlineBox returns the pixels an outline covers, from its control points.
func outlineBox(f *gtFace, o font.GlyphOutline, ppem, dx float32) image.Rectangle {
	k := ppem / upemOf(f)
	x0, y0 := float32(math.MaxFloat32), float32(math.MaxFloat32)
	x1, y1 := float32(-math.MaxFloat32), float32(-math.MaxFloat32)
	for _, s := range o.Segments {
		for _, p := range s.Args[:points(s.Op)] {
			x, y := place(f, p, k, dx)
			x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
		}
	}
	if x0 >= x1 || y0 >= y1 {
		return image.Rectangle{}
	}
	return pixelBox(x0, y0, x1, y1)
}

func pixelBox(x0, y0, x1, y1 float32) image.Rectangle {
	return image.Rect(int(math.Floor(float64(x0))), int(math.Floor(float64(y0))), int(math.Ceil(float64(x1))), int(math.Ceil(float64(y1))))
}

// fill returns the coverage of an outline over the pixels of box.
func (e *gotextEngine) fill(f *gtFace, o font.GlyphOutline, ppem, dx float32, box image.Rectangle) []byte {
	k := ppem / upemOf(f)
	at := func(p font.SegmentPoint) (float32, float32) {
		x, y := place(f, p, k, dx)
		return x - float32(box.Min.X), y - float32(box.Min.Y)
	}
	z := &e.raster
	z.Reset(box.Dx(), box.Dy())
	for _, s := range o.Segments {
		ax, ay := at(s.Args[0])
		switch s.Op {
		case ot.SegmentOpMoveTo:
			z.MoveTo(ax, ay)
		case ot.SegmentOpLineTo:
			z.LineTo(ax, ay)
		case ot.SegmentOpQuadTo:
			bx, by := at(s.Args[1])
			z.QuadTo(ax, ay, bx, by)
		case ot.SegmentOpCubeTo:
			bx, by := at(s.Args[1])
			cx, cy := at(s.Args[2])
			z.CubeTo(ax, ay, bx, by, cx, cy)
		}
	}
	n := box.Dx() * box.Dy()
	if cap(e.glyphPix) < n {
		e.glyphPix = make([]byte, n)
	}
	pix := e.glyphPix[:n]
	z.Mask(pix, box.Dx())
	return pix
}

// layers draws a color glyph of COLR version 0: its layers' outlines, each
// in a color of the font's first palette, or white for the text's color.
func (e *gotextEngine) layers(f *gtFace, layers tables.PaintColrLayersResolved, ppem, dx float32) bitmap {
	var box image.Rectangle
	outlines := make([]font.GlyphOutline, len(layers))
	for i, l := range layers {
		outlines[i], _ = f.face.GlyphDataOutline(font.GID(l.GlyphID))
		box = box.Union(outlineBox(f, outlines[i], ppem, dx))
	}
	if box.Empty() || box.Dx() > maxGlyph || box.Dy() > maxGlyph {
		return bitmap{}
	}
	out := image.NewRGBA(image.Rect(0, 0, box.Dx(), box.Dy()))
	palette := f.face.CPAL[0]
	for i, l := range layers {
		c := tables.ColorRecord{Red: 255, Green: 255, Blue: 255, Alpha: 255}
		if int(l.PaletteIndex) < len(palette) {
			c = palette[l.PaletteIndex]
		}
		for j, cover := range e.fill(f, outlines[i], ppem, dx, box) {
			a := (int(cover)*int(c.Alpha) + 127) / 255
			p := out.Pix[4*j : 4*j+4]
			for n, v := range [4]uint8{c.Red, c.Green, c.Blue, 255} {
				p[n] = uint8((int(v)*a + int(p[n])*(255-a) + 127) / 255)
			}
		}
	}
	return bitmap{left: box.Min.X, top: box.Min.Y, w: box.Dx(), h: box.Dy(), pix: out.Pix, color: true}
}

// bitmap draws the PNG of a glyph, as of color emoji, scaled from the
// font's nearest size.
func (f *gtFace) bitmap(gid font.GID, ppem, dx float32) (bitmap, bool) {
	if f.bitmaps == nil {
		f.bitmaps = font.NewFace(f.src.font)
	}
	size := uint16(min(max(math.Round(float64(ppem)), 1), math.MaxUint16))
	if x, _ := f.bitmaps.Ppem(); x != size {
		f.bitmaps.SetPpem(size, size)
	}
	data, ok := f.bitmaps.GlyphDataBitmap(gid)
	if !ok || data.Format != font.PNG {
		return bitmap{}, false
	}
	ext, ok := f.bitmaps.GlyphExtents(gid)
	if !ok {
		return bitmap{}, false
	}
	img, err := png.Decode(bytes.NewReader(data.Data))
	if err != nil {
		return bitmap{}, false
	}
	k := ppem / upemOf(f)
	x0, y0 := ext.XBearing*k+dx, -ext.YBearing*k
	// Heights are negative: the bitmap goes down from its bearing.
	x1, y1 := x0+ext.Width*k, y0-ext.Height*k
	box := pixelBox(x0, y0, x1, y1)
	if box.Empty() || box.Dx() > maxGlyph || box.Dy() > maxGlyph {
		return bitmap{}, false
	}
	out := image.NewRGBA(image.Rect(0, 0, box.Dx(), box.Dy()))
	draw.CatmullRom.Scale(out, out.Bounds(), img, img.Bounds(), draw.Src, nil)
	return bitmap{left: box.Min.X, top: box.Min.Y, w: box.Dx(), h: box.Dy(), pix: out.Pix, color: true}, true
}
