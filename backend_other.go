//go:build !darwin && !(windows && (amd64 || arm64)) && !(linux && (amd64 || arm64 || arm || 386 || riscv64 || loong64))

package mygo

import (
	"github.com/egoist/mygo/internal/platform"
	"github.com/egoist/mygo/internal/unsupported"
)

func newBackend() platform.Backend { return unsupported.New() }
