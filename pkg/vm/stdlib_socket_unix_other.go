//go:build unix && !linux

package vm

import "github.com/servusdei2018/fython/pkg/val"

func installSocketPlatformConstants(mod *val.PyModule) {}
