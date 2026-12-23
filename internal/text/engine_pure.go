//go:build linux && (mygo_drm || !(amd64 || arm64))

package text

// Builds for Linux without GTK's libraries draw text in Go.
func newEngine() engine { return newGoText() }
