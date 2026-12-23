package text

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/fontscan"
	"github.com/go-text/typesetting/language"
	"github.com/go-text/typesetting/shaping"
	"golang.org/x/image/font/gofont/goregular"
)

// The fonts of the pure-Go engine: those of the app, then those of the
// system, found by go-text's fontscan, and Go Regular, built in, where
// neither has any.

// fontSource is a font of a file, before a weight or a size.
type fontSource struct {
	font   *font.Font
	app    bool // registered by the app or built in, rather than the system's
	weight int
	italic bool
	// wght and ital report variation axes of weight and italics.
	wght, ital bool
	// hasColor and hasBitmaps avoid per-glyph table probes on plain outline fonts.
	hasColor, hasBitmaps bool
	// ascii caches NominalGlyph coverage for runes 0..127.
	ascii [2]uint64
}

// appFont is a font the app registered, under its families, normalized.
type appFont struct {
	src      *fontSource
	families []string
}

// gtFace is a font drawn at a weight, upright or slanted.
type gtFace struct {
	src  *fontSource
	face *font.Face
	// bitmaps is a face of the same font whose size picks bitmap strikes,
	// which shaping must not see.
	bitmaps *font.Face
	// go-text caches a shaper's fonts by *font.Font, not by face: every
	// weight of a variable font needs its own shaper.
	shaper shaping.HarfbuzzShaper
	// outlines caches parsed glyph outlines and raw unscaled bounds across
	// font sizes and subpixel offsets for this variation instance.
	outlines map[font.GID]cachedOutline
	// embolden and oblique make up a weight or italics the font lacks.
	embolden, oblique bool
}

func (f *gtFace) covers(r rune) bool {
	if uint32(r) < 128 {
		return f.src.ascii[r>>6]&(1<<(r&63)) != 0
	}
	_, ok := f.face.NominalGlyph(r)
	return ok
}

type gtFaceKey struct {
	font   *font.Font
	weight int
	italic bool
}

// resolveKey is what picks the face of a rune; r is 0 for the face of a
// style.
type resolveKey struct {
	families string
	weight   int
	italic   bool
	emoji    bool
	script   language.Script
	r        rune
}

// parseFonts reads the fonts of a TrueType or OpenType file or collection.
func parseFonts(data []byte) ([]*font.Face, error) {
	faces, err := font.ParseTTC(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("mygo: cannot add font: %w", err)
	}
	return faces, nil
}

func newSource(f *font.Font, app bool) *fontSource {
	aspect := f.Describe().Aspect
	face := font.NewFace(f)
	src := &fontSource{
		font:       f,
		app:        app,
		weight:     int(aspect.Weight),
		italic:     aspect.Style == font.StyleItalic,
		hasColor:   len(face.CPAL) > 0,
		hasBitmaps: len(face.BitmapSizes()) > 0,
	}
	// An axis the font has moves its coordinates off their defaults.
	varies := func(tag string, value float32) bool {
		face.SetVariations([]font.Variation{{Tag: ot.MustNewTag(tag), Value: value}})
		for _, c := range face.Coords() {
			if c != 0 {
				return true
			}
		}
		return false
	}
	src.wght = varies("wght", 1) || varies("wght", 1000)
	src.ital = varies("ital", 1)
	for r := rune(0); r < 128; r++ {
		if _, ok := f.NominalGlyph(r); ok {
			src.ascii[r>>6] |= 1 << (r & 63)
		}
	}
	return src
}

// The built-in font is parsed on first use. A package variable set by
// sync.OnceValue would link the parser into macOS and Windows apps.
var (
	builtinOnce   sync.Once
	builtinSource *fontSource
)

func builtinFont() *fontSource {
	builtinOnce.Do(func() {
		faces, err := parseFonts(goregular.TTF)
		if err != nil {
			panic(err)
		}
		builtinSource = newSource(faces[0].Font, true)
	})
	return builtinSource
}

func (e *gotextEngine) register(data []byte, family string) error {
	faces, err := parseFonts(data)
	if err != nil {
		return err
	}
	for _, f := range faces {
		a := appFont{src: newSource(f.Font, true)}
		for _, name := range []string{family, f.Describe().Family} {
			if name != "" {
				a.families = append(a.families, font.NormalizeFamily(name))
			}
		}
		e.registered = append(e.registered, a)
	}
	clear(e.resolved)
	return nil
}

// appFont returns the app's font that is nearest to a weight and italics,
// among those match accepts.
func (e *gotextEngine) appFont(weight int, italic bool, match func(appFont) bool) *fontSource {
	var best *fontSource
	score := 0
	for _, a := range e.registered {
		if !match(a) {
			continue
		}
		s := 0
		if !a.src.wght {
			s = max(a.src.weight-weight, weight-a.src.weight)
		}
		if a.src.italic != italic && !a.src.ital {
			s += 1000
		}
		if best == nil || s < score {
			best, score = a.src, s
		}
	}
	return best
}

// faceOf returns the face drawing a font at a weight and italics.
func (e *gotextEngine) faceOf(src *fontSource, weight int, italic bool) *gtFace {
	key := gtFaceKey{src.font, weight, italic}
	embolden, oblique := false, italic && !src.italic && !src.ital
	if !src.wght {
		// Static fonts draw all weights alike, but the bold ones made up.
		embolden = weight >= 600 && src.weight < 600
		key.weight = 400
		if embolden {
			key.weight = 700
		}
		key.italic = oblique
	}
	if f, ok := e.faces[key]; ok {
		return f
	}
	f := &gtFace{src: src, face: font.NewFace(src.font), embolden: embolden, oblique: oblique}
	var variations []font.Variation
	if src.wght {
		variations = append(variations, font.Variation{Tag: ot.MustNewTag("wght"), Value: float32(weight)})
	}
	if src.ital && italic {
		variations = append(variations, font.Variation{Tag: ot.MustNewTag("ital"), Value: 1})
	}
	f.face.SetVariations(variations)
	e.faces[key] = f
	e.byFace[f.face] = f
	return f
}

// fontCacheDir returns a directory the index of the system's fonts can be
// written to, or "" when there is none, as on a read-only root file system.
func fontCacheDir() string {
	temp := func() (string, error) {
		return filepath.Join(os.TempDir(), "mygo-"+strconv.Itoa(os.Getuid())), nil
	}
	user := func() (string, error) {
		dir, err := os.UserCacheDir()
		return filepath.Join(dir, "mygo"), err
	}
	for _, base := range []func() (string, error){user, temp} {
		dir, err := base()
		if err != nil || os.MkdirAll(dir, 0o700) != nil {
			continue
		}
		f, err := os.CreateTemp(dir, "probe*")
		if err != nil {
			continue
		}
		f.Close()
		os.Remove(f.Name())
		return dir
	}
	return ""
}

// system returns the system's fonts, scanning them on first use, or nil
// without any. It is safe to call without the System's lock.
func (e *gotextEngine) system() *fontscan.FontMap {
	e.sysOnce.Do(func() {
		// fontscan scans once a process, and remembers no failure: it must
		// not start without a directory to write its index to.
		dir := fontCacheDir()
		if dir == "" {
			log.Print("mygo: no writable cache directory: the system's fonts are not used")
			return
		}
		fonts := fontscan.NewFontMap(log.New(io.Discard, "", 0))
		if err := fonts.UseSystemFonts(dir); err != nil {
			log.Printf("mygo: cannot use the system's fonts: %v", err)
			return
		}
		e.sys = fonts
	})
	return e.sys
}

// query returns the system's font for r among families and what stands in
// for them, or nil.
func (e *gotextEngine) query(families []string, weight int, italic bool, script language.Script, r rune) *font.Face {
	fonts := e.system()
	if fonts == nil {
		return nil
	}
	aspect := font.Aspect{Style: font.StyleNormal, Weight: font.Weight(weight), Stretch: font.StretchNormal}
	if italic {
		aspect.Style = font.StyleItalic
	}
	fonts.SetQuery(fontscan.Query{Families: families, Aspect: aspect})
	// Without a script, fontscan would load every CJK font to find one.
	fonts.SetScript(script)
	face := fonts.ResolveFace(r)
	if face == nil {
		return nil
	}
	if _, ok := face.NominalGlyph(r); !ok {
		return nil // an arbitrary face
	}
	return face
}

// systemFamily returns the face of the system's family with r, or nil. The
// generic families are those that stand for them.
func (e *gotextEngine) systemFamily(family string, weight int, italic bool, script language.Script, r rune) *gtFace {
	fonts := e.system()
	if fonts == nil {
		return nil
	}
	named := generic(family) == ""
	if named {
		if _, ok := fonts.FindSystemFont(family); !ok {
			return nil
		}
	}
	face := e.query([]string{family}, weight, italic, script, r)
	if face == nil {
		return nil
	}
	if named {
		if found, _ := fonts.FontMetadata(face.Font); font.NormalizeFamily(found) != font.NormalizeFamily(family) {
			return nil
		}
	}
	return e.systemFace(face.Font, weight, italic)
}

func (e *gotextEngine) systemFace(f *font.Font, weight int, italic bool) *gtFace {
	src, ok := e.sources[f]
	if !ok {
		src = newSource(f, false)
		e.sources[f] = src
	}
	return e.faceOf(src, weight, italic)
}

// families returns the families a list asks for, system-ui as the desktop's
// interface font and the system's sans-serif.
func (e *gotextEngine) families(list string) []string {
	var out []string
	systemUI := func() {
		if e.uiFamily != "" {
			out = append(out, e.uiFamily)
		}
		out = append(out, "sans-serif")
	}
	for _, f := range familyList(list) {
		switch g := generic(f); g {
		case "system-ui":
			systemUI()
		case "":
			out = append(out, f)
		default:
			out = append(out, g)
		}
	}
	if len(out) == 0 {
		systemUI()
	}
	return out
}

func named(family string) func(appFont) bool {
	family = font.NormalizeFamily(family)
	return func(a appFont) bool { return slices.Contains(a.families, family) }
}

// primary returns the face of a style: of the first of its families the app
// or the system has.
func (e *gotextEngine) primary(style Style) *gtFace {
	weight, italic := style.weight(), style.Italic
	key := resolveKey{families: style.Family, weight: weight, italic: italic}
	if f, ok := e.resolved[key]; ok {
		return f
	}
	var found *gtFace
	for _, family := range append(e.families(style.Family), "sans-serif") {
		if src := e.appFont(weight, italic, named(family)); src != nil {
			found = e.faceOf(src, weight, italic)
		} else {
			found = e.systemFamily(family, weight, italic, language.Latin, ' ')
		}
		if found != nil {
			break
		}
	}
	if found == nil {
		found = e.faceOf(builtinFont(), weight, italic)
	}
	e.resolved[key] = found
	return found
}

// fallback returns the face for a rune the face of its style may lack: of
// the style's families, then the system's choice, then any font of the
// app's, as of icons, then the built-in one.
func (e *gotextEngine) fallback(key resolveKey, primary *gtFace) *gtFace {
	if f, ok := e.resolved[key]; ok {
		return f
	}
	r, weight, italic := key.r, key.weight, key.italic
	covers := func(a appFont) bool {
		_, ok := a.src.font.NominalGlyph(r)
		return ok
	}
	find := func() *gtFace {
		families := e.families(key.families)
		for _, family := range families {
			has := named(family)
			if src := e.appFont(weight, italic, func(a appFont) bool { return has(a) && covers(a) }); src != nil {
				return e.faceOf(src, weight, italic)
			}
			if !key.emoji {
				if f := e.systemFamily(family, weight, italic, key.script, r); f != nil {
					return f
				}
			}
		}
		if key.emoji {
			families = append([]string{"emoji"}, families...)
		} else {
			families = append(families, "sans-serif")
		}
		if face := e.query(families, weight, italic, key.script, r); face != nil {
			return e.systemFace(face.Font, weight, italic)
		}
		if src := e.appFont(weight, italic, covers); src != nil {
			return e.faceOf(src, weight, italic)
		}
		if f := e.faceOf(builtinFont(), weight, italic); !primary.covers(r) && f.covers(r) {
			return f
		}
		return primary
	}
	f := find()
	if len(e.resolved) >= 8192 {
		clear(e.resolved)
	}
	e.resolved[key] = f
	return f
}

// isEmoji reports whether a rune is shown as an emoji by itself.
func isEmoji(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF:
		return true
	case r < 0x2300 || r > 0x2B55:
		return false
	}
	return strings.ContainsRune("⌚⌛⏩⏪⏫⏬⏰⏳◽◾☔☕♈♉♊♋♌♍♎♏♐♑♒♓♿⚓⚡⚪⚫⚽⚾⛄⛅⛎⛔⛪⛲⛳⛵⛺⛽✅✊✋✨❌❎❓❔❕❗➕➖➗➰➿⬛⬜⭐⭕", r)
}

// resolver picks the faces of the runes of one style for
// shaping.SplitByFace.
type resolver struct {
	e       *gotextEngine
	style   Style
	primary *gtFace
	script  language.Script
	// presented are the runes a variation selector makes emoji.
	presented []rune
	last      *gtFace
}

func (m *resolver) ResolveFace(r rune) *font.Face {
	m.last = m.resolve(r)
	return m.last.face
}

func (m *resolver) resolve(r rune) *gtFace {
	// A mark goes with what it marks.
	if m.last != nil && unicode.Is(unicode.M, r) && m.last.covers(r) {
		return m.last
	}
	emoji := isEmoji(r) || slices.Contains(m.presented, r)
	if !emoji && m.primary.covers(r) {
		return m.primary
	}
	script := language.LookupScript(r)
	if !script.Strong() {
		script = m.script
	}
	return m.e.fallback(resolveKey{m.style.Family, m.style.weight(), m.style.Italic, emoji, script, r}, m.primary)
}
