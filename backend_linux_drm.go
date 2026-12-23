//go:build linux && (arm || 386 || riscv64 || loong64 || (mygo_drm && (amd64 || arm64)))

package mygo

import (
	"github.com/egoist/mygo/internal/drm"
	"github.com/egoist/mygo/internal/platform"
)

func newBackend() platform.Backend { return drm.New(drm.Drivers{}) }
