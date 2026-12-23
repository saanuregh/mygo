//go:build linux && (amd64 || arm64) && !mygo_drm

package mygo

import (
	"fmt"
	"os"
	"sync/atomic"
	"syscall"

	"github.com/egoist/mygo/internal/drm"
	"github.com/egoist/mygo/internal/drm/gbm"
	"github.com/egoist/mygo/internal/drm/libinput"
	"github.com/egoist/mygo/internal/linux"
	"github.com/egoist/mygo/internal/platform"
)

// linuxBackend defers choosing between GTK and direct DRM/KMS until Init so
// pre-Run calls (such as isMainThread, App.Name, Theme.SetSource, or
// App.SetLinuxDisplay) never freeze the backend before options are applied.
type linuxBackend struct {
	platform.Backend // main thread only
	initial          platform.Backend
	active           atomic.Pointer[platform.Backend]
}

func newBackend() platform.Backend {
	gtk := linux.New()
	return &linuxBackend{Backend: gtk, initial: gtk}
}

func (b *linuxBackend) Init(h platform.AppHandler, opts platform.AppOptions) error {
	d, err := opts.LinuxDisplay.WithEnv(os.Getenv)
	if err != nil {
		return err
	}
	opts.LinuxDisplay = d
	autoDRM := d.Backend == platform.LinuxAuto && !hasDisplayServer(os.Getenv, os.Stat)
	if d.Backend == platform.LinuxDRM || autoDRM {
		b.Backend = drm.New(drm.Drivers{
			Libinput: libinput.Open,
			GPU:      gbm.Open,
		})
	}
	if err := b.Backend.Init(h, opts); err != nil {
		if autoDRM {
			return fmt.Errorf("mygo: no display server found, and DRM/KMS failed: %w", err)
		}
		return err
	}
	chosen := b.Backend
	b.active.Store(&chosen)
	return nil
}

func (b *linuxBackend) IsMainThread() bool {
	return syscall.Gettid() == syscall.Getpid()
}

func (b *linuxBackend) Signal() {
	if p := b.active.Load(); p != nil {
		(*p).Signal()
	}
}

func (b *linuxBackend) Wake() {
	if p := b.active.Load(); p != nil {
		(*p).Wake()
	}
}

func (b *linuxBackend) App() platform.AppController {
	if p := b.active.Load(); p != nil {
		return (*p).App()
	}
	return b.initial.App()
}

func (b *linuxBackend) BeforeExit() {
	if e, ok := b.Backend.(platform.Exiter); ok {
		e.BeforeExit()
	}
}
