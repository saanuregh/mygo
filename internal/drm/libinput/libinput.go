//go:build linux && (amd64 || arm64) && !mygo_drm

// Package libinput is the DRM backend's input source on libinput, loaded
// with purego. It uses libinput's path context, which takes devices one by
// one and needs no libudev binding, and watches the input directory for
// those plugged in and out.
package libinput

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/egoist/mygo/internal/drm"
)

var errNoDevices = errors.New("mygo: libinput found no usable input device")

// Values of libinput.h.
const (
	capKeyboard = 0
	capPointer  = 1
	capTouch    = 2

	eventDeviceRemoved           = 2
	eventKeyboardKey             = 300
	eventPointerMotion           = 400
	eventPointerMotionAbsolute   = 401
	eventPointerButton           = 402
	eventPointerAxis             = 403
	eventPointerScrollWheel      = 404
	eventPointerScrollFinger     = 405
	eventPointerScrollContinuous = 406
	eventTouchDown               = 500
	eventTouchUp                 = 501
	eventTouchMotion             = 502
	eventTouchCancel             = 503
	eventTouchFrame              = 504

	axisVertical    = 0
	axisHorizontal  = 1
	axisSourceWheel = 1
)

const (
	// wheelStep is the DIPs a notch of a wheel scrolls, as with evdev.
	wheelStep = 50
	// eviocgrab is _IOW('E', 0x90, int).
	eviocgrab = 1<<30 | 4<<16 | 'E'<<8 | 0x90
)

// paths are what of the file system the source reads.
type paths struct {
	// udevControl is the socket of a running udev.
	udevControl string
	inputDir    string
}

type contact struct {
	id   int
	x, y float64
}

type device struct {
	path string
	// fd is the descriptor libinput opened the device with.
	fd       int
	keyboard bool
	usable   bool
	// offset tells the contacts of this device from those of others.
	offset  int
	held    []uint32 // keys and buttons down
	touches map[int32]contact
}

type source struct {
	lib *library
	li  uintptr
	id  uintptr // by which the callbacks find the source
	dir string
	cal [6]float32
	// epfd gathers libinput's descriptor and ino, which tells of devices
	// plugged in and out.
	epfd, ino int
	paths     map[string]uintptr // the devices added
	devices   map[uintptr]*device
	added     int // devices ever, for their offsets
	// opening is the descriptor open_restricted returned last.
	opening int
	grab    bool
	grabFD  func(fd int) error
}

// Open returns the machine's input devices read through libinput, mapping
// touchscreens by cal, a libinput calibration matrix, zero for the device's
// own. It fails without a running udev, without libinput, and where
// libinput finds no device to use.
func Open(cal [6]float64) (drm.InputSource, error) {
	return open(paths{udevControl: "/run/udev/control", inputDir: "/dev/input"}, load, cal)
}

func open(p paths, load func() (*library, error), cal [6]float64) (drm.InputSource, error) {
	// Without udev, libinput waits seconds for each device's record.
	if _, err := os.Stat(p.udevControl); err != nil {
		return nil, fmt.Errorf("mygo: libinput needs udev: %w", err)
	}
	lib, err := load()
	if err != nil {
		return nil, err
	}
	s := newSource(p, lib, cal)
	if err := s.start(); err != nil {
		return nil, err
	}
	return s, nil
}

func newSource(p paths, lib *library, cal [6]float64) *source {
	s := &source{
		lib: lib, dir: p.inputDir, epfd: -1, ino: -1, opening: -1,
		paths: map[string]uintptr{}, devices: map[uintptr]*device{},
		grabFD: func(fd int) error {
			if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), eviocgrab, 1); errno != 0 {
				return errno
			}
			return nil
		},
	}
	for i, v := range cal {
		s.cal[i] = float32(v)
	}
	return s
}

// start makes the context and adds the devices there are. It closes the
// source when it fails.
func (s *source) start() (err error) {
	defer func() {
		if err != nil {
			s.Close()
		}
	}()
	s.id = register(s)
	callbacks()
	if s.li = s.lib.createContext(unsafe.Pointer(&theInterface), s.id); s.li == 0 {
		return errors.New("mygo: cannot make a libinput context")
	}
	if s.epfd, err = syscall.EpollCreate1(syscall.EPOLL_CLOEXEC); err != nil {
		return fmt.Errorf("mygo: cannot watch input: %w", err)
	}
	if err := s.watch(int(s.lib.getFD(s.li))); err != nil {
		return fmt.Errorf("mygo: cannot watch libinput: %w", err)
	}
	if err := s.watchDir(); err != nil {
		log.Printf("mygo: input devices plugged in later are not seen: %v", err)
	}
	found, _ := filepath.Glob(filepath.Join(s.dir, "event*"))
	for _, p := range found {
		s.add(p)
	}
	// The events of the devices added wait; there is nothing to tell yet.
	if err := s.Dispatch(func(drm.RawEvent) {}); err != nil {
		return err
	}
	for _, d := range s.devices {
		if d.usable {
			return nil
		}
	}
	return errNoDevices
}

func (s *source) watch(fd int) error {
	ev := syscall.EpollEvent{Events: syscall.EPOLLIN, Fd: int32(fd)}
	return syscall.EpollCtl(s.epfd, syscall.EPOLL_CTL_ADD, fd, &ev)
}

func (s *source) watchDir() error {
	ino, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return err
	}
	_, err = syscall.InotifyAddWatch(ino, s.dir, syscall.IN_CREATE|syscall.IN_ATTRIB|syscall.IN_DELETE)
	if err == nil {
		err = s.watch(ino)
	}
	if err != nil {
		syscall.Close(ino)
		return err
	}
	s.ino = ino
	return nil
}

// add gives libinput the device at path, unless it has it. One it cannot
// open yet may get its permissions a moment later (IN_ATTRIB).
func (s *source) add(path string) {
	if _, ok := s.paths[path]; ok {
		return
	}
	s.opening = -1
	dev := s.lib.addDevice(s.li, path)
	if dev == 0 {
		return
	}
	s.lib.deviceRef(dev)
	has := func(c int32) bool { return s.lib.hasCapability(dev, c) != 0 }
	d := &device{path: path, fd: s.opening, keyboard: has(capKeyboard), offset: s.added << 16, touches: map[int32]contact{}}
	d.usable = d.keyboard || has(capPointer) || has(capTouch)
	s.added++
	s.paths[path], s.devices[dev] = dev, d
	if s.cal != ([6]float32{}) && has(capTouch) && s.lib.hasMatrix(dev) != 0 {
		if status := s.lib.setMatrix(dev, &s.cal[0]); status != 0 {
			log.Printf("mygo: cannot calibrate %s: libinput status %d", path, status)
		}
	}
	s.grabDevice(d)
}

func (s *source) grabDevice(d *device) {
	if !s.grab || !d.keyboard || d.fd < 0 {
		return
	}
	if err := s.grabFD(d.fd); err != nil {
		log.Printf("mygo: cannot grab %s: %v", d.path, err)
	}
}

// GrabKeyboards keeps the keyboards from the rest of the system.
func (s *source) GrabKeyboards() {
	s.grab = true
	for _, d := range s.devices {
		s.grabDevice(d)
	}
}

// FD is readable when Dispatch has something to do.
func (s *source) FD() int { return s.epfd }

// Dispatch emits the events that arrived, without blocking.
func (s *source) Dispatch(emit func(drm.RawEvent)) error {
	var ready [2]syscall.EpollEvent
	n, err := syscall.EpollWait(s.epfd, ready[:], 0)
	if err != nil && err != syscall.EINTR {
		return err
	}
	for _, e := range ready[:max(n, 0)] {
		if int(e.Fd) == s.ino {
			s.hotplug()
		}
	}
	if rc := s.lib.dispatch(s.li); rc < 0 {
		return fmt.Errorf("mygo: libinput: %w", syscall.Errno(-rc))
	}
	for ev := s.lib.getEvent(s.li); ev != 0; ev = s.lib.getEvent(s.li) {
		s.handle(ev, emit)
		s.lib.eventDestroy(ev)
	}
	return nil
}

func (s *source) hotplug() {
	var buf [4096]byte
	for {
		n, err := syscall.Read(s.ino, buf[:])
		if err == syscall.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			return
		}
		// struct inotify_event: wd, mask, cookie, len, then the name.
		for b := buf[:n]; len(b) >= syscall.SizeofInotifyEvent; {
			mask := binary.NativeEndian.Uint32(b[4:])
			size := syscall.SizeofInotifyEvent + int(binary.NativeEndian.Uint32(b[12:]))
			if size > len(b) {
				break
			}
			name, _, _ := bytes.Cut(b[syscall.SizeofInotifyEvent:size], []byte{0})
			b = b[size:]
			if !strings.HasPrefix(string(name), "event") {
				continue
			}
			path := filepath.Join(s.dir, string(name))
			if mask&syscall.IN_DELETE == 0 {
				s.add(path)
			} else if dev, ok := s.paths[path]; ok {
				// Its state goes with the event libinput reports of it.
				delete(s.paths, path)
				s.lib.removeDevice(dev)
			}
		}
	}
}

func (s *source) handle(ev uintptr, emit func(drm.RawEvent)) {
	typ := s.lib.eventType(ev)
	dev := s.lib.eventDevice(ev)
	d := s.devices[dev]
	if d == nil {
		return
	}
	switch typ {
	case eventDeviceRemoved:
		s.removed(dev, d, emit)
	case eventKeyboardKey:
		k := s.lib.keyboardEvent(ev)
		d.press(drm.RawKey, usec(s.lib.keyboardTime(k)), s.lib.keyboardKey(k), s.lib.keyboardState(k) != 0, emit)
	case eventTouchDown, eventTouchMotion, eventTouchUp, eventTouchCancel:
		s.touch(typ, ev, d, emit)
	case eventPointerMotion, eventPointerMotionAbsolute, eventPointerButton,
		eventPointerAxis, eventPointerScrollWheel, eventPointerScrollFinger, eventPointerScrollContinuous:
		s.pointer(typ, ev, d, emit)
	}
}

func usec(t uint64) time.Duration { return time.Duration(t) * time.Microsecond }

// press reports a key or button that changed, and remembers it while down.
func (d *device) press(kind drm.RawEventKind, at time.Duration, code uint32, pressed bool, emit func(drm.RawEvent)) {
	i := slices.Index(d.held, code)
	switch {
	case pressed && i < 0:
		d.held = append(d.held, code)
	case !pressed && i >= 0:
		d.held = slices.Delete(d.held, i, i+1)
	default:
		return
	}
	emit(drm.RawEvent{Kind: kind, Time: at, Code: code, Pressed: pressed})
}

func (s *source) touch(typ int32, ev uintptr, d *device, emit func(drm.RawEvent)) {
	t := s.lib.touchEvent(ev)
	// A single-touch device has no slot: -1.
	slot := s.lib.touchSlot(t)
	c, down := d.touches[slot]
	e := drm.RawEvent{Time: usec(s.lib.touchTime(t))}
	switch typ {
	case eventTouchDown, eventTouchMotion:
		// A width of 1 transforms to the panel's 0 to 1.
		c.x, c.y = unit(s.lib.touchX(t, 1)), unit(s.lib.touchY(t, 1))
		e.Kind = drm.RawTouchMove
		if typ == eventTouchDown {
			e.Kind, c.id = drm.RawTouchDown, d.offset+int(slot)+1
		} else if !down {
			return
		}
		d.touches[slot] = c
	default:
		if !down {
			return
		}
		e.Kind = drm.RawTouchUp
		if typ == eventTouchCancel {
			e.Kind = drm.RawTouchCancel
		}
		delete(d.touches, slot)
	}
	e.TouchID, e.X, e.Y = c.id, c.x, c.y
	emit(e)
}

// unit keeps a position, which calibration may push off the panel, on it.
func unit(v float64) float64 { return min(max(v, 0), 1) }

func (s *source) pointer(typ int32, ev uintptr, d *device, emit func(drm.RawEvent)) {
	l := s.lib
	p := l.pointerEvent(ev)
	at := usec(l.pointerTime(p))
	switch typ {
	case eventPointerMotion:
		emit(drm.RawEvent{Kind: drm.RawPointerMotion, Time: at, X: l.pointerDX(p), Y: l.pointerDY(p)})
	case eventPointerMotionAbsolute:
		emit(drm.RawEvent{Kind: drm.RawPointerMotionAbs, Time: at, X: unit(l.absoluteX(p, 1)), Y: unit(l.absoluteY(p, 1))})
	case eventPointerButton:
		d.press(drm.RawPointerButton, at, l.button(p), l.buttonState(p) != 0, emit)
	default:
		s.scroll(typ, p, at, emit)
	}
}

// scroll reports scrolling: of the events of libinput 1.19 and later, which
// also sends the deprecated axis event, or of that one before.
func (s *source) scroll(typ int32, p uintptr, at time.Duration, emit func(drm.RawEvent)) {
	l := s.lib
	var value func(uintptr, int32) float64
	wheel := false
	switch {
	case l.scrollValue == nil:
		if typ != eventPointerAxis {
			return
		}
		// A wheel counts notches, which are turned into 120ths.
		if wheel = l.axisSource(p) == axisSourceWheel; wheel {
			value = func(p uintptr, a int32) float64 { return 120 * l.axisDiscrete(p, a) }
		} else {
			value = l.axisValue
		}
	case typ == eventPointerAxis:
		return
	case typ == eventPointerScrollWheel:
		value, wheel = l.scrollValue120, true
	default:
		value = l.scrollValue
	}
	axis := func(a int32) float64 {
		if l.hasAxis(p, a) == 0 {
			return 0
		}
		return value(p, a)
	}
	e := drm.RawEvent{Kind: drm.RawPointerScroll, Time: at, X: axis(axisHorizontal), Y: axis(axisVertical), Precise: true}
	// A finger's last event scrolls by nothing.
	if e.X == 0 && e.Y == 0 {
		return
	}
	if wheel {
		e.Precise = int(e.X)%120 != 0 || int(e.Y)%120 != 0
		e.X, e.Y = e.X/120*wheelStep, e.Y/120*wheelStep
	}
	emit(e)
}

// removed cancels the contacts of a device gone, lets go of its keys and
// forgets it.
func (s *source) removed(dev uintptr, d *device, emit func(drm.RawEvent)) {
	var now syscall.Timespec
	// CLOCK_MONOTONIC, the clock of libinput's events.
	syscall.Syscall(syscall.SYS_CLOCK_GETTIME, 1, uintptr(unsafe.Pointer(&now)), 0)
	at := time.Duration(now.Nano())
	for _, c := range d.touches {
		emit(drm.RawEvent{Kind: drm.RawTouchCancel, Time: at, TouchID: c.id, X: c.x, Y: c.y})
	}
	for _, code := range slices.Clone(d.held) {
		kind := drm.RawKey
		if code >= 0x110 && code < 0x120 { // BTN_LEFT to the last mouse button
			kind = drm.RawPointerButton
		}
		d.press(kind, at, code, false, emit)
	}
	delete(s.devices, dev)
	if s.paths[d.path] == dev {
		delete(s.paths, d.path)
	}
	s.lib.deviceUnref(dev)
}

// Close lets go of the devices. It may be called again.
func (s *source) Close() {
	for dev := range s.devices {
		s.lib.deviceUnref(dev)
	}
	clear(s.devices)
	clear(s.paths)
	if s.li != 0 {
		s.lib.unref(s.li) // which closes the devices through the callback
		s.li = 0
	}
	unregister(s.id)
	for _, fd := range []*int{&s.ino, &s.epfd} {
		if *fd >= 0 {
			syscall.Close(*fd)
			*fd = -1
		}
	}
}
