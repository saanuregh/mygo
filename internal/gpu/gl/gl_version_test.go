//go:build linux && (amd64 || arm64)

package gl

import "testing"

func TestParseGLVersionAndExtensions(t *testing.T) {
	versions := []struct {
		in           string
		major, minor int
		es           bool
	}{
		{"3.3 (Core Profile) Mesa 25.0.7", 3, 3, false},
		{"4.6.0 NVIDIA 565.77", 4, 6, false},
		{"4.6 (Compatibility Profile) Mesa 25.0.7", 4, 6, false},
		{"OpenGL ES 3.0 Mesa 25.0.7", 3, 0, true},
		{"OpenGL ES 3.2 NVIDIA 565.77", 3, 2, true},
		{"OpenGL ES 3.2 v1.r32p1-01eac0.0123456789abcdef", 3, 2, true},
		{"OpenGL ES 2.0 (ANGLE 2.1.0)", 2, 0, true},
		{"", 0, 0, false},
		{"Mesa", 0, 0, false},
	}
	for _, v := range versions {
		major, minor, es := parseGLVersion(v.in)
		if major != v.major || minor != v.minor || es != v.es {
			t.Errorf("parseGLVersion(%q) = %d, %d, %v; want %d, %d, %v", v.in, major, minor, es, v.major, v.minor, v.es)
		}
	}

	const list = "GL_EXT_texture_norm16 GL_EXT_blend_func_extended GL_OES_EGL_image "
	extensions := []struct {
		list, name string
		want       bool
	}{
		{list, "GL_EXT_blend_func_extended", true},
		{list, "GL_OES_EGL_image", true},
		{list, "GL_EXT_blend_func", false},
		{list, "GL_EXT_color_buffer_float", false},
		{"", "GL_EXT_blend_func_extended", false},
	}
	for _, e := range extensions {
		if got := listsExtension(e.list, e.name); got != e.want {
			t.Errorf("listsExtension(%q, %q) = %v, want %v", e.list, e.name, got, e.want)
		}
	}
}
