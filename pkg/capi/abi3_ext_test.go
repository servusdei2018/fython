package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestCompactUnicodeNewAndRoundTrip(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal()) // initialize immortal singletons first
	h0, c0, r0 := arena.LiveCounts()

	// ASCII (maxchar 127): payload at +0x28, 1 byte per codepoint.
	asc := PyUnicode_New(5, 127)
	if asc == nil {
		t.Fatal("PyUnicode_New ASCII returned nil")
	}
	for i, ch := range []byte("hello") {
		*(*byte)(unsafe.Add(asc, 0x28+i)) = ch
	}
	if got := val.ArenaFromStub(asc).AsString(); got != "hello" {
		t.Fatalf("ASCII got %q, want %q", got, "hello")
	}
	_Py_DecRef(asc)

	// UCS1 Latin-1 (maxchar 255): payload at +0x38, 1 byte per codepoint.
	lat := PyUnicode_New(2, 255)
	if lat == nil {
		t.Fatal("PyUnicode_New Latin-1 returned nil")
	}
	*(*byte)(unsafe.Add(lat, 0x38)) = 0xe9 // é
	*(*byte)(unsafe.Add(lat, 0x39)) = 0x78 // x
	if got := val.ArenaFromStub(lat).AsString(); got != "éx" {
		t.Fatalf("Latin-1 got %q, want %q", got, "éx")
	}
	_Py_DecRef(lat)

	// UCS2 (maxchar 65535): payload at +0x38, 2 bytes per codepoint.
	u2 := PyUnicode_New(2, 65535)
	if u2 == nil {
		t.Fatal("PyUnicode_New UCS2 returned nil")
	}
	*(*uint16)(unsafe.Add(u2, 0x38)) = 0x03b1 // α
	*(*uint16)(unsafe.Add(u2, 0x3a)) = 0x03b2 // β
	if got := val.ArenaFromStub(u2).AsString(); got != "αβ" {
		t.Fatalf("UCS2 got %q, want %q", got, "αβ")
	}
	_Py_DecRef(u2)

	// UCS4 (maxchar 0x10ffff): payload at +0x38, 4 bytes per codepoint.
	u4 := PyUnicode_New(1, 0x10ffff)
	if u4 == nil {
		t.Fatal("PyUnicode_New UCS4 returned nil")
	}
	*(*uint32)(unsafe.Add(u4, 0x38)) = 0x1f600 // 😀
	if got := val.ArenaFromStub(u4).AsString(); got != "😀" {
		t.Fatalf("UCS4 got %q, want %q", got, "😀")
	}
	_Py_DecRef(u4)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("unicode leak detected: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestStrongRefHelpersAndErrors(t *testing.T) {
	EnableGIL()
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()
	d := PyDict_New()
	k := val.ArenaToStub(val.NewStringVal("k"))
	v := val.ArenaToStub(val.Int64Val(42))
	if rc := PyDict_SetItem(d, k, v); rc != 0 {
		t.Fatalf("PyDict_SetItem failed: %d", rc)
	}
	var out unsafe.Pointer
	if rc := PyDict_GetItemRef(d, k, unsafe.Pointer(&out)); rc != 1 || out == nil {
		t.Fatalf("PyDict_GetItemRef found: rc=%d out=%v", rc, out)
	}
	if val.ArenaFromStub(out).AsInt64() != 42 {
		t.Fatalf("PyDict_GetItemRef value mismatch")
	}
	_Py_DecRef(out)

	missing := val.ArenaToStub(val.NewStringVal("missing"))
	if rc := PyDict_GetItemRef(d, missing, unsafe.Pointer(&out)); rc != 0 || out != nil {
		t.Fatalf("PyDict_GetItemRef missing: rc=%d out=%v", rc, out)
	}
	_Py_DecRef(missing)

	if rc := PyDict_GetItemRef(k, k, unsafe.Pointer(&out)); rc != -1 || !HasError() {
		t.Fatalf("PyDict_GetItemRef wrong type: rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()

	// List GetItemRef & iterator NextItem
	lst := PyList_New(2)
	if rc := PyList_SetItem(lst, 0, val.ArenaToStub(val.Int64Val(10))); rc != 0 {
		t.Fatalf("PyList_SetItem failed")
	}
	if rc := PyList_SetItem(lst, 1, val.ArenaToStub(val.Int64Val(20))); rc != 0 {
		t.Fatalf("PyList_SetItem failed")
	}
	el0 := PyList_GetItemRef(lst, 0)
	if el0 == nil || val.ArenaFromStub(el0).AsInt64() != 10 {
		t.Fatalf("PyList_GetItemRef(0) mismatch")
	}
	_Py_DecRef(el0)

	it := PyObject_GetIter(lst)
	if it == nil {
		t.Fatal("PyObject_GetIter returned nil")
	}
	var item unsafe.Pointer
	var got []int64
	for {
		rc := PyIter_NextItem(it, unsafe.Pointer(&item))
		if rc == -1 {
			t.Fatal("PyIter_NextItem returned error")
		}
		if rc == 0 {
			break
		}
		got = append(got, val.ArenaFromStub(item).AsInt64())
		_Py_DecRef(item)
	}
	if len(got) != 2 || got[0] != 10 || got[1] != 20 {
		t.Fatalf("PyIter_NextItem got %v, want [10 20]", got)
	}
	_Py_DecRef(it)
	_Py_DecRef(lst)
	_Py_DecRef(d)
	_Py_DecRef(k)
	_Py_DecRef(v)
}

func TestTupleAndListCPythonOffsets(t *testing.T) {
	lst := PyList_New(2)
	// Direct CPython 3.15 PyList_SET_ITEM write via ob_item at offset 0x18.
	obItemPtr := *(*unsafe.Pointer)(unsafe.Add(lst, 0x18))
	if obItemPtr == nil {
		t.Fatal("PyListObject.ob_item is nil")
	}
	a := val.ArenaToStub(val.Int64Val(7))
	b := val.ArenaToStub(val.Int64Val(9))
	*(*unsafe.Pointer)(obItemPtr) = a
	*(*unsafe.Pointer)(unsafe.Add(obItemPtr, 8)) = b
	synced := val.ArenaFromStub(lst)
	v0, ok0 := synced.AsList().Get(0)
	v1, ok1 := synced.AsList().Get(1)
	if !ok0 || !ok1 || v0.AsInt64() != 7 || v1.AsInt64() != 9 {
		t.Fatalf("PyList_SET_ITEM sync failed: (%v,%v) (%v,%v)", v0, ok0, v1, ok1)
	}

	tup := PyList_AsTuple(lst)
	if tup == nil {
		t.Fatal("PyList_AsTuple returned nil")
	}
	// Direct CPython 3.15 PyTupleObject ob_size @0x10 and ob_item @0x20.
	if sz := *(*int64)(unsafe.Add(tup, 0x10)); sz != 2 {
		t.Fatalf("PyTupleObject.ob_size = %d, want 2", sz)
	}
	it0 := *(*unsafe.Pointer)(unsafe.Add(tup, 0x20))
	it1 := *(*unsafe.Pointer)(unsafe.Add(tup, 0x28))
	if val.ArenaFromStub(it0).AsInt64() != 7 || val.ArenaFromStub(it1).AsInt64() != 9 {
		t.Fatalf("PyTupleObject.ob_item mismatch")
	}
	_Py_DecRef(tup)
	_Py_DecRef(lst)
	_Py_DecRef(a)
	_Py_DecRef(b)
}

func TestTypeFromSlotsRelativeBasicsizeAndFreeze(t *testing.T) {
	type pySlot struct {
		id    int32
		pad   int32
		pfunc unsafe.Pointer
	}
	nameBytes := append([]byte("InlineSample"), 0)
	relBasicsize := int64(-24)
	slots := []pySlot{
		{id: slot_tp_name, pfunc: unsafe.Pointer(&nameBytes[0])},
		{id: slot_tp_basicsize, pfunc: *(*unsafe.Pointer)(unsafe.Pointer(&relBasicsize))}, // -24
		{id: 0, pfunc: nil},
	}
	tpStub := PyType_FromSlots(unsafe.Pointer(&slots[0]))
	if tpStub == nil {
		t.Fatalf("PyType_FromSlots failed: hasErr=%v", HasError())
	}
	tp := val.ArenaFromStub(tpStub).AsType()
	if tp.Basicsize != 40 { // align8(16) + 24
		t.Fatalf("relative basicsize total = %d, want 40", tp.Basicsize)
	}
	if off := val.ArenaTypeDataOffset(tp); off != 16 {
		t.Fatalf("type data offset = %d, want 16", off)
	}
	var dummy [48]byte
	dataPtr := PyObject_GetTypeData(unsafe.Pointer(&dummy[0]), tpStub)
	if uintptr(dataPtr)-uintptr(unsafe.Pointer(&dummy[0])) != 16 {
		t.Fatalf("PyObject_GetTypeData returned wrong offset")
	}
	if PyObject_GetTypeData_DuringGC(unsafe.Pointer(&dummy[0]), tpStub) != dataPtr {
		t.Fatalf("PyObject_GetTypeData_DuringGC mismatch")
	}
	sh := val.ArenaShadowType(tp)
	if rc := PyType_Freeze(sh); rc != 0 {
		t.Fatalf("PyType_Freeze failed: %d", rc)
	}
	if PyType_GetFlags(sh)&pyTPFlagsImmutableType == 0 {
		t.Fatalf("PyType_Freeze did not set Py_TPFLAGS_IMMUTABLETYPE")
	}
	_Py_DecRef(tpStub)
}
