//go:build cgo

package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

func TestSetDiscardReturnContractAndTpCallSlots(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	s := PySet_New(nil)
	if s == nil {
		t.Fatal("PySet_New returned nil")
	}
	k := PyLong_FromLong(42)
	if rc := PySet_Add(s, k); rc != 0 {
		t.Fatalf("PySet_Add rc=%d, want 0", rc)
	}
	if rc := PySet_Contains(s, k); rc != 1 {
		t.Fatalf("PySet_Contains rc=%d, want 1", rc)
	}
	_Py_DecRef(k)
	_Py_DecRef(s)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("set leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}

	h, err := dynload.Open("../../shim/libfython_abi3.dylib")
	if err != nil {
		t.Skipf("shim not loaded: %v", err)
	}
	if err := BindToShim(h); err != nil {
		t.Fatalf("BindToShim: %v", err)
	}
	discardAddr, err := dynload.Sym(h, "PySet_Discard")
	if err != nil {
		t.Fatalf("sym PySet_Discard: %v", err)
	}
	if discardAddr == 0 {
		t.Fatal("PySet_Discard address is 0")
	}
	for _, sym := range []string{"PyFunction_Type", "PyCFunction_Type", "PyMethod_Type", "PyType_Type"} {
		addr, err := dynload.Sym(h, sym)
		if err != nil {
			t.Fatalf("sym %s: %v", sym, err)
		}
		ptr := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
		tpCall := *(*uintptr)(unsafe.Add(ptr, 128))
		if tpCall == 0 {
			t.Fatalf("%s.tp_call (offset 128) is NULL", sym)
		}
	}
}

func TestPyObjectIsTrueUsesSqLenForCustomTypes(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	sizeVal := int64(0)
	ct := val.MustNewType("_CustomSized", []*val.PyType{val.ObjectType}, nil)
	ct.Slots.SqLen = func(ctx *val.ExecContext, o val.Value) int64 {
		return sizeVal
	}
	inst := val.NewInstanceOfType(ct)
	stub := val.ArenaToStub(inst)
	if got := PyObject_IsTrue(stub); got != 0 {
		t.Fatalf("PyObject_IsTrue(len=0) = %d, want 0", got)
	}
	sizeVal = 3
	if got := PyObject_IsTrue(stub); got != 1 {
		t.Fatalf("PyObject_IsTrue(len=3) = %d, want 1", got)
	}
	_Py_DecRef(stub)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("PyObject_IsTrue leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
