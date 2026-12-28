package capi

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestOffHeapOutParamWritesZeroLeak exercises C API out-parameters that point
// at non-Go memory (C stack slots, Py_buffer structs, and arena stubs). These
// writes must not use a Go write barrier: the old value at the destination can
// be arbitrary C data or a stale pointer, and recording it can mark unrelated
// Go heap objects. The test also verifies the arena settles back to its
// starting live counts.
func TestOffHeapOutParamWritesZeroLeak(t *testing.T) {
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()

	// Warm up the shadow types and their one-time type metadata (tp_dict,
	// tp_bases) before taking the live-count baseline.
	_ = val.ArenaBorrowStub(val.NoneVal())
	for _, tp := range []*val.PyType{
		val.DictType, val.ListType, val.TupleType, val.IterType,
		val.StrType, val.BytesType, val.IntType,
	} {
		populateShadowTypeCallbacks(tp)
	}
	warm := PyDict_New()
	_Py_DecRef(warm)

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	// A noscan Go buffer stands in for a C out-parameter slot. Writing a stale
	// pointer into it through uintptr does not shade the pointer.
	slot := make([]byte, 8)
	slotPtr := unsafe.Pointer(&slot[0])
	slot2 := make([]byte, 8)
	slot2Ptr := unsafe.Pointer(&slot2[0])

	d := PyDict_New()
	k := val.ArenaToStub(val.NewStringVal("k"))
	v := val.ArenaToStub(val.Int64Val(42))
	if rc := PyDict_SetItem(d, k, v); rc != 0 {
		t.Fatalf("PyDict_SetItem rc=%d", rc)
	}

	// PyDict_GetItemRef writes through resultPtr on both hit and miss.
	*(*uintptr)(slotPtr) = uintptr(v)
	if rc := PyDict_GetItemRef(d, k, slotPtr); rc != 1 {
		t.Fatalf("PyDict_GetItemRef hit rc=%d", rc)
	}
	got := *(*unsafe.Pointer)(slotPtr)
	if got == nil || val.ArenaFromStub(got).AsInt64() != 42 {
		t.Fatalf("PyDict_GetItemRef hit value=%p", got)
	}
	_Py_DecRef(got)

	missing := val.ArenaToStub(val.NewStringVal("missing"))
	*(*uintptr)(slotPtr) = uintptr(v)
	if rc := PyDict_GetItemRef(d, missing, slotPtr); rc != 0 {
		t.Fatalf("PyDict_GetItemRef miss rc=%d", rc)
	}
	if *(*uintptr)(slotPtr) != 0 {
		t.Fatalf("PyDict_GetItemRef miss left %#x", *(*uintptr)(slotPtr))
	}
	_Py_DecRef(missing)

	// PyIter_NextItem writes through itemPtr.
	lst := PyList_New(1)
	listItem := val.ArenaToStub(val.Int64Val(7))
	if rc := PyList_SetItem(lst, 0, listItem); rc != 0 {
		t.Fatalf("PyList_SetItem rc=%d", rc)
	}
	it := PyObject_GetIter(lst)
	if it == nil {
		t.Fatal("PyObject_GetIter returned nil")
	}
	*(*uintptr)(slotPtr) = uintptr(v)
	if rc := PyIter_NextItem(it, slotPtr); rc != 1 {
		t.Fatalf("PyIter_NextItem rc=%d", rc)
	}
	item := *(*unsafe.Pointer)(slotPtr)
	if item == nil || val.ArenaFromStub(item).AsInt64() != 7 {
		t.Fatalf("PyIter_NextItem value=%p", item)
	}
	_Py_DecRef(item)
	*(*uintptr)(slotPtr) = uintptr(v)
	if rc := PyIter_NextItem(it, slotPtr); rc != 0 {
		t.Fatalf("PyIter_NextItem exhausted rc=%d", rc)
	}
	if *(*uintptr)(slotPtr) != 0 {
		t.Fatalf("PyIter_NextItem exhausted left %#x", *(*uintptr)(slotPtr))
	}
	_Py_DecRef(it)
	_Py_DecRef(lst)

	// PyDict_Pop and PyDict_SetDefaultRef write through resultPtr.
	popDict := PyDict_New()
	popKey := val.ArenaToStub(val.NewStringVal("pop"))
	popVal := val.ArenaToStub(val.Int64Val(9))
	if rc := PyDict_SetItem(popDict, popKey, popVal); rc != 0 {
		t.Fatalf("PyDict_SetItem pop rc=%d", rc)
	}
	*(*uintptr)(slotPtr) = uintptr(v)
	if rc := PyDict_Pop(popDict, popKey, slotPtr); rc != 1 {
		t.Fatalf("PyDict_Pop rc=%d", rc)
	}
	popped := *(*unsafe.Pointer)(slotPtr)
	if popped == nil || val.ArenaFromStub(popped).AsInt64() != 9 {
		t.Fatalf("PyDict_Pop value=%p", popped)
	}
	_Py_DecRef(popped)
	*(*uintptr)(slotPtr) = uintptr(v)
	if rc := PyDict_Pop(popDict, popKey, slotPtr); rc != 0 {
		t.Fatalf("PyDict_Pop miss rc=%d", rc)
	}
	if *(*uintptr)(slotPtr) != 0 {
		t.Fatalf("PyDict_Pop miss left %#x", *(*uintptr)(slotPtr))
	}
	_Py_DecRef(popVal)
	_Py_DecRef(popKey)
	_Py_DecRef(popDict)

	defDict := PyDict_New()
	defKey := val.ArenaToStub(val.NewStringVal("def"))
	defVal := val.ArenaToStub(val.Int64Val(11))
	*(*uintptr)(slotPtr) = uintptr(v)
	if rc := PyDict_SetDefaultRef(defDict, defKey, defVal, slotPtr); rc != 0 {
		t.Fatalf("PyDict_SetDefaultRef rc=%d", rc)
	}
	defGot := *(*unsafe.Pointer)(slotPtr)
	if defGot == nil || val.ArenaFromStub(defGot).AsInt64() != 11 {
		t.Fatalf("PyDict_SetDefaultRef value=%p", defGot)
	}
	_Py_DecRef(defGot)
	_Py_DecRef(defVal)
	_Py_DecRef(defKey)
	_Py_DecRef(defDict)

	// PyDict_Next writes borrowed key/value pointers through keyPtr/valPtr.
	nextDict := PyDict_New()
	nextKey := val.ArenaToStub(val.NewStringVal("next"))
	nextVal := val.ArenaToStub(val.Int64Val(13))
	if rc := PyDict_SetItem(nextDict, nextKey, nextVal); rc != 0 {
		t.Fatalf("PyDict_SetItem next rc=%d", rc)
	}
	pos := int64(0)
	*(*uintptr)(slotPtr) = uintptr(v)
	*(*uintptr)(slot2Ptr) = uintptr(v)
	if PyDict_Next(nextDict, unsafe.Pointer(&pos), slotPtr, slot2Ptr) == 0 {
		t.Fatal("PyDict_Next returned no entry")
	}
	nextK := *(*unsafe.Pointer)(slotPtr)
	nextV := *(*unsafe.Pointer)(slot2Ptr)
	if nextK == nil || nextV == nil || val.ArenaFromStub(nextV).AsInt64() != 13 {
		t.Fatalf("PyDict_Next key=%p value=%p", nextK, nextV)
	}
	_Py_DecRef(nextVal)
	_Py_DecRef(nextKey)
	_Py_DecRef(nextDict)

	// PyUnicode_InternInPlace writes through stringPtr.
	rawStr := val.ArenaToStub(val.NewStringVal("intern-me"))
	storeCPtr(slotPtr, rawStr)
	PyUnicode_InternInPlace(slotPtr)
	interned := *(*unsafe.Pointer)(slotPtr)
	if interned == nil {
		t.Fatal("PyUnicode_InternInPlace left nil")
	}
	if interned != rawStr {
		_Py_DecRef(rawStr)
	}
	_Py_DecRef(interned)

	// PyBytes_Resize writes through pvPtr.
	rawBytes := val.ArenaToStub(val.NewBytesVal([]byte("abc")))
	storeCPtr(slotPtr, rawBytes)
	if rc := PyBytes_Resize(slotPtr, 5); rc != 0 {
		t.Fatalf("PyBytes_Resize rc=%d", rc)
	}
	resized := *(*unsafe.Pointer)(slotPtr)
	if resized == nil {
		t.Fatal("PyBytes_Resize left nil")
	}
	_Py_DecRef(resized)

	// PyObject_GetBuffer publishes pointers into an off-heap Py_buffer.
	view := make([]byte, 80)
	bufObj := val.ArenaToStub(val.NewBytesVal([]byte("buf")))
	if rc := PyObject_GetBuffer(bufObj, unsafe.Pointer(&view[0]), val.PyBUF_SIMPLE); rc != 0 {
		t.Fatalf("PyObject_GetBuffer rc=%d", rc)
	}
	PyBuffer_Release(unsafe.Pointer(&view[0]))
	_Py_DecRef(bufObj)

	// PyArg_ParseTuple / PyArg_ParseTupleAndKeywords write through out-params.
	tup := PyTuple_New(2)
	tupInt := val.ArenaToStub(val.Int64Val(21))
	tupStr := val.ArenaToStub(val.NewStringVal("arg"))
	PyTuple_SetItem(tup, 0, tupInt)
	PyTuple_SetItem(tup, 1, tupStr)
	var parsedInt int32
	var parsedObj unsafe.Pointer
	outArr := [2]unsafe.Pointer{unsafe.Pointer(&parsedInt), unsafe.Pointer(&parsedObj)}
	if rc := PyArg_ParseTuple(tup, CString("iO"), unsafe.Pointer(&outArr[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTuple rc=%d", rc)
	}
	if parsedInt != 21 || parsedObj == nil || val.ArenaFromStub(parsedObj).AsString() != "arg" {
		t.Fatalf("PyArg_ParseTuple int=%d obj=%p", parsedInt, parsedObj)
	}
	parsedInt = 0
	parsedObj = nil
	if rc := PyArg_ParseTupleAndKeywords(tup, nil, CString("iO"), nil, unsafe.Pointer(&outArr[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTupleAndKeywords rc=%d", rc)
	}
	if parsedInt != 21 || parsedObj == nil || val.ArenaFromStub(parsedObj).AsString() != "arg" {
		t.Fatalf("PyArg_ParseTupleAndKeywords int=%d obj=%p", parsedInt, parsedObj)
	}
	_Py_DecRef(tup)

	// PyArg_UnpackTuple writes borrowed pointers through out-params.
	unpackTup := PyTuple_New(1)
	unpackItem := val.ArenaToStub(val.Int64Val(23))
	PyTuple_SetItem(unpackTup, 0, unpackItem)
	unpackOut := [1]unsafe.Pointer{slotPtr}
	*(*uintptr)(slotPtr) = uintptr(v)
	if rc := PyArg_UnpackTuple(unpackTup, CString("unpack"), 1, 1, unsafe.Pointer(&unpackOut[0])); rc != 1 {
		t.Fatalf("PyArg_UnpackTuple rc=%d", rc)
	}
	unpacked := *(*unsafe.Pointer)(slotPtr)
	if unpacked == nil || val.ArenaFromStub(unpacked).AsInt64() != 23 {
		t.Fatalf("PyArg_UnpackTuple value=%p", unpacked)
	}
	_Py_DecRef(unpackTup)

	// Clean up the original dict and force a GC cycle while the slots are dead.
	_Py_DecRef(v)
	_Py_DecRef(k)
	_Py_DecRef(d)
	runtime.GC()

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
