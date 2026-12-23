package ui

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/internal/platform"
)

// touchClock sends touches at a clock the test moves.
type touchClock struct {
	*Tester
	now time.Time
}

func newTouchClock(view func(c *context), w, h int) *touchClock {
	tt := &touchClock{now: time.Unix(1000, 0)}
	tt.Tester = coreNewTester(view, w, h)
	tt.rt.clock = func() time.Time { return tt.now }
	tt.Frame()
	return tt
}

func (t *touchClock) pass(d time.Duration) {
	t.now = t.now.Add(d)
	t.Frame()
}

func (t *touchClock) touch(kind platform.SurfaceEventKind, id int, x, y float32) {
	t.send(platform.SurfaceEvent{Kind: kind, Touch: id, X: float64(x), Y: float64(y), Time: time.Duration(t.now.UnixNano())})
}

func (t *touchClock) down(x, y float32)   { t.touch(platform.TouchDown, 1, x, y) }
func (t *touchClock) move(x, y float32)   { t.touch(platform.TouchMove, 1, x, y) }
func (t *touchClock) up(x, y float32)     { t.touch(platform.TouchUp, 1, x, y) }
func (t *touchClock) cancel(x, y float32) { t.touch(platform.TouchCancel, 1, x, y) }

// touchPage is a scroller of 40 rows of 40 DIPs, the first five buttons.
type touchPage struct {
	scroll  ScrollState
	clicked [40]int
}

func (p *touchPage) view(c *context) {
	coreScroll(c).Grow(1).TrackScroll(&p.scroll).Children(func() {
		for i := range p.clicked {
			b := coreButtonBase(c).Height(40).Label(rowName(i))
			if b.Clicked() {
				p.clicked[i]++
			}
		}
	})
}

func rowName(i int) string { return "row" + itoa(i) }

func TestTouchTapAndScroll(t *testing.T) {
	var p touchPage
	tt := newTouchClock(p.view, 200, 300)

	// A tap clicks, though no frame came between the touch and its lift.
	tt.down(50, 60)
	tt.up(50, 60)
	if p.clicked[1] != 1 {
		t.Fatalf("a tap clicked row 1 %d times", p.clicked[1])
	}

	// A press shows after 100 ms, not at once.
	tt.down(50, 60)
	if tt.rt.pressed != nil {
		t.Fatal("pressed at once inside a scroller")
	}
	tt.pass(110 * time.Millisecond)
	if tt.rt.pressed == nil {
		t.Fatal("not pressed after 100 ms")
	}
	tt.up(50, 60)
	if p.clicked[1] != 2 || tt.rt.pressed != nil {
		t.Fatalf("after a held tap: %d clicks, pressed %v", p.clicked[1], tt.rt.pressed)
	}

	// Moves within the slop keep the tap.
	tt.down(50, 60)
	tt.move(55, 66)
	tt.up(55, 66)
	if p.clicked[1] != 3 || p.scroll.Y != 0 {
		t.Fatalf("a tap moving 6 DIPs: %d clicks, scrolled %v", p.clicked[1], p.scroll.Y)
	}

	// Past the slop it scrolls, following the finger from where it passed
	// it, and clicks nothing, also once pressed.
	tt.down(50, 200)
	tt.pass(150 * time.Millisecond)
	if tt.rt.pressed == nil {
		t.Fatal("not pressed")
	}
	tt.move(50, 180)
	if tt.rt.pressed != nil {
		t.Error("still pressed while scrolling")
	}
	if p.scroll.Y != 12 {
		t.Errorf("moved 20 up: scrolled %v, want 12", p.scroll.Y)
	}
	tt.move(50, 150)
	if p.scroll.Y != 42 {
		t.Errorf("moved 50 up: scrolled %v, want 42", p.scroll.Y)
	}
	tt.pass(time.Second)
	tt.up(50, 150)
	if p.clicked != [40]int{1: 3} {
		t.Errorf("scrolling clicked: %v", p.clicked)
	}
	if p.scroll.Y != 42 {
		t.Errorf("a finger resting before lifting flung: %v", p.scroll.Y)
	}

	// A second finger is ignored.
	tt.down(50, 20)
	tt.touch(platform.TouchDown, 2, 50, 200)
	tt.touch(platform.TouchMove, 2, 50, 100)
	tt.touch(platform.TouchUp, 2, 50, 100)
	if p.scroll.Y != 42 {
		t.Errorf("a second finger scrolled: %v", p.scroll.Y)
	}
	tt.up(50, 20)
	if p.clicked[1] != 4 {
		t.Errorf("the first finger's tap: %v", p.clicked)
	}

	// Cancel clicks nothing.
	tt.down(50, 20)
	tt.pass(150 * time.Millisecond)
	tt.cancel(50, 20)
	if p.clicked != [40]int{1: 4} || tt.rt.pressed != nil {
		t.Errorf("a canceled touch: %v, pressed %v", p.clicked, tt.rt.pressed)
	}
}

// flick touches at (50, y) and moves up by step every 10 ms, n times.
func (t *touchClock) flick(y, step float32, n int) float32 {
	t.down(50, y)
	for range n {
		t.now = t.now.Add(10 * time.Millisecond)
		y -= step
		t.move(50, y)
	}
	t.up(50, y)
	return y
}

func TestTouchFlingAndCatch(t *testing.T) {
	var p touchPage
	tt := newTouchClock(p.view, 200, 300)

	// 10 DIPs every 10 ms: 1000 DIP/s, which decays by half every 0.35 s.
	tt.flick(250, 10, 6)
	if p.scroll.Y != 52 {
		t.Fatalf("dragged 60: scrolled %v", p.scroll.Y)
	}
	tt.pass(500 * time.Millisecond)
	want := 52 + 1000.0/2*(1-math.Exp(-2*0.5))
	if d := float64(p.scroll.Y) - want; math.Abs(d) > 1 {
		t.Fatalf("0.5 s into the fling: %v, want %v", p.scroll.Y, want)
	}

	// Touching catches it: lifting clicks nothing, and it stays.
	at := p.scroll.Y
	tt.down(50, 100)
	tt.pass(200 * time.Millisecond)
	tt.up(50, 100)
	tt.pass(time.Second)
	if p.scroll.Y != at || p.clicked != [40]int{} {
		t.Fatalf("caught at %v: now %v, clicks %v", at, p.scroll.Y, p.clicked)
	}

	// A catch that drags scrolls.
	tt.flick(250, 10, 6)
	at = p.scroll.Y
	tt.down(50, 100)
	tt.move(50, 130)
	if p.scroll.Y != at-22 {
		t.Errorf("caught and dragged down 30: %v, from %v", p.scroll.Y, at)
	}
	tt.pass(time.Second)
	tt.up(50, 130)

	// It stops at the edge.
	tt.flick(280, 40, 6)
	for range 200 {
		tt.pass(16 * time.Millisecond)
	}
	if max := float32(40*40 - 300); p.scroll.Y != max {
		t.Errorf("flung to the end: %v, want %v", p.scroll.Y, max)
	}
	if tt.rt.fling.active {
		t.Error("flings on at the edge")
	}

	// The app setting the offset stops it.
	tt.flick(50, -10, 6)
	if !tt.rt.fling.active {
		t.Fatal("no fling")
	}
	p.scroll.Y = 100
	tt.pass(16 * time.Millisecond)
	tt.pass(16 * time.Millisecond)
	if p.scroll.Y != 100 || tt.rt.fling.active {
		t.Errorf("the app scrolled to 100: %v, flinging %v", p.scroll.Y, tt.rt.fling.active)
	}

	// So do the wheel, and a window out of sight.
	tt.flick(250, 10, 6)
	tt.Scroll(50, 100, 0, 5)
	if tt.rt.fling.active {
		t.Error("flings on after the wheel")
	}
	tt.flick(250, 10, 6)
	tt.h.hidden = true
	tt.pass(16 * time.Millisecond)
	if tt.rt.fling.active {
		t.Error("flings on out of sight")
	}
}

func TestTouchListFling(t *testing.T) {
	var s ListState
	var clicks int
	tt := newTouchClock(func(c *context) {
		coreList(c, &s, 10000, func(i int) {
			b := coreButtonBase(c).Height(varied(i)).Children(func() { coreTextf(c, "Row %d", i) })
			if b.Clicked() {
				clicks++
			}
		}).Grow(1)
	}, 300, 400)

	tt.flick(380, 30, 8)
	st := listStateOf(&s)
	last := st.scrollY
	if last <= 0 {
		t.Fatalf("dragging did not scroll the list: %v", last)
	}
	moved := 0.0
	for range 400 {
		r, ok := rowBox(tt.Tester, &s, s.first)
		first := s.first
		tt.pass(16 * time.Millisecond)
		checkRows(t, tt.Tester, &s, 0, 0, 400)
		if now, ok2 := rowBox(tt.Tester, &s, first); ok && ok2 {
			// Rows move up by no more than the fling does in a frame, though
			// rows measured on the way change the content's height.
			d := float64(r.Y - now.Y)
			if d < -0.01 || d > 3000*0.016+1 {
				t.Fatalf("row %d moved %v in a frame", first, d)
			}
			moved += d
		}
	}
	// 3000 DIP/s with k = 2 goes some 1500 DIPs.
	if tt.rt.fling.active || moved < 1000 || moved > 1600 {
		t.Errorf("moved %v, still flinging %v", moved, tt.rt.fling.active)
	}
	if clicks != 0 {
		t.Errorf("flinging clicked %d rows", clicks)
	}
}

// sliderPage is sliders of 0 to 100 in a scroller: one across, at y 0, and
// below it one going up, 100 DIPs high, and filler.
type sliderPage struct {
	scroll      ScrollState
	across, up  float64
	low, high   float64
	noScroll    bool
	acrossStuck int
}

func (p *sliderPage) view(c *context) {
	body := func() {
		coreSliderBase(c, &p.across, 0, 100).Size(200, 40).Shrink(0).Label("across")
		coreSliderBase(c, &p.up, 0, 100).Vertical().Size(40, 100).Shrink(0).Label("up")
		coreRangeSlider(c, &p.low, &p.high, 0, 100, 0).Size(200, 40).Shrink(0).Label("range")
		coreBox(c).Height(600).Shrink(0)
	}
	if p.noScroll {
		coreColumn(c).Children(body)
		return
	}
	coreScroll(c).Grow(1).TrackScroll(&p.scroll).Children(body)
}

func TestTouchSliderCrossAxisAndTap(t *testing.T) {
	p := &sliderPage{across: 10, high: 100}
	tt := newTouchClock(p.view, 300, 300)

	// Waiting for the direction, past the press timer.
	tt.down(100, 20)
	tt.pass(150 * time.Millisecond)
	if p.across != 10 || tt.rt.pressed != nil {
		t.Fatalf("the slider took a resting touch: %v", p.across)
	}
	// Along the scroll: it scrolls, and leaves the slider.
	tt.move(102, -10)
	if p.across != 10 || p.scroll.Y != 22 {
		t.Fatalf("scrolling over a slider: %v, scrolled %v", p.across, p.scroll.Y)
	}
	tt.pass(time.Second)
	tt.up(102, -10)
	p.scroll.Y = 0
	tt.Frame()

	// Across the scroll: the slider drags.
	tt.down(100, 20)
	tt.move(120, 23)
	if math.Round(p.across) != 60 || p.scroll.Y != 0 {
		t.Fatalf("dragged to 120: %v, scrolled %v", p.across, p.scroll.Y)
	}
	tt.move(150, 100)
	if math.Round(p.across) != 75 || p.scroll.Y != 0 {
		t.Fatalf("dragged on to 150: %v, scrolled %v", p.across, p.scroll.Y)
	}
	tt.up(150, 100)

	// A tap sets the value.
	tt.down(40, 20)
	tt.up(40, 20)
	if math.Round(p.across) != 20 || tt.rt.pressed != nil {
		t.Fatalf("a tap at 40: %v, pressed %v", p.across, tt.rt.pressed)
	}

	// So do the knobs of a range slider.
	r, _ := tt.Find("range")
	y := r.Y + r.H/2
	tt.down(r.X+40, y)
	tt.up(r.X+40, y)
	if p.low < 15 || p.low > 25 {
		t.Errorf("a tap on a range slider: low %v", p.low)
	}
}

func TestTouchSliderSameAxisImmediate(t *testing.T) {
	p := &sliderPage{high: 100}
	tt := newTouchClock(p.view, 300, 300)
	r, _ := tt.Find("up")
	tt.down(r.X+20, r.Y+50)
	if p.up != 50 || tt.rt.pressed == nil {
		t.Fatalf("a slider going up in a scroller going down takes the touch at once: %v", p.up)
	}
	tt.move(r.X+20, r.Y+25)
	if p.up != 75 || p.scroll.Y != 0 {
		t.Fatalf("dragged up: %v, scrolled %v", p.up, p.scroll.Y)
	}
	tt.up(r.X+20, r.Y+25)

	// Without a scroller around, one across does too.
	p.noScroll = true
	tt.Frame()
	tt.down(100, 20)
	if p.across != 50 {
		t.Fatalf("a slider with no scroller around it: %v", p.across)
	}
	tt.up(100, 20)
}

func TestTouchNoStickyHover(t *testing.T) {
	var hovered, pressed bool
	clicks := 0
	tt := newTouchClock(func(c *context) {
		b := coreButtonBase(c).Size(100, 40)
		hovered, pressed = b.Hovered(), b.Pressed()
		if b.Clicked() {
			clicks++
		}
	}, 300, 300)
	tt.down(20, 20)
	if !pressed || !hovered {
		t.Fatalf("outside a scroller a touch presses at once: pressed %v, hovered %v", pressed, hovered)
	}
	tt.up(20, 20)
	if clicks != 1 || hovered || pressed || len(tt.rt.hover) != 0 || tt.rt.pointerIn {
		t.Errorf("after the tap: %d clicks, hovered %v, pressed %v", clicks, hovered, pressed)
	}
	tt.down(20, 20)
	tt.move(200, 200)
	tt.up(200, 200)
	if clicks != 1 || hovered {
		t.Errorf("lifted outside: %d clicks, hovered %v", clicks, hovered)
	}
}

func TestTouchLongPressAndDrag(t *testing.T) {
	var dropped string
	clicks := 0
	var scroll ScrollState
	tt := newTouchClock(func(c *context) {
		coreScroll(c).Grow(1).TrackScroll(&scroll).Children(func() {
			src := coreButtonBase(c).Height(40).Shrink(0).Label("card").Drag("card")
			if src.Clicked() {
				clicks++
			}
			bin := coreBox(c).Height(100).Shrink(0).Label("bin")
			if v, ok := coreDrop[string](bin); ok {
				dropped = v
			}
			coreBox(c).Height(600).Shrink(0)
		})
	}, 200, 300)

	// A quick swipe over a source scrolls.
	tt.down(50, 20)
	tt.move(50, -20)
	tt.up(50, -20)
	if scroll.Y == 0 || tt.rt.drag != nil {
		t.Fatalf("scrolled %v", scroll.Y)
	}
	tt.pass(5 * time.Second)
	scroll.Y = 0
	tt.Frame()

	// Held 500 ms, it drags.
	tt.down(50, 20)
	tt.pass(510 * time.Millisecond)
	if tt.rt.drag == nil {
		t.Fatal("no drag after a long press")
	}
	tt.move(50, 100)
	tt.up(50, 100)
	if dropped != "card" || clicks != 0 || scroll.Y != 0 {
		t.Errorf("dropped %q, clicked %d, scrolled %v", dropped, clicks, scroll.Y)
	}

	// A tap still clicks.
	tt.down(50, 20)
	tt.up(50, 20)
	if clicks != 1 {
		t.Errorf("tapped: %d clicks", clicks)
	}
}

func TestTouchLongPressMenu(t *testing.T) {
	var opened string
	var p struct{ value float64 }
	tt := newTouchClock(func(c *context) {
		card := coreColumn(c).Size(200, 200)
		card.ContextMenu(func(m *Menu) { m.Item("Card") })
		card.Children(func() {
			coreButtonBase(c).Size(200, 40).Label("button")
			coreSliderBase(c, &p.value, 0, 100).Size(200, 40).Label("slider")
		})
	}, 300, 300)
	for _, label := range []string{"button", "slider"} {
		r, _ := tt.Find(label)
		tt.down(r.X+50, r.Y+20)
		tt.pass(600 * time.Millisecond)
		tt.up(r.X+50, r.Y+20)
		if tt.Menu() != nil {
			opened += label
		}
		tt.CloseMenu()
	}
	// A button leaves the long press to the menu around it; a slider, which
	// the finger drags, does not.
	if opened != "button" {
		t.Errorf("the card's menu opened on %q", opened)
	}
}

func TestTouchRestedLiftThatJitters(t *testing.T) {
	var p touchPage
	tt := newTouchClock(p.view, 200, 300)
	tt.down(50, 250)
	tt.now = tt.now.Add(10 * time.Millisecond)
	tt.move(50, 200)
	tt.now = tt.now.Add(60 * time.Millisecond)
	tt.up(50, 199)
	if tt.rt.fling.active || p.scroll.Y != 43 {
		t.Errorf("flinging %v, scrolled %v", tt.rt.fling.active, p.scroll.Y)
	}
}

func TestTouchHandleInput(t *testing.T) {
	var got []InputKind
	take := true
	var scroll ScrollState
	tt := newTouchClock(func(c *context) {
		coreScroll(c).Grow(1).TrackScroll(&scroll).Children(func() {
			coreBox(c).Height(100).Shrink(0).HandleInput(func(ev InputEvent) bool {
				if ev.Kind == InputPointerDown || ev.Kind == InputPointerUp {
					got = append(got, ev.Kind)
				}
				return take
			})
			coreBox(c).Height(600).Shrink(0)
		})
	}, 200, 300)
	tt.down(50, 50)
	if len(got) != 1 {
		t.Fatalf("an element taking the press gets it at once: %v", got)
	}
	tt.move(50, 10)
	tt.up(50, 10)
	if len(got) != 2 || scroll.Y != 0 {
		t.Errorf("got %v, scrolled %v", got, scroll.Y)
	}
	// One leaving it scrolls.
	got, take = nil, false
	tt.down(50, 50)
	tt.pass(150 * time.Millisecond)
	tt.move(50, 10)
	tt.up(50, 10)
	if len(got) != 1 || scroll.Y == 0 {
		t.Errorf("leaving the press: got %v, scrolled %v", got, scroll.Y)
	}
}

func TestTesterTouchHelpers(t *testing.T) {
	var p touchPage
	tt := coreNewTester(p.view, 200, 300)
	if err := tt.Tap("row2"); err != nil {
		t.Fatal(err)
	}
	tt.TapAt(50, 20)
	if p.clicked != [40]int{0: 1, 2: 1} {
		t.Fatalf("taps: %v", p.clicked)
	}
	tt.Swipe(50, 250, 50, 150, 200*time.Millisecond)
	// 100 DIPs, less the slop, and a fling from 500 DIP/s that ran out.
	if p.scroll.Y < 300 || p.scroll.Y > 345 || tt.rt.fling.active {
		t.Errorf("swiped: %v, flinging %v", p.scroll.Y, tt.rt.fling.active)
	}
	if err := tt.LongPress("row12"); err != nil {
		t.Fatal(err)
	}
	if p.clicked[12] != 1 {
		t.Errorf("a long press on a plain button clicks it: %v", p.clicked)
	}
	if err := tt.Tap("missing"); err == nil {
		t.Error("tapped what does not show")
	}
}
