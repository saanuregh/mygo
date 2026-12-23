//go:build linux && (amd64 || arm64) && !mygo_drm

package ui

import (
	"github.com/egoist/mygo/internal/gpu/gl"
	"github.com/egoist/mygo/internal/platform"
)

// newGPURenderer returns an OpenGL renderer for a surface whose GL context
// is current and target framebuffer is bound (GtkGLArea or DRM GBM/EGL).
// Surfaces draw in memory where OpenGL does not run on a GPU.
func newGPURenderer(n platform.SurfaceNative) (gpuRenderer, error) {
	if !n.GL {
		return nil, nil
	}
	r, err := gl.New()
	if err != nil {
		return nil, err
	}
	return r, nil
}
