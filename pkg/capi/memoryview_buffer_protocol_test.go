package capi

import (
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestMemoryViewFromObjectBufferProtocolZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	EnableGIL()
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()

	var releaseCalls atomic.Int32
	// 2x3 matrix of 8-byte elements ('O') with non-default C-contiguous strides.
	backing := make([]byte, 2*3*8)
	backing[0] = 0x42
	backing[8] = 0x99

	bufType := val.MustNewType("CustomObjectBuffer", []*val.PyType{val.ObjectType}, nil)
	bufType.Slots.TpAsBuffer = func(ctx *val.ExecContext, obj val.Value, view *val.PyBuffer, flags int) error {
		view.Obj = obj
		view.Buf = backing
		view.ReadOnly = true
		view.Format = "O"
		view.ItemSize = 8
		view.NDim = 2
		view.Shape = []int{2, 3}
		view.Strides = []int{24, 8}
		view.Suboffsets = nil
		view.Release = func() {
			releaseCalls.Add(1)
		}
		return nil
	}

	inst := val.NewInstanceOfType(bufType)
	instStub := val.ArenaToStub(inst)

	mvStub := PyMemoryView_FromObject(instStub)
	if mvStub == nil {
		t.Fatal("PyMemoryView_FromObject returned nil for buffer-protocol object")
	}
	mvVal := val.ArenaFromStub(mvStub)
	if !mvVal.IsMemoryView() {
		t.Fatalf("expected memoryview, got %v", mvVal.Kind())
	}
	mv := mvVal.AsMemoryView()
	if mv.Format != "O" {
		t.Fatalf("format = %q, want %q", mv.Format, "O")
	}
	if mv.ItemSize != 8 {
		t.Fatalf("itemsize = %d, want 8", mv.ItemSize)
	}
	if !mv.ReadOnly {
		t.Fatal("expected readonly=true")
	}
	if mv.NDim != 2 {
		t.Fatalf("ndim = %d, want 2", mv.NDim)
	}
	if got := mv.Dims(); len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Fatalf("shape = %v, want [2 3]", got)
	}
	if len(mv.Strides) != 2 || mv.Strides[0] != 24 || mv.Strides[1] != 8 {
		t.Fatalf("strides = %v, want [24 8]", mv.Strides)
	}
	if len(mv.Bytes()) != len(backing) || mv.Bytes()[0] != 0x42 || mv.Bytes()[8] != 0x99 {
		t.Fatalf("unexpected buffer contents: len=%d", len(mv.Bytes()))
	}

	// Verify PyBUF format size for 'O'.
	if sz, err := val.FormatSize("O"); err != nil || sz != 8 {
		t.Fatalf("FormatSize('O') = (%d, %v), want (8, nil)", sz, err)
	}

	// Double release must invoke the provider release hook exactly once.
	mv.ReleaseView()
	mv.ReleaseView()
	if got := releaseCalls.Load(); got != 1 {
		t.Fatalf("releaseCalls = %d, want 1", got)
	}

	ClearError()
	_Py_DecRef(mvStub)
	_Py_DecRef(instStub)

	// Non-buffer object must fail with NULL and TypeError (not panic).
	plainType := val.MustNewType("PlainNoBuffer", []*val.PyType{val.ObjectType}, nil)
	plainInst := val.NewInstanceOfType(plainType)
	plainStub := val.ArenaToStub(plainInst)
	if bad := PyMemoryView_FromObject(plainStub); bad != nil {
		_Py_DecRef(bad)
		t.Fatal("expected nil for non-buffer object")
	}
	ClearError()
	_Py_DecRef(plainStub)

	// NULL input must return nil and set error.
	if bad := PyMemoryView_FromObject(unsafe.Pointer(nil)); bad != nil {
		_Py_DecRef(bad)
		t.Fatal("expected nil for NULL input")
	}
	ClearError()

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("memoryview buffer leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
