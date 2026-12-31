package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestPyBufferIsContiguousZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	beforeH, beforeC, beforeR := arena.LiveCounts()

	if PyBuffer_IsContiguous(nil, 'C') != 0 {
		t.Fatal("nil view should not be contiguous")
	}

	var view [10]uint64
	vPtr := unsafe.Pointer(&view[0])

	// PyBUF_SIMPLE: ndim=1, itemsize=1, shape=nil, strides=nil, suboffsets=nil.
	*(*int64)(unsafe.Add(vPtr, 24)) = 1 // itemsize
	*(*int32)(unsafe.Add(vPtr, 36)) = 1 // ndim
	for _, order := range []byte{'C', 'c', 'A', 'a', 'F', 'f'} {
		if got := PyBuffer_IsContiguous(vPtr, order); got != 1 {
			t.Fatalf("PyBUF_SIMPLE order=%q: got %d, want 1", order, got)
		}
	}

	// ndim=2 with strides=nil: contiguous for C/A, not F.
	*(*int32)(unsafe.Add(vPtr, 36)) = 2
	for _, order := range []byte{'C', 'A'} {
		if got := PyBuffer_IsContiguous(vPtr, order); got != 1 {
			t.Fatalf("strides=nil ndim=2 order=%q: got %d, want 1", order, got)
		}
	}
	if got := PyBuffer_IsContiguous(vPtr, 'F'); got != 0 {
		t.Fatalf("strides=nil ndim=2 order='F': got %d, want 0", got)
	}

	// suboffsets != nil must never be considered contiguous.
	sub := int64(-1)
	*(*unsafe.Pointer)(unsafe.Add(vPtr, 64)) = unsafe.Pointer(&sub)
	for _, order := range []byte{'C', 'A', 'F'} {
		if got := PyBuffer_IsContiguous(vPtr, order); got != 0 {
			t.Fatalf("suboffsets!=nil order=%q: got %d, want 0", order, got)
		}
	}

	afterH, afterC, afterR := arena.LiveCounts()
	if afterH != beforeH || afterC != beforeC || afterR != beforeR {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", beforeH, beforeC, beforeR, afterH, afterC, afterR)
	}
}
