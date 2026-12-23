//go:build linux

package drm

import (
	"image"
	"math"
	"unsafe"
)

// geometry is a panel and how far clockwise the content is turned on it.
// Content coordinates are those of the upright picture the app draws; panel
// coordinates those of the scanout buffer and of touchscreens.
type geometry struct {
	panelW, panelH int
	rot            int // 0, 90, 180 or 270
}

// content returns the size of the upright picture in pixels.
func (g geometry) content() (int, int) {
	if g.rot == 90 || g.rot == 270 {
		return g.panelH, g.panelW
	}
	return g.panelW, g.panelH
}

// point returns the panel pixel showing content pixel (x, y).
func (g geometry) point(x, y int) image.Point {
	switch g.rot {
	case 90:
		return image.Pt(g.panelW-1-y, x)
	case 180:
		return image.Pt(g.panelW-1-x, g.panelH-1-y)
	case 270:
		return image.Pt(y, g.panelH-1-x)
	}
	return image.Pt(x, y)
}

// toPanel returns the panel pixels showing the content pixels of r.
func (g geometry) toPanel(r image.Rectangle) image.Rectangle {
	switch g.rot {
	case 90:
		return image.Rect(g.panelW-r.Max.Y, r.Min.X, g.panelW-r.Min.Y, r.Max.X)
	case 180:
		return image.Rect(g.panelW-r.Max.X, g.panelH-r.Max.Y, g.panelW-r.Min.X, g.panelH-r.Min.Y)
	case 270:
		return image.Rect(r.Min.Y, g.panelH-r.Max.X, r.Max.Y, g.panelH-r.Min.X)
	}
	return r
}

// toContent turns a position on the panel, from 0 to 1 along each side,
// into one on the content.
func (g geometry) toContent(nx, ny float64) (float64, float64) {
	switch g.rot {
	case 90:
		return ny, 1 - nx
	case 180:
		return 1 - nx, 1 - ny
	case 270:
		return 1 - ny, nx
	}
	return nx, ny
}

// exactDIPs returns the length in DIPs that package ui, which rounds up the
// float32 product of a length and the scale, turns into pix pixels again.
func exactDIPs(pix int, scale float64) float64 {
	s := float32(scale)
	w := float32(pix) / s
	size := func() int { return int(math.Ceil(float64(float32(w * s)))) }
	for size() > pix {
		w = math.Nextafter32(w, 0)
	}
	for size() < pix {
		w = math.Nextafter32(w, float32(math.Inf(1)))
	}
	return float64(w)
}

// blit copies the content pixels of r, within the content, from src into the
// panel buffer dst, turned. It writes dst row by row, in order, which
// write-combined memory needs.
func blit(dst []byte, dstStride int, src []byte, srcStride int, g geometry, r image.Rectangle) {
	p := g.toPanel(r)
	if p.Empty() {
		return
	}
	for py := p.Min.Y; py < p.Max.Y; py++ {
		row := dst[py*dstStride+4*p.Min.X : py*dstStride+4*p.Max.X]
		// The source of the row's first pixel, and the step to the next.
		var at, step int
		switch g.rot {
		case 90:
			at, step = (g.panelW-1-p.Min.X)*srcStride+4*py, -srcStride
		case 180:
			at, step = (g.panelH-1-py)*srcStride+4*(g.panelW-1-p.Min.X), -4
		case 270:
			at, step = p.Min.X*srcStride+4*(g.panelH-1-py), srcStride
		default:
			copy(row, src[py*srcStride+4*p.Min.X:])
			continue
		}
		out := unsafe.Slice((*uint32)(unsafe.Pointer(unsafe.SliceData(row))), len(row)/4)
		for i := range out {
			out[i] = *(*uint32)(unsafe.Pointer(&src[at]))
			at += step
		}
	}
}
