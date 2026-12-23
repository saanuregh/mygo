package ui

import (
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/internal/platform"
)

// A touch acts as the pointer's primary button where it can mean only that:
// outside scroll containers, and on what is dragged, as sliders. Inside a
// scroll container it may also start scrolling, so the press waits: moving
// past the slop scrolls, holding presses, and lifting taps. A scroll lifted
// while moving goes on by itself (flingState). Only one finger acts at a
// time.

const (
	// touchSlop is how far a finger moves before it is no tap, in DIPs.
	touchSlop = 8
	// pressDelay is how long a touch in a scroll container holds before the
	// element under it is pressed, and longPressDelay how long one holds
	// still to open a context menu or lift a value to drag.
	pressDelay     = 100 * time.Millisecond
	longPressDelay = 500 * time.Millisecond

	// A fling takes the speed of the finger over the last velocityWindow,
	// none for a finger resting restTime before it lifted.
	velocityWindow = 100 * time.Millisecond
	restTime       = 40 * time.Millisecond

	// A fling's speed decays as exp(-flingDecay*seconds). It starts from
	// flingMinSpeed, at most flingMaxSpeed, and ends below flingStopSpeed,
	// in DIPs a second.
	flingDecay     = 2.0
	flingMinSpeed  = 50
	flingMaxSpeed  = 8000
	flingStopSpeed = 20
)

type touchPhase uint8

const (
	touchIdle touchPhase = iota
	// touchWaiting has pressed nothing yet.
	touchWaiting
	// touchPressed presses as the primary button does.
	touchPressed
	touchScrolling
	// touchCaught stopped a fling: lifting it does nothing.
	touchCaught
	// touchConsumed opened a menu: it does nothing more.
	touchConsumed
)

type touchAxis uint8

const (
	touchX touchAxis = 1 << iota
	touchY
)

type touchSample struct {
	at   time.Duration
	x, y float32
}

// touchState is the finger acting on the window.
type touchState struct {
	phase          touchPhase
	id             int
	startX, startY float32
	x, y           float32
	// chain are the elements under the finger as it went down.
	chain  []uint64
	downAt time.Time
	// pressDue and longDue tell that pressDelay and longPressDelay still
	// count.
	pressDue, longDue bool
	// moved is set once the finger went past the slop.
	moved bool
	// scrolls is set for a touch that moving may turn into a scroll.
	scrolls bool
	// drags is set for a press that moving drags something with, as a
	// slider's.
	drags bool
	// slider is the axis of a slider across its scroll container, which
	// waits for the finger's direction.
	slider touchAxis
	// skipHandler is set once a HandleInput element left the press.
	skipHandler bool
	// dragArmed is set by the long press that lifts a value: until then
	// the press drags none.
	dragArmed bool
	// unseen is the last frame built without the press.
	unseen uint64
	// releasing is set for a tap lifted before a frame was built with its
	// press, which the next releases.
	releasing bool
	// scroll is the container scrolling, and lastX and lastY where the
	// finger was as it last scrolled.
	scroll       uint64
	lastX, lastY float32
	// samples is a ring of the latest moves, count of them in all.
	samples [8]touchSample
	count   int
}

// holdsDrag reports whether a touch presses without having lifted the value
// to drag it, which moving then does not.
func (t *touchState) holdsDrag() bool {
	return (t.phase != touchIdle || t.releasing) && !t.dragArmed
}

func (t *touchState) sample(at time.Duration, x, y float32) {
	t.samples[t.count%len(t.samples)] = touchSample{at, x, y}
	t.count++
}

// latest returns the latest sample.
func (t *touchState) latest() touchSample { return t.samples[(t.count-1)%len(t.samples)] }

// velocity returns how fast the finger moved of late, in DIPs a second.
func (t *touchState) velocity() (vx, vy float64) {
	last := t.latest()
	first := last
	for i := 1; i < min(t.count, len(t.samples)); i++ {
		s := t.samples[(t.count-1-i)%len(t.samples)]
		if last.at-s.at > velocityWindow {
			break
		}
		first = s
	}
	d := (last.at - first.at).Seconds()
	if d <= 0 {
		return 0, 0
	}
	return float64(last.x-first.x) / d, float64(last.y-first.y) / d
}

// touchTime is the time of a touch event, on the device's clock when it
// says.
func (rt *engine) touchTime(ev platform.SurfaceEvent) time.Duration {
	if ev.Time != 0 {
		return ev.Time
	}
	return time.Duration(rt.now().UnixNano())
}

// scrollAxes are the axes along which s has content to scroll.
func scrollAxes(s *state) (a touchAxis) {
	if s.flags&flagScrollX != 0 && s.contentW-float64(s.w) > 0.5 {
		a |= touchX
	}
	if s.flags&flagScrollY != 0 && s.contentH-float64(s.h) > 0.5 {
		a |= touchY
	}
	return a
}

// pressTarget returns the element of chain that a press goes to.
func (rt *engine) pressTarget(chain []uint64) *state {
	for _, id := range chain {
		if s := rt.states[id]; s != nil && s.flags&interactive != 0 {
			return s
		}
	}
	return nil
}

func dragsValue(s *state) bool {
	return s.dragValue != nil || s.dragFn != nil || s.dataSource != nil
}

func (rt *engine) touchDown(ev platform.SurfaceEvent) {
	t := &rt.touch
	if t.phase != touchIdle {
		return // one finger at a time
	}
	if t.releasing {
		rt.releaseTouch()
	}
	x, y := float32(ev.X), float32(ev.Y)
	chain := rt.appendHitChain(t.chain[:0], x, y)
	caught := rt.fling.active && slices.Contains(chain, rt.fling.target)
	rt.stopFling()
	*t = touchState{phase: touchWaiting, id: ev.Touch, startX: x, startY: y, x: x, y: y, chain: chain}
	t.sample(rt.touchTime(ev), x, y)
	rt.pointerX, rt.pointerY, rt.pointerIn = x, y, false
	rt.setHover(nil)
	rt.requestFrame()
	if caught {
		t.phase, t.scrolls = touchCaught, true
		return
	}
	t.downAt, t.longDue = rt.now(), true

	if h := rt.handler(chain); h != nil {
		// An element taking the press drags from the start.
		focused, visible := rt.focused, rt.focusVisible
		rt.pointerIn = true
		rt.pressFocus(chain, 0)
		if rt.pressHandler(h, x, y, 0, rt.mods, 1) {
			rt.setHover(rt.hitChain(x, y))
			rt.downs = append(rt.downs, chain[0])
			t.phase, t.unseen, t.drags = touchPressed, rt.frame, true
			return
		}
		rt.focused, rt.focusVisible, rt.pointerIn = focused, visible, false
		t.skipHandler = true
	}

	var around touchAxis
	for _, id := range chain {
		if s := rt.states[id]; s != nil {
			if around = scrollAxes(s); around != 0 {
				break
			}
		}
	}
	target := rt.pressTarget(chain)
	if target != nil && target.flags&flagDisabled == 0 {
		if v, ok := target.locals[sliderKey{}].(*sliderSettings); ok {
			axis := touchX
			if v.vertical {
				axis = touchY
			}
			if around != 0 && around&axis == 0 {
				t.slider, t.scrolls = axis, true
			} else {
				t.drags = true
				rt.touchPress()
			}
			return
		}
		if target.flags&flagDraggable != 0 && !dragsValue(target) {
			t.drags = true
			rt.touchPress()
			return
		}
		if target.flags&flagMenuButton != 0 {
			// Its menu opens as the finger lifts.
			t.scrolls = around != 0
			return
		}
	}
	if around != 0 {
		t.scrolls, t.pressDue = true, target != nil
		return
	}
	rt.touchPress()
}

// touchPress presses where the finger went down, and moves the press to
// where it is.
func (rt *engine) touchPress() {
	t := &rt.touch
	opts := pressSkipScrollbars // a touch at the edge is for the content
	if t.skipHandler {
		opts |= pressSkipHandler
	}
	t.phase, t.pressDue = touchPressed, false
	t.unseen = rt.frame
	if rt.inFrame {
		t.unseen-- // the frame being built has the press
	}
	rt.pointerX, rt.pointerY, rt.pointerIn = t.startX, t.startY, true
	rt.pointerDown(t.startX, t.startY, 0, rt.mods, 1, opts)
	if t.x != t.startX || t.y != t.startY {
		rt.pointerMove(t.x, t.y)
	}
}

func (rt *engine) touchMove(ev platform.SurfaceEvent) {
	t := &rt.touch
	if t.phase == touchIdle || ev.Touch != t.id {
		return
	}
	t.x, t.y = float32(ev.X), float32(ev.Y)
	t.sample(rt.touchTime(ev), t.x, t.y)
	dx, dy := t.x-t.startX, t.y-t.startY
	if !t.moved && dx*dx+dy*dy > touchSlop*touchSlop {
		t.moved, t.longDue = true, false
	}
	switch t.phase {
	case touchWaiting:
		if t.slider != 0 {
			if max(abs32(dx), abs32(dy)) <= touchSlop {
				return
			}
			along, across := abs32(dx), abs32(dy)
			if t.slider == touchY {
				along, across = across, along
			}
			if along > across || !rt.touchScroll() {
				t.scrolls, t.drags = false, true
				rt.touchPress()
			}
			return
		}
		if t.moved && t.scrolls {
			rt.touchScroll()
		}
	case touchPressed:
		if t.moved && t.scrolls && rt.touchScroll() {
			return
		}
		rt.pointerMove(t.x, t.y)
	case touchCaught:
		if t.moved {
			rt.touchScroll()
		}
	case touchScrolling:
		rt.scrollTouch()
	}
}

// touchScroll starts scrolling the container under the finger's start, along
// the axis it moved past the slop, and reports whether it did.
func (rt *engine) touchScroll() bool {
	t := &rt.touch
	dx, dy := t.x-t.startX, t.y-t.startY
	axes := [2]touchAxis{touchY, touchX}
	if abs32(dx) > abs32(dy) {
		axes = [2]touchAxis{touchX, touchY}
	}
	for _, axis := range axes {
		d := dx
		if axis == touchY {
			d = dy
		}
		if abs32(d) <= touchSlop {
			continue
		}
		s := rt.touchScroller(t.chain, axis, -d)
		if s == nil {
			continue
		}
		rt.cancelPress()
		t.phase, t.scroll = touchScrolling, s.id
		t.pressDue, t.longDue = false, false
		// The content follows from where the finger passed the slop,
		// without a jump.
		t.lastX = t.startX + max(-touchSlop, min(dx, touchSlop))
		t.lastY = t.startY + max(-touchSlop, min(dy, touchSlop))
		rt.pointerIn = false
		rt.setHover(nil)
		rt.scrollTouch()
		return true
	}
	return false
}

// touchScroller returns the innermost container of chain that can scroll by
// d along axis, or else the innermost that scrolls along it, or nil.
func (rt *engine) touchScroller(chain []uint64, axis touchAxis, d float32) *state {
	var first *state
	for _, id := range chain {
		s := rt.states[id]
		if s == nil || scrollAxes(s)&axis == 0 {
			continue
		}
		at, end := s.scrollY, s.contentH-float64(s.h)
		if axis == touchX {
			at, end = s.scrollX, s.contentW-float64(s.w)
		}
		if d > 0 && at < end || d < 0 && at > 0 {
			return s
		}
		if first == nil {
			first = s
		}
	}
	return first
}

func (rt *engine) scrollTouch() {
	t := &rt.touch
	if s := rt.states[t.scroll]; s != nil && scrollBy(s, t.lastX-t.x, t.lastY-t.y) {
		rt.requestFrame()
	}
	t.lastX, t.lastY = t.x, t.y
}

func (rt *engine) touchUp(ev platform.SurfaceEvent) {
	t := &rt.touch
	if t.phase == touchIdle || ev.Touch != t.id {
		return
	}
	// A finger that rested flings nothing, though its lift moved a little.
	at := rt.touchTime(ev)
	rested := at-t.latest().at >= restTime
	if x, y := float32(ev.X), float32(ev.Y); x != t.x || y != t.y {
		rt.touchMove(ev)
	}
	switch t.phase {
	case touchScrolling:
		if !rested {
			vx, vy := t.velocity()
			rt.startFling(t.scroll, -vx, -vy)
		}
		rt.endTouch()
		return
	case touchWaiting:
		// A tap, but for a finger that left what it went down on.
		if target := rt.pressTarget(t.chain); t.moved && (target == nil || !slices.Contains(rt.hitChain(t.x, t.y), target.id)) {
			rt.endTouch()
			return
		}
		rt.touchPress()
	case touchPressed:
	default:
		rt.endTouch()
		return
	}
	t.phase = touchIdle
	if rt.frame <= t.unseen {
		// What reads the press as a frame builds, as a slider, sees it
		// before the release.
		t.releasing = true
		rt.requestFrame()
		return
	}
	rt.releaseTouch()
}

func (rt *engine) releaseTouch() {
	rt.touch.releasing = false
	rt.pointerUp(0, 1)
	rt.endTouch()
}

// finishTap releases the tap that waited for the frame just built.
func (rt *engine) finishTap() {
	if t := &rt.touch; t.releasing && rt.frame > t.unseen {
		rt.releaseTouch()
		rt.host.requestFrame()
	}
}

// endTouch forgets the finger, and leaves nothing hovered, as no pointer
// stays behind it.
func (rt *engine) endTouch() {
	rt.touch = touchState{chain: rt.touch.chain[:0]}
	rt.pointerIn = false
	rt.setHover(nil)
	rt.requestFrame()
}

func (rt *engine) touchCancel(ev platform.SurfaceEvent) {
	if t := &rt.touch; t.phase == touchIdle || ev.Touch != t.id {
		return
	}
	rt.cancelPress()
	if rt.dragCancel() {
		rt.dragEnd()
	}
	rt.endTouch()
}

// cancelPress lets go of the element pressed without a click.
func (rt *engine) cancelPress() {
	p := rt.pressed
	if p == nil {
		return
	}
	if p.input != nil {
		rt.deliver(p, InputEvent{Kind: InputPointerUp, Button: rt.pressButton, Mods: rt.mods, Clicks: 1})
	}
	p.pressed, p.pressPending = false, false
	p.doubleClicks, p.dragX, p.dragY = 0, 0, 0
	if p.editor != nil {
		p.editor.release()
	}
	rt.selection.dragging = false
	rt.pressed, rt.lastPress.id = nil, 0
	rt.requestFrame()
}

// touchTick presses and long-presses as their times come, as a frame builds.
func (rt *engine) touchTick(now time.Time) {
	t := &rt.touch
	if t.phase != touchWaiting && t.phase != touchPressed {
		return
	}
	if t.pressDue {
		if due := t.downAt.Add(pressDelay); now.Before(due) {
			rt.scheduleAt(due)
		} else {
			rt.touchPress()
		}
	}
	if t.longDue {
		if due := t.downAt.Add(longPressDelay); now.Before(due) {
			rt.scheduleAt(due)
		} else {
			rt.longPress()
		}
	}
}

// longPress opens the context menu under a finger holding still, or lifts
// the value of the element under it to drag.
func (rt *engine) longPress() {
	t := &rt.touch
	t.longDue = false
	menu := rt.menuTarget(t.chain)
	// What drags, as a slider, leaves the menus around it.
	if t.drags && menu != rt.pressed {
		menu = nil
	}
	if menu != nil {
		rt.cancelPress()
		t.phase, t.pressDue = touchConsumed, false
		rt.pointerX, rt.pointerY = t.startX, t.startY
		rt.menuPress(t.chain, t.startX, t.startY)
		rt.menuRelease() // for Windows, which opens menus on the release
		return
	}
	if target := rt.pressTarget(t.chain); target == nil || !dragsValue(target) {
		return
	}
	if t.phase != touchPressed {
		rt.touchPress()
	}
	s := rt.pressed
	if s == nil || !dragsValue(s) {
		return
	}
	t.dragArmed, t.scrolls = true, false
	// The value lifts where the finger holds it, without the move that
	// starts a mouse's drag.
	px, py := s.pressX, s.pressY
	s.pressX, s.pressY = rt.pointerX-s.x-dragStart, rt.pointerY-s.y
	rt.dragMove(rt.pointerX, rt.pointerY)
	s.pressX, s.pressY = px, py
	if d := rt.drag; d != nil {
		d.offX, d.offY = px, py
	}
}

// flingState is a scroll going on after the finger lifted. Its position is
// closed-form in time, and it scrolls by the difference each frame, as a
// wheel would, for a List to measure its rows on the way.
type flingState struct {
	active bool
	target uint64
	vx, vy float64 // DIPs a second at the start
	start  time.Time
	// travel is how far it went, in seconds at the starting speed.
	travel float64
}

func (rt *engine) startFling(target uint64, vx, vy float64) {
	s := rt.states[target]
	if s == nil {
		return
	}
	axes := scrollAxes(s)
	if axes&touchX == 0 {
		vx = 0
	}
	if axes&touchY == 0 {
		vy = 0
	}
	speed := math.Hypot(vx, vy)
	if speed < flingMinSpeed {
		return
	}
	if k := flingMaxSpeed / speed; k < 1 {
		vx, vy = vx*k, vy*k
	}
	rt.fling = flingState{active: true, target: target, vx: vx, vy: vy, start: rt.now()}
	rt.requestFrame()
}

func (rt *engine) stopFling() { rt.fling = flingState{} }

// advanceFling scrolls the fling's container to where it is at now.
func (rt *engine) advanceFling(now time.Time) {
	f := &rt.fling
	if !f.active {
		return
	}
	s := rt.states[f.target]
	if s == nil || rt.host.occluded() || s.track != nil && (s.track.X != float32(s.scrollX) || s.track.Y != float32(s.scrollY)) {
		// Gone, out of sight, or scrolled by the app.
		rt.stopFling()
		return
	}
	decay := math.Exp(-flingDecay * now.Sub(f.start).Seconds())
	travel := (1 - decay) / flingDecay
	d := travel - f.travel
	f.travel = travel
	if d > 0 && !scrollBy(s, float32(f.vx*d), float32(f.vy*d)) || math.Hypot(f.vx, f.vy)*decay < flingStopSpeed {
		rt.stopFling() // at the edge, or too slow to go on
		return
	}
	rt.animating = true
}

// checkFling stops a fling of a container that the frame being built moved
// elsewhere: the app, through a ScrollState, ScrollIntoView or a ListState,
// or content that got shorter.
func (rt *engine) checkFling() {
	if !rt.fling.active {
		return
	}
	s := rt.states[rt.fling.target]
	if s == nil || s.movedIn(rt.frame) || s.list != nil && s.list.req.set && !s.list.req.offset {
		rt.stopFling()
	}
}
