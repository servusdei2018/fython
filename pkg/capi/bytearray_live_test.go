//go:build cgo

package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestByteArrayLiveBufferAndResizeParity(t *testing.T) {
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()
	arena := val.GetDefaultArena()
	// Initialize the bytearray shadow type before measuring live objects.
	_Py_DecRef(val.ArenaToStub(val.NewByteArrayVal(nil)))
	h0, c0, r0 := arena.LiveCounts()

	ba := val.NewByteArrayVal([]byte("ab"))
	stub := val.ArenaToStub(ba)
	defer func() {
		_Py_DecRef(stub)
		h1, c1, r1 := arena.LiveCounts()
		if h1 != h0 || c1 != c0 || r1 != r0 {
			t.Fatalf("leak detected: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
		}
	}()

	// Writes through PyByteArray_AsString update the Go bytearray.
	p0 := PyByteArray_AsString(stub)
	if p0 == nil {
		t.Fatal("PyByteArray_AsString returned nil")
	}
	s0 := unsafe.Slice((*byte)(p0), 2)
	s0[0] = 'X'
	s0[1] = 'Y'
	if got := string(ba.AsByteArray().Data); got != "XY" {
		t.Fatalf("expected live mutation 'XY', got %q", got)
	}

	// Growing the bytearray keeps the buffer live and NUL-terminated.
	if rc := PyByteArray_Resize(stub, 5); rc != 0 {
		t.Fatalf("PyByteArray_Resize(5) failed: rc=%d", rc)
	}
	p1 := PyByteArray_AsString(stub)
	if p1 == nil {
		t.Fatal("PyByteArray_AsString after grow returned nil")
	}
	s1 := unsafe.Slice((*byte)(p1), 6)
	copy(s1[2:5], "123")
	if got := string(ba.AsByteArray().Data); got != "XY123" {
		t.Fatalf("expected 'XY123', got %q", got)
	}
	if s1[5] != 0 {
		t.Fatalf("expected trailing NUL, got %d", s1[5])
	}

	// Resizing to zero and back keeps the buffer usable for writes.
	if rc := PyByteArray_Resize(stub, 0); rc != 0 {
		t.Fatalf("PyByteArray_Resize(0) failed: rc=%d", rc)
	}
	if rc := PyByteArray_Resize(stub, 4); rc != 0 {
		t.Fatalf("PyByteArray_Resize(4) failed: rc=%d", rc)
	}
	p2 := PyByteArray_AsString(stub)
	copy(unsafe.Slice((*byte)(p2), 4), "GET ")
	if got := string(ba.AsByteArray().Data); got != "GET " {
		t.Fatalf("expected 'GET ', got %q", got)
	}
	// CPython 3.15 stores ob_size at 0x10 and ob_start at 0x28.
	obSize := *(*int64)(unsafe.Add(stub, 0x10))
	obStart := *(*unsafe.Pointer)(unsafe.Add(stub, 0x28))
	if obSize != 4 {
		t.Fatalf("expected ob_size at +0x10 == 4, got %d", obSize)
	}
	if obStart != p2 {
		t.Fatalf("expected ob_start at +0x28 (%p) == PyByteArray_AsString (%p)", obStart, p2)
	}
}
