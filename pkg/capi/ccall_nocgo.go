//go:build !cgo

package capi

import (
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
)

const cgoCallbacksSupported = false
const hasDirectCgoCalls = false

func cCallUintptrPtr0(fn uintptr) unsafe.Pointer {
	var f func() unsafe.Pointer
	dynload.RegisterFunc(&f, fn)
	return f()
}

func cCallUintptrPtr1Void(fn uintptr, a unsafe.Pointer) {
	var f func(unsafe.Pointer)
	dynload.RegisterFunc(&f, fn)
	f(a)
}

func cCallPtr1(fn, a unsafe.Pointer) unsafe.Pointer {
	var f func(unsafe.Pointer) unsafe.Pointer
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(a)
}

func cCallPtr1Void(fn, a unsafe.Pointer) {
	var f func(unsafe.Pointer)
	dynload.RegisterFunc(&f, uintptr(fn))
	f(a)
}

func cCallPtr1I64(fn, a unsafe.Pointer) int64 {
	var f func(unsafe.Pointer) int64
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(a)
}

func cCallPtr1I32(fn, a unsafe.Pointer) int32 {
	var f func(unsafe.Pointer) int32
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(a)
}

func cCallPtr2(fn, a, b unsafe.Pointer) unsafe.Pointer {
	var f func(unsafe.Pointer, unsafe.Pointer) unsafe.Pointer
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(a, b)
}

func cCallPtr2I32(fn, a, b unsafe.Pointer) int32 {
	var f func(unsafe.Pointer, unsafe.Pointer) int32
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(a, b)
}

func cCallPtr2I32RetPtr(fn, a, b unsafe.Pointer, op int32) unsafe.Pointer {
	var f func(unsafe.Pointer, unsafe.Pointer, int32) unsafe.Pointer
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(a, b, op)
}

func cCallPtr2I32RetI32(fn, a, b unsafe.Pointer, fl int32) int32 {
	var f func(unsafe.Pointer, unsafe.Pointer, int32) int32
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(a, b, fl)
}

func cCallPtr3(fn, a, b, c unsafe.Pointer) unsafe.Pointer {
	var f func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer) unsafe.Pointer
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(a, b, c)
}

func cCallPtr3I32(fn, a, b, c unsafe.Pointer) int32 {
	var f func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer) int32
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(a, b, c)
}

func cCallPtrI64Ptr(fn, a unsafe.Pointer, idx int64) unsafe.Pointer {
	var f func(unsafe.Pointer, int64) unsafe.Pointer
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(a, idx)
}

func cCallPtrI64PtrI32(fn, a unsafe.Pointer, idx int64, v unsafe.Pointer) int32 {
	var f func(unsafe.Pointer, int64, unsafe.Pointer) int32
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(a, idx, v)
}

func cCallFastCall(fn, self, args unsafe.Pointer, nargs int64) unsafe.Pointer {
	var f func(unsafe.Pointer, unsafe.Pointer, int64) unsafe.Pointer
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(self, args, nargs)
}

func cCallFastCallKw(fn, self, args unsafe.Pointer, nargs int64, kwnames unsafe.Pointer) unsafe.Pointer {
	var f func(unsafe.Pointer, unsafe.Pointer, int64, unsafe.Pointer) unsafe.Pointer
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(self, args, nargs, kwnames)
}

func cCallPEP793Meth(fn, self, cls, args unsafe.Pointer, nargs int64, kwnames unsafe.Pointer) unsafe.Pointer {
	var f func(unsafe.Pointer, unsafe.Pointer, unsafe.Pointer, int64, unsafe.Pointer) unsafe.Pointer
	dynload.RegisterFunc(&f, uintptr(fn))
	return f(self, cls, args, nargs, kwnames)
}
