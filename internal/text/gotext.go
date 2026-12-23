package text

import (
	"cmp"
	"encoding/binary"
	"math"
	"slices"
	"sync"
	"unicode"

	"github.com/egoist/mygo/internal/scene"
	"github.com/egoist/mygo/internal/vec"
	"github.com/go-text/typesetting/di"
	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/fontscan"
	"github.com/go-text/typesetting/shaping"
	"golang.org/x/image/math/fixed"
)

// gotextEngine is the text engine written in Go, for Linux without Pango:
// go-text's HarfBuzz port shapes and breaks lines, and glyphs are drawn in
// grayscale from their outlines, or their color layers or bitmaps.
type gotextEngine struct {
	shapeScratch

	registered []appFont
	uiFamily   string

	faces    map[gtFaceKey]*gtFace
	byFace   map[*font.Face]*gtFace
	resolved map[resolveKey]*gtFace
	sources  map[*font.Font]*fontSource // the system's

	// Fonts by face and size, and their faces by Font.native, which is
	// never reused.
	sizes  map[sizeKey]*Font
	byID   map[uintptr]*gtFace
	lastID uintptr

	sysOnce sync.Once
	sys     *fontscan.FontMap

	segmenter shaping.Segmenter
	wrapper   shaping.LineWrapper
	raster    vec.Rasterizer
}

type sizeKey struct {
	face *gtFace
	size float32
}

func newGoText() *gotextEngine {
	return &gotextEngine{
		faces:    map[gtFaceKey]*gtFace{},
		byFace:   map[*font.Face]*gtFace{},
		resolved: map[resolveKey]*gtFace{},
		sources:  map[*font.Font]*fontSource{},
		sizes:    map[sizeKey]*Font{},
		byID:     map[uintptr]*gtFace{},
	}
}

// preload scans the system's fonts, which takes long the first time.
func (e *gotextEngine) preload() { e.system() }

func (e *gotextEngine) setUIFamily(family string) {
	if family != e.uiFamily {
		e.uiFamily = family
		clear(e.resolved)
	}
}

func (e *gotextEngine) fontCount() int { return len(e.byID) }

func (e *gotextEngine) forgetFonts() {
	clear(e.sizes)
	clear(e.byID)
	e.forgetFaces()
}

func (e *gotextEngine) forgetFaces() {
	clear(e.faces)
	clear(e.byFace)
	clear(e.resolved)
}

func upemOf(f *gtFace) float32 { return float32(cmp.Or(f.face.Upem(), 1000)) }

func (e *gotextEngine) font(style Style) *Font {
	return e.sized(e.primary(style), style.FontSize())
}

// sized returns the Font of a face at a size.
func (e *gotextEngine) sized(face *gtFace, size float32) *Font {
	key := sizeKey{face, size}
	if f, ok := e.sizes[key]; ok {
		return f
	}
	e.lastID++
	f := &Font{Size: size, native: e.lastID}
	k := size / upemOf(face)
	ascent, descent, gap := size*0.8, size*0.2, float32(0)
	if x, ok := face.face.FontHExtents(); ok {
		ascent, descent, gap = x.Ascender*k, -x.Descender*k, x.LineGap*k
	}
	// Whole DIPs, as Pango's hinted metrics are: lines then add up to the
	// same heights in any order.
	whole := func(v float32) float32 { return float32(math.Ceil(float64(v) - 1e-3)) }
	f.Ascent, f.Descent, f.LineGap = whole(ascent), whole(descent), whole(gap)
	metric := func(m font.LineMetric, fallback float32) float32 {
		if v := face.face.LineMetric(m) * k; v != 0 {
			return v
		}
		return fallback
	}
	f.underlineTop = metric(font.UnderlinePosition, -size/10)
	f.underlineThick = metric(font.UnderlineThickness, size/14)
	f.strikeTop = metric(font.StrikethroughPosition, size*0.3)
	f.strikeThick = metric(font.StrikethroughThickness, size/14)
	e.sizes[key] = f
	e.byID[f.native] = face
	return f
}

func toFixed(v float32) fixed.Int26_6 { return fixed.Int26_6(math.Round(float64(v) * 64)) }

// breaks reports whether a line may break after a rune of whitespace.
func breaks(r rune) bool { return unicode.IsSpace(r) && r != '\u00a0' && r != '\u202f' }

// noFaces leaves a shaping.Segmenter to split by direction and script only.
type noFaces struct{}

func (noFaces) ResolveFace(rune) *font.Face { return nil }

func (e *gotextEngine) shape(text []rune, style Style, spans []Span, width float32, rtl, wholeWords bool) []shapedLine {
	if len(text) == 0 {
		return nil
	}
	if len(e.faces) >= maxFonts {
		e.forgetFaces()
	}
	direction := di.DirectionLTR
	if rtl {
		direction = di.DirectionRTL
	}
	outs, fonts := e.shapeRuns(text, style, spans, direction)

	// The wrapper leaves only the last space of a line out of its width:
	// give it all the advance of the spaces before it, which all hang.
	var advances []fixed.Int26_6
	for i := range outs {
		glyphs := outs[i].Glyphs
		last := -1 // the space before, in logical order
		for k := range glyphs {
			j := k
			if outs[i].Direction.Progression() == di.TowardTopLeft {
				j = len(glyphs) - 1 - k
			}
			advances = append(advances, glyphs[k].Advance)
			if !breaks(text[glyphs[j].ClusterIndex]) {
				last = -1
				continue
			}
			if last >= 0 {
				glyphs[j].Advance += glyphs[last].Advance
				glyphs[last].Advance = 0
			}
			last = j
		}
		outs[i].RecomputeAdvance()
	}

	limit := fixed.Int26_6(math.MaxInt32 / 2)
	if width > 0 {
		// A 64th more, so that text fits the width it was measured at.
		limit = fixed.Int26_6(min(math.Floor(float64(width)*64)+1, float64(limit)))
	}
	config := shaping.WrapConfig{Direction: direction, DisableTrailingWhitespaceTrim: true}
	if wholeWords {
		config.BreakPolicy = shaping.Never
	}
	wrapped, _ := e.wrapper.WrapParagraphF(config, limit, text, shaping.NewSliceIterator(outs))
	// The lines' glyphs are those of outs.
	k := 0
	for i := range outs {
		for j := range outs[i].Glyphs {
			outs[i].Glyphs[j].Advance = advances[k]
			k++
		}
	}

	lineMark := len(e.lines)
	var lines []shapedLine
	var visual []shaping.Output
	for _, wl := range wrapped {
		if len(wl) == 0 {
			continue
		}
		visual = append(visual[:0], wl...)
		slices.SortStableFunc(visual, func(a, b shaping.Output) int { return cmp.Compare(a.VisualIndex, b.VisualIndex) })
		line := shapedLine{start: len(text)}
		runMark := len(e.runs)
		x := float32(0)
		for _, out := range visual {
			start, end := out.Runes.Offset, out.Runes.Offset+out.Runes.Count
			line.start, line.end = min(line.start, start), max(line.end, end)
			f := fonts[start]
			glyphs := e.glyphRoom(len(out.Glyphs))
			for j, g := range out.Glyphs {
				advance := float32(g.Advance) / 64
				glyphs[j] = Glyph{
					Font: f, ID: uint32(g.GlyphID),
					X: x + float32(g.XOffset)/64, Y: -float32(g.YOffset) / 64,
					Advance: advance,
					Cluster: g.ClusterIndex, RTL: out.Direction.Progression() == di.TowardTopLeft,
				}
				x += advance
			}
			line.runs = e.addRun(runMark, shapedRun{font: f, start: start, end: end, glyphs: glyphs})
		}
		lines = e.addLine(lineMark, line)
	}
	return lines
}

// shapeRuns shapes a paragraph into runs of one direction, script, span and
// face, in logical order, their glyphs in DIPs, and returns the Font of
// each run at the index of its first rune.
func (e *gotextEngine) shapeRuns(text []rune, style Style, spans []Span, direction di.Direction) ([]shaping.Output, []*Font) {
	// Tabs shape as spaces, which advance to the next stop below.
	shaped := text
	if slices.Contains(text, '\t') {
		shaped = slices.Clone(text)
		for i, r := range shaped {
			if r == '\t' {
				shaped[i] = ' '
			}
		}
	}
	var presented []rune
	for i := 1; i < len(text); i++ {
		if text[i] == '\ufe0f' && text[i-1] >= 0x80 {
			presented = append(presented, text[i-1])
		}
	}
	input := shaping.Input{Text: shaped, RunEnd: len(shaped), Direction: direction}
	fonts := make([]*Font, len(text))
	var outs []shaping.Output
	pen := fixed.Int26_6(0)
	for _, segment := range e.segmenter.Split(input, noFaces{}) {
		from := 0
		// The spans, then what is left after them.
		for i := 0; i <= len(spans); i++ {
			s, to := style, len(text)
			if i < len(spans) {
				s, to = spans[i].style(style), min(spans[i].End, len(text))
			}
			piece := segment
			piece.RunStart, piece.RunEnd = max(segment.RunStart, from), min(segment.RunEnd, to)
			from = max(from, to)
			if piece.RunStart >= piece.RunEnd {
				continue
			}
			faces := &resolver{e: e, style: s, primary: e.primary(s), script: piece.Script, presented: presented}
			var openType []shaping.FontFeature
			for _, f := range features(s.Features) {
				openType = append(openType, shaping.FontFeature{Tag: ot.Tag(binary.BigEndian.Uint32(f.tag[:])), Value: f.value})
			}
			for _, in := range shaping.SplitByFace(piece, faces) {
				face := e.byFace[in.Face]
				upem := upemOf(face)
				// go-text rounds sizes up to whole numbers: shape in font
				// units and scale here.
				in.Size = fixed.I(int(upem))
				in.FontFeatures = openType
				out := face.shaper.Shape(in)
				k, spacing := s.FontSize()/upem, toFixed(s.LetterSpacing)
				for j := range out.Glyphs {
					g := &out.Glyphs[j]
					r := text[g.ClusterIndex]
					g.Advance = toFixed(float32(g.Advance) / 64 * k)
					g.XOffset = toFixed(float32(g.XOffset) / 64 * k)
					g.YOffset = toFixed(float32(g.YOffset) / 64 * k)
					if r == '\t' && g.Advance > 0 {
						stop := 8 * g.Advance
						g.Advance = stop - pen%stop
					}
					// Spacing goes after each cluster.
					if j+1 == len(out.Glyphs) || out.Glyphs[j+1].ClusterIndex != g.ClusterIndex {
						g.Advance += spacing
					}
					pen += g.Advance
					// The wrapper takes glyphs without a width for spaces.
					g.Width = 1
					if breaks(r) {
						g.Width = 0
					}
				}
				out.RecomputeAdvance()
				fonts[in.RunStart] = e.sized(face, s.FontSize())
				// A line may start within the run.
				for j := in.RunStart + 1; j < in.RunEnd; j++ {
					fonts[j] = fonts[in.RunStart]
				}
				outs = append(outs, out)
			}
		}
	}
	return outs, fonts
}

// positions draws glyphs at quarters of a pixel.
func (e *gotextEngine) positions(*Font, float32, bool) (int, bool) { return 4, false }

func (e *gotextEngine) baseline(y float32) float32 { return float32(math.Round(float64(y))) }

func (e *gotextEngine) join() bool { return false }

func (e *gotextEngine) textParams() (scene.TextParams, bool) { return scene.TextParams{}, false }

// decorate draws the underlines and strikethroughs of the fonts on whole
// pixels.
func (e *gotextEngine) decorate(r decoRange) []Stroke {
	s := r.scale
	base := e.baseline(r.baseline() * s)
	var out []Stroke
	r.runs(func(f *Font, i, j int) {
		top, thick := f.underlineTop, f.underlineThick
		if r.d == Strikethrough {
			top, thick = f.strikeTop, f.strikeThick
		}
		x0, x1 := r.span(i, j)
		y := float32(math.Round(float64(base - top*s)))
		h := max(float32(math.Round(float64(thick*s))), 1)
		st := Stroke{X0: (r.x + x0) * s, X1: (r.x + x1) * s, Top: y, Bottom: y + h}
		if n := len(out); n > 0 && out[n-1].Top == st.Top && out[n-1].Bottom == st.Bottom {
			out[n-1].X1 = max(out[n-1].X1, st.X1)
			return
		}
		out = append(out, st)
	})
	return out
}
