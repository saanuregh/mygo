//go:build !(windows && (amd64 || arm64)) && !darwin && !linux

package text

func newEngine() engine { return &stubEngine{} }
