//go:build linux

package drm

import (
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/internal/platform"
)

const (
	repeatDelay    = 400 * time.Millisecond
	repeatInterval = time.Second / 30
	clickTime      = 500 * time.Millisecond
	clickDistance  = 5.0 // DIPs
)

// seatHost is what a seat needs of the backend.
type seatHost struct {
	now func() time.Time
	// emit delivers an event to the window that has the input, and reports
	// whether its content took it.
	emit func(platform.SurfaceEvent) bool
	// view returns the panel and the device pixels of a DIP.
	view func() (geometry, float64)
	// cursor shows the pointer at (x, y) in DIPs, or hides it.
	cursor func(x, y float64, visible bool)
	// switchVT switches to another virtual terminal; nil when the app runs
	// on none, whose keys then stay the content's.
	switchVT func(n int)
}

type contact struct {
	id   int
	x, y float64 // DIPs
	at   time.Duration
}

// seat turns the events of the devices into those of the content: it keeps
// the pointer, the contacts and the keys held.
type seat struct {
	seatHost
	// modifiers are the codes of the modifier keys held.
	modifiers         []uint32
	keys              []uint32
	buttons           []int
	touches           []contact
	capsLock, numLock bool

	x, y   float64
	placed bool

	repeat   uint32 // the code of the key repeating, 0 for none
	repeatAt time.Time

	clicks      int
	clickAt     time.Duration
	clickX      float64
	clickY      float64
	clickButton int
}

func newSeat(h seatHost) *seat { return &seat{seatHost: h, numLock: true} }

func (s *seat) mods() platform.Modifiers {
	var m platform.Modifiers
	for _, code := range s.modifiers {
		m |= modifierOf(code)
	}
	return m
}

// size returns the content's size in DIPs.
func (s *seat) size() (float64, float64) {
	g, scale := s.view()
	w, h := g.content()
	return float64(w) / scale, float64(h) / scale
}

// position returns where on the content a position on the panel, from 0 to
// 1, is, in DIPs.
func (s *seat) position(nx, ny float64) (float64, float64) {
	g, _ := s.view()
	u, v := g.toContent(nx, ny)
	w, h := s.size()
	return u * w, v * h
}

func (s *seat) handle(e RawEvent) {
	switch e.Kind {
	case RawKey:
		s.key(e.Code, e.Pressed)
	case RawTouchDown:
		x, y := s.position(e.X, e.Y)
		s.touches = append(s.touches, contact{e.TouchID, x, y, e.Time})
		s.cursor(s.x, s.y, false)
		s.touch(platform.TouchDown, s.touches[len(s.touches)-1])
	case RawTouchMove, RawTouchUp, RawTouchCancel:
		i := slices.IndexFunc(s.touches, func(c contact) bool { return c.id == e.TouchID })
		if i < 0 {
			return
		}
		c := s.touches[i]
		c.at = e.Time
		kind := platform.TouchMove
		if e.Kind == RawTouchMove {
			c.x, c.y = s.position(e.X, e.Y)
			s.touches[i] = c
		} else {
			// Lifting reports no position of its own.
			if kind = platform.TouchUp; e.Kind == RawTouchCancel {
				kind = platform.TouchCancel
			}
			s.touches = slices.Delete(s.touches, i, i+1)
		}
		s.touch(kind, c)
	case RawPointerMotion:
		s.place()
		s.move(s.x+e.X, s.y+e.Y)
	case RawPointerMotionAbs:
		s.placed = true
		s.move(s.position(e.X, e.Y))
	case RawPointerButton:
		s.button(e)
	case RawPointerScroll:
		s.place()
		s.emit(platform.SurfaceEvent{Kind: platform.PointerScroll, X: s.x, Y: s.y, DX: e.X, DY: e.Y, Precise: e.Precise, Mods: s.mods(), Time: e.Time})
	}
}

func (s *seat) touch(kind platform.SurfaceEventKind, c contact) {
	s.emit(platform.SurfaceEvent{Kind: kind, Touch: c.id, X: c.x, Y: c.y, Mods: s.mods(), Time: c.at})
}

// place puts the pointer in the middle until a device moves it.
func (s *seat) place() {
	if !s.placed {
		w, h := s.size()
		s.x, s.y, s.placed = w/2, h/2, true
	}
}

func (s *seat) move(x, y float64) {
	w, h := s.size()
	s.x, s.y = min(max(x, 0), w), min(max(y, 0), h)
	s.cursor(s.x, s.y, true)
	s.emit(platform.SurfaceEvent{Kind: platform.PointerMove, X: s.x, Y: s.y, Mods: s.mods()})
}

func (s *seat) button(e RawEvent) {
	var button int
	switch e.Code {
	case btnLeft:
		button = 0
	case btnRight:
		button = 1
	case btnMiddle:
		button = 2
	case btnSide, btnBack:
		s.historyKey(platform.KeyBack, e.Pressed)
		return
	case btnExtra, btnForward:
		s.historyKey(platform.KeyForward, e.Pressed)
		return
	default:
		return
	}
	s.place()
	i := slices.Index(s.buttons, button)
	if e.Pressed == (i >= 0) {
		return
	}
	kind := platform.PointerUp
	if e.Pressed {
		kind = platform.PointerDown
		if s.clicks > 0 && button == s.clickButton && e.Time-s.clickAt <= clickTime &&
			math.Abs(s.x-s.clickX) <= clickDistance && math.Abs(s.y-s.clickY) <= clickDistance {
			s.clicks++
		} else {
			s.clicks = 1
		}
		s.clickAt, s.clickX, s.clickY, s.clickButton = e.Time, s.x, s.y, button
		s.buttons = append(s.buttons, button)
		s.cursor(s.x, s.y, true)
	} else {
		s.buttons = slices.Delete(s.buttons, i, i+1)
	}
	s.emit(platform.SurfaceEvent{Kind: kind, X: s.x, Y: s.y, Button: button, Clicks: s.clicks, Mods: s.mods(), Time: e.Time})
}

// historyKey reports a mouse's side button as the key it stands for.
func (s *seat) historyKey(k platform.Key, pressed bool) {
	kind := platform.KeyReleased
	if pressed {
		kind = platform.KeyPressed
	}
	s.emit(platform.SurfaceEvent{Kind: kind, Key: k, Mods: s.mods()})
}

func (s *seat) key(code uint32, pressed bool) {
	if modifierOf(code) != 0 {
		before := s.mods()
		if i := slices.Index(s.modifiers, code); pressed && i < 0 {
			s.modifiers = append(s.modifiers, code)
		} else if !pressed && i >= 0 {
			s.modifiers = slices.Delete(s.modifiers, i, i+1)
		}
		if m := s.mods(); m != before {
			s.emit(platform.SurfaceEvent{Kind: platform.ModifiersChanged, Mods: m})
		}
		return
	}
	switch code {
	case keyCapsLock:
		s.capsLock = s.capsLock != pressed
		return
	case keyNumLock:
		s.numLock = s.numLock != pressed
		return
	}
	i := slices.Index(s.keys, code)
	if !pressed {
		if i < 0 {
			return
		}
		s.keys = slices.Delete(s.keys, i, i+1)
		if s.repeat == code {
			s.repeat = 0
		}
		s.releaseKey(code)
		return
	}
	if n := terminalOf(code); n != 0 && s.switchVT != nil && s.mods()&(platform.ModCtrl|platform.ModAlt) == platform.ModCtrl|platform.ModAlt {
		s.switchVT(n)
		return
	}
	if k, text := translate(code, false, false, s.numLock); i >= 0 || k == platform.KeyUnknown && text == "" {
		return
	}
	s.keys = append(s.keys, code)
	if code != keyPower {
		s.repeat, s.repeatAt = code, s.now().Add(repeatDelay)
	}
	s.pressKey(code, false)
}

// pressKey reports a key going down, then what it types unless the content
// took the key or it is a shortcut.
func (s *seat) pressKey(code uint32, repeat bool) {
	mods := s.mods()
	k, text := translate(code, mods&platform.ModShift != 0, s.capsLock, s.numLock)
	taken := false
	if k != platform.KeyUnknown {
		taken = s.emit(platform.SurfaceEvent{Kind: platform.KeyPressed, Key: k, Mods: mods, Repeat: repeat})
	}
	if text != "" && !taken && mods&(platform.ModCtrl|platform.ModAlt|platform.ModSuper) == 0 {
		s.emit(platform.SurfaceEvent{Kind: platform.TextInput, Text: text})
	}
}

func (s *seat) releaseKey(code uint32) {
	if k, _ := translate(code, false, false, s.numLock); k != platform.KeyUnknown {
		s.emit(platform.SurfaceEvent{Kind: platform.KeyReleased, Key: k, Mods: s.mods()})
	}
}

// deadline returns when the key held next repeats.
func (s *seat) deadline() (time.Time, bool) { return s.repeatAt, s.repeat != 0 }

// tick repeats the key held, when it is time.
func (s *seat) tick() {
	now := s.now()
	if s.repeat == 0 || now.Before(s.repeatAt) {
		return
	}
	// A loop that was busy does not make up the repeats it missed.
	if s.repeatAt = s.repeatAt.Add(repeatInterval); s.repeatAt.Before(now) {
		s.repeatAt = now.Add(repeatInterval)
	}
	s.pressKey(s.repeat, true)
}

// releaseAll forgets everything held and returns the events that tell so.
func (s *seat) releaseAll() []platform.SurfaceEvent {
	var out []platform.SurfaceEvent
	emit := s.emit
	s.emit = func(e platform.SurfaceEvent) bool {
		out = append(out, e)
		return false
	}
	defer func() { s.emit = emit }()

	mods := s.mods()
	for _, c := range s.touches {
		s.touch(platform.TouchCancel, c)
	}
	for _, code := range s.keys {
		s.releaseKey(code)
	}
	for _, b := range s.buttons {
		s.emit(platform.SurfaceEvent{Kind: platform.PointerUp, X: s.x, Y: s.y, Button: b, Clicks: s.clicks, Mods: mods})
	}
	if mods != 0 {
		s.emit(platform.SurfaceEvent{Kind: platform.ModifiersChanged})
	}
	s.touches, s.keys, s.buttons, s.modifiers = s.touches[:0], s.keys[:0], s.buttons[:0], s.modifiers[:0]
	s.repeat, s.clicks = 0, 0
	return out
}

// reset releases everything held, as when the devices are given up.
func (s *seat) reset() {
	for _, e := range s.releaseAll() {
		s.emit(e)
	}
}
