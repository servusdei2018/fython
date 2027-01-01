//go:build linux

package vm

import (
	"syscall"

	"github.com/servusdei2018/fython/pkg/val"
)

func installSocketPlatformConstants(mod *val.PyModule) {
	mod.Dict.Set(val.InternString("AF_PACKET"), val.Int64Val(syscall.AF_PACKET))
}
