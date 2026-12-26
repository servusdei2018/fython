package capi

import (
	"errors"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestContextBridgeInvariantsZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	orig := val.ContextBridgeHooks
	t.Cleanup(func() { val.ContextBridgeHooks = orig })

	ctxType := val.MustNewType("_TestCtx", []*val.PyType{val.ObjectType}, nil)
	type testCtxObj struct {
		hdr     val.ObjectHeader
		entered bool
		prev    *testCtxObj
	}
	var cur *testCtxObj
	mkCtx := func() val.Value {
		o := &testCtxObj{hdr: val.ObjectHeader{Kind: val.KindNative, Type: ctxType}}
		return val.ObjectVal(&o.hdr)
	}
	val.ContextBridgeHooks.CopyCurrent = func(_ *val.ExecContext) val.Value {
		return mkCtx()
	}
	val.ContextBridgeHooks.Enter = func(_ *val.ExecContext, cobj val.Value) error {
		if cobj.Type() != ctxType {
			return errors.New("context object expected")
		}
		o := (*testCtxObj)(unsafe.Pointer(cobj.HeaderPtr()))
		if o.entered {
			return errors.New("already entered")
		}
		o.prev = cur
		cur = o
		o.entered = true
		return nil
	}
	val.ContextBridgeHooks.Exit = func(_ *val.ExecContext, cobj val.Value) error {
		if cobj.Type() != ctxType {
			return errors.New("context object expected")
		}
		o := (*testCtxObj)(unsafe.Pointer(cobj.HeaderPtr()))
		if !o.entered || cur != o {
			return errors.New("mismatched exit")
		}
		cur = o.prev
		o.prev = nil
		o.entered = false
		return nil
	}

	var execCtx val.ExecContext
	prev, outer := enterGIL(&execCtx)
	beforeH, beforeC, beforeR := arena.LiveCounts()
	// CopyCurrent returns owned stub.
	s1 := PyContext_CopyCurrent()
	if s1 == nil {
		t.Fatal("PyContext_CopyCurrent returned nil")
	}
	s2 := PyContext_CopyCurrent()
	if s2 == nil {
		t.Fatal("PyContext_CopyCurrent(2) returned nil")
	}

	// Null / type checks.
	if PyContext_Enter(nil) != -1 {
		t.Fatal("expected Enter(nil) to fail")
	}
	PyErr_Clear()
	if PyContext_Exit(nil) != -1 {
		t.Fatal("expected Exit(nil) to fail")
	}
	PyErr_Clear()
	// Exit before Enter must fail.
	if PyContext_Exit(s1) != -1 {
		t.Fatal("expected Exit before Enter to fail")
	}
	PyErr_Clear()
	// Nested enter/exit happy path + duplicate enter + out-of-order exit.
	if PyContext_Enter(s1) != 0 {
		t.Fatal("Enter(s1) failed")
	}
	if PyContext_Enter(s1) != -1 {
		t.Fatal("re-entering already-entered s1 must fail")
	}
	PyErr_Clear()
	if PyContext_Enter(s2) != 0 {
		t.Fatal("nested Enter(s2) failed")
	}
	if PyContext_Exit(s1) != -1 {
		t.Fatal("out-of-order Exit(s1) must fail")
	}
	PyErr_Clear()
	if PyContext_Exit(s2) != 0 {
		t.Fatal("Exit(s2) failed")
	}
	if PyContext_Exit(s1) != 0 {
		t.Fatal("Exit(s1) failed")
	}
	_Py_DecRef(s1)
	_Py_DecRef(s2)
	leaveGIL(prev, outer)
	afterH, afterC, afterR := arena.LiveCounts()
	if afterH != beforeH || afterC != beforeC || afterR != beforeR {
		t.Fatalf("context bridge leaked shadow counts: before=(%d,%d,%d) after=(%d,%d,%d)", beforeH, beforeC, beforeR, afterH, afterC, afterR)
	}
}

func TestMemoryViewGetContiguousAndPEP3118Strides(t *testing.T) {
	arena := val.GetDefaultArena()
	var execCtx val.ExecContext
	prev, outer := enterGIL(&execCtx)
	beforeH, beforeC, beforeR := arena.LiveCounts()

	raw := val.NewBytesVal([]byte("abcdef"))
	bStub := val.ArenaToStub(raw)
	if PyMemoryView_GetContiguous(bStub, 0x200, 'C') != nil {
		t.Fatal("expected writable contiguous view on immutable bytes to fail")
	}
	PyErr_Clear()
	mvStub := PyMemoryView_GetContiguous(bStub, 0x100, 'C')
	if mvStub == nil {
		t.Fatal("PyMemoryView_GetContiguous(bytes, READ) returned nil")
	}
	_Py_DecRef(mvStub)
	_Py_DecRef(bStub)
	leaveGIL(prev, outer)

	// Multi-dimensional C-order & F-order stride computation and contiguity check.
	shape := [3]int64{2, 3, 4}
	var cStrides, fStrides [3]int64
	PyBuffer_FillContiguousStrides(3, unsafe.Pointer(&shape[0]), unsafe.Pointer(&cStrides[0]), 8, 'C')
	if cStrides != [3]int64{96, 32, 8} {
		t.Fatalf("unexpected C strides: %v", cStrides)
	}
	PyBuffer_FillContiguousStrides(3, unsafe.Pointer(&shape[0]), unsafe.Pointer(&fStrides[0]), 8, 'F')
	if fStrides != [3]int64{8, 16, 48} {
		t.Fatalf("unexpected F strides: %v", fStrides)
	}
	// Construct Py_buffer (80 bytes) and check C vs F vs non-contiguous.
	var cBuf [80]byte
	*(*int64)(unsafe.Add(unsafe.Pointer(&cBuf[0]), 24)) = 8
	*(*int32)(unsafe.Add(unsafe.Pointer(&cBuf[0]), 36)) = 3
	*(*unsafe.Pointer)(unsafe.Add(unsafe.Pointer(&cBuf[0]), 48)) = unsafe.Pointer(&shape[0])
	*(*unsafe.Pointer)(unsafe.Add(unsafe.Pointer(&cBuf[0]), 56)) = unsafe.Pointer(&cStrides[0])
	if PyBuffer_IsContiguous(unsafe.Pointer(&cBuf[0]), 'C') != 1 {
		t.Fatal("expected C strides to report C-contiguous")
	}
	if PyBuffer_IsContiguous(unsafe.Pointer(&cBuf[0]), 'F') != 0 {
		t.Fatal("expected C strides to not report F-contiguous")
	}
	*(*unsafe.Pointer)(unsafe.Add(unsafe.Pointer(&cBuf[0]), 56)) = unsafe.Pointer(&fStrides[0])
	if PyBuffer_IsContiguous(unsafe.Pointer(&cBuf[0]), 'F') != 1 {
		t.Fatal("expected F strides to report F-contiguous")
	}
	afterH, afterC, afterR := arena.LiveCounts()
	if afterH != beforeH || afterC != beforeC || afterR != beforeR {
		t.Fatalf("PEP 3118 test leaked shadow counts: before=(%d,%d,%d) after=(%d,%d,%d)", beforeH, beforeC, beforeR, afterH, afterC, afterR)
	}
}
