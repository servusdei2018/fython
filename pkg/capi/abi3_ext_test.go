package capi

import (
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

func TestPyThreadStateAndTpCallInvariants(t *testing.T) {
	shimPath := "../../shim/libfython_abi3.so"
	if runtime.GOOS == "darwin" {
		shimPath = "../../shim/libfython_abi3.dylib"
	}
	h, err := dynload.Open(shimPath)
	if err != nil {
		t.Skipf("shim not available: %v", err)
	}
	if err := BindToShim(h); err != nil {
		t.Fatalf("BindToShim: %v", err)
	}
	EnableGIL()
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()

	// 1. PyLong_Type.tp_repr (offset 0x58) and tp_str (offset 0x88) must be non-NULL.
	longSym, err := dynload.Sym(h, "PyLong_Type")
	if err != nil || longSym == 0 {
		t.Fatalf("PyLong_Type symbol missing: %v", err)
	}
	longTypePtr := *(*unsafe.Pointer)(unsafe.Pointer(&longSym))
	tpRepr := *(*uintptr)(unsafe.Add(longTypePtr, 0x58))
	tpStr := *(*uintptr)(unsafe.Add(longTypePtr, 0x88))
	if tpRepr == 0 || tpStr == 0 {
		t.Fatalf("PyLong_Type callbacks missing: tp_repr=%#x tp_str=%#x", tpRepr, tpStr)
	}

	// 2. Missing dict key sets KeyError and matches PyExc_KeyError via PyErr_GivenExceptionMatches.
	d := PyDict_New()
	missing := val.ArenaToStub(val.NewStringVal("__missing_key__"))
	res := PyObject_GetItem(d, missing)
	if res != nil {
		t.Fatalf("PyObject_GetItem on missing key returned %p, want nil", res)
	}
	if !HasError() {
		t.Fatal("PyObject_GetItem on missing key did not set error")
	}
	// Check tstate->current_exception (offset 0x88) was synced.
	tsSym, err := dynload.Sym(h, "PyThreadState_GetUnchecked")
	if err != nil || tsSym == 0 {
		t.Fatalf("PyThreadState_GetUnchecked missing: %v", err)
	}
	var tsFn func() unsafe.Pointer
	dynload.RegisterFunc(&tsFn, tsSym)
	ts := tsFn()
	curExc := *(*unsafe.Pointer)(unsafe.Add(ts, 0x88))
	if curExc == nil {
		t.Fatal("tstate->current_exception (offset 0x88) is NULL after KeyError")
	}
	keyErrSym, err := dynload.Sym(h, "PyExc_KeyError")
	if err != nil || keyErrSym == 0 {
		t.Fatalf("PyExc_KeyError missing: %v", err)
	}
	pyExcKeyError := **(**unsafe.Pointer)(unsafe.Pointer(&keyErrSym))
	if got := PyErr_GivenExceptionMatches(curExc, pyExcKeyError); got != 1 {
		t.Fatalf("PyErr_GivenExceptionMatches(tstate->current_exception, PyExc_KeyError) = %d, want 1", got)
	}
	excType := *(*unsafe.Pointer)(unsafe.Add(curExc, 0x8))
	if excType != pyExcKeyError {
		t.Fatalf("Py_TYPE(curExc)=%p != PyExc_KeyError=%p", excType, pyExcKeyError)
	}
	exc := PyErr_GetRaisedException()
	if exc == nil {
		t.Fatal("PyErr_GetRaisedException returned nil")
	}
	_Py_DecRef(exc)
	_Py_DecRef(d)
	_Py_DecRef(missing)

	// 3. installCInit with nil cptr must be a safe no-op.
	dummyType, _ := val.NewType("DummyNilInit", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	installCInit(dummyType, nil)
	if _, hasInit := dummyType.Dict.Get(val.InternString("__init__")); hasInit {
		t.Fatal("installCInit(t, nil) unexpectedly installed __init__")
	}
}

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

func TestArgParseTupleSuffixAndTypeCheck(t *testing.T) {
	EnableGIL()
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()

	// Pre-warm type shadows and exception singletons before measuring LiveCounts.
	fmtStream := append([]byte("O!|d:Stream"), 0)
	_ = val.ArenaShadowType(val.ListType)
	_ = val.ArenaShadowType(val.TypeErrorType)
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	// Format "UOIK:NativeEvent" must parse 4 units (stopping at ':'), not 9.
	args := val.ArenaToStub(val.NewTupleVal(
		val.NewStringVal("/tmp/test"),
		val.Int64Val(1234),
		val.Int64Val(0x100),
		val.Int64Val(42),
	))
	var pathPtr, inodePtr unsafe.Pointer
	var flags uint32
	var id uint64
	outArr := [maxVarArgs]unsafe.Pointer{
		unsafe.Pointer(&pathPtr),
		unsafe.Pointer(&inodePtr),
		unsafe.Pointer(&flags),
		unsafe.Pointer(&id),
	}
	fmtBytes := append([]byte("UOIK:NativeEvent"), 0)
	if rc := PyArg_ParseTupleAndKeywords(args, nil, unsafe.Pointer(&fmtBytes[0]), nil, unsafe.Pointer(&outArr[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTupleAndKeywords(UOIK:NativeEvent) failed: rc=%d hasErr=%v", rc, HasError())
	}
	if val.ArenaFromStub(pathPtr).AsString() != "/tmp/test" || val.ArenaFromStub(inodePtr).AsInt64() != 1234 || flags != 0x100 || id != 42 {
		t.Fatalf("parsed mismatch: flags=%#x id=%d", flags, id)
	}
	_Py_DecRef(pathPtr)
	_Py_DecRef(inodePtr)
	_Py_DecRef(args)

	// Custom ';' error suffix must also terminate unit scanning.
	fmtSemi := append([]byte("K;custom error message"), 0)
	kArgs := val.ArenaToStub(val.NewTupleVal(val.Int64Val(99)))
	var kVal uint64
	outSemi := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&kVal)}
	if rc := PyArg_ParseTuple(kArgs, unsafe.Pointer(&fmtSemi[0]), unsafe.Pointer(&outSemi[0])); rc != 1 || kVal != 99 {
		t.Fatalf("PyArg_ParseTuple(K;...) failed: rc=%d kVal=%d", rc, kVal)
	}
	_Py_DecRef(kArgs)

	// Format "O!|d:Stream" consumes 2 out-pointer slots for O! and allows optional d.
	lstArgs := val.ArenaToStub(val.NewTupleVal(val.NewListVal(val.Int64Val(1))))
	var gotList unsafe.Pointer
	latency := 0.01
	listTypeStub := val.ArenaShadowType(val.ListType)
	outStream := [maxVarArgs]unsafe.Pointer{
		listTypeStub,
		unsafe.Pointer(&gotList),
		unsafe.Pointer(&latency),
	}
	if rc := PyArg_ParseTupleAndKeywords(lstArgs, nil, unsafe.Pointer(&fmtStream[0]), nil, unsafe.Pointer(&outStream[0])); rc != 1 {
		t.Fatalf("PyArg_ParseTupleAndKeywords(O!|d:Stream) failed: rc=%d hasErr=%v", rc, HasError())
	}
	if !val.ArenaFromStub(gotList).IsList() || latency != 0.01 {
		t.Fatalf("O!|d:Stream mismatch")
	}
	_Py_DecRef(gotList)
	_Py_DecRef(lstArgs)

	// Type mismatch on O! must fail with TypeError.
	badArgs := val.ArenaToStub(val.NewTupleVal(val.Int64Val(5)))
	if rc := PyArg_ParseTuple(badArgs, unsafe.Pointer(&fmtStream[0]), unsafe.Pointer(&outStream[0])); rc != 0 || !HasError() {
		t.Fatalf("expected O! type check failure: rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()
	_Py_DecRef(badArgs)

	h1, c1, r1 := arena.LiveCounts()
	if c1 != c0 {
		t.Fatalf("arg parse custom block leak detected: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
	_ = h1
	_ = r1
}

func TestCffiBackendFallbackStubZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	modStub := newCffiBackendFallbackStub()
	if modStub == nil {
		t.Fatal("newCffiBackendFallbackStub returned nil")
	}
	modVal := val.ArenaFromStub(modStub)
	if !modVal.IsModule() || modVal.AsModule().Name != "_cffi_backend" {
		t.Fatalf("unexpected fallback module: %v", modVal)
	}
	fn, ok := modVal.AsModule().Dict.Get(val.InternString("_init_cffi_1_0_external_module"))
	if !ok || !val.IsCallable(fn) {
		t.Fatal("missing _init_cffi_1_0_external_module callable")
	}
	ctx := &val.ExecContext{}
	opensslMod := ctx.Invoke1(fn, val.NoneVal())
	if !opensslMod.IsModule() || opensslMod.AsModule().Name != "_openssl" {
		t.Fatalf("unexpected _openssl stub module: %v", opensslMod)
	}
	_Py_DecRef(modStub)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("fallback stub leak detected: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestPySlotsFlagsSubslotsAndExtraBasicsizeZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())

	type pySlot struct {
		id       uint16
		flags    uint16
		reserved uint32
		ptr      uintptr
	}

	// PyType_FromSlots publishes C-visible metadata (tp_dict, tp_base,
	// tp_bases, tp_mro) on each shadow block, which allocates a fixed set of
	// compact stubs per type. Measure that constant per-type footprint on a
	// throwaway type so the assertion below still detects an *accumulating*
	// leak while tolerating the intentional one-off metadata cost.
	h0, c0, r0 := arena.LiveCounts()
	warmName := []byte("slotmod.Warm\x00")
	warmSlots := []pySlot{
		{id: uint16(slot_tp_name), flags: pySlotFlagStatic, ptr: uintptr(unsafe.Pointer(&warmName[0]))},
		{id: 0},
	}
	if warmStub := PyType_FromSlots(unsafe.Pointer(&warmSlots[0])); warmStub == nil {
		t.Fatalf("PyType_FromSlots(warm) returned nil (hasErr=%v)", HasError())
	}
	_, cw, _ := arena.LiveCounts()
	perTypeCustom := cw - c0

	typeName := []byte("slotmod.Sample\x00")
	typeDoc := []byte("sample doc\x00")

	nestedSub := []pySlot{
		{id: uint16(slot_tp_doc), flags: pySlotFlagOptional | pySlotFlagStatic, ptr: uintptr(unsafe.Pointer(&typeDoc[0]))},
		{id: 0},
	}
	legacySub := []pySlot{
		{id: uint16(slot_tp_extra_basicsize), flags: pySlotFlagIntptr, ptr: 32},
		{id: 0},
	}
	topSlots := []pySlot{
		{id: uint16(slot_tp_name), flags: pySlotFlagStatic, ptr: uintptr(unsafe.Pointer(&typeName[0]))},
		{id: uint16(slot_slot_subslots), ptr: 0}, // NULL subslots must be accepted as no-op
		{id: uint16(slot_slot_subslots), ptr: uintptr(unsafe.Pointer(&nestedSub[0]))},
		{id: uint16(slot_tp_slots), ptr: uintptr(unsafe.Pointer(&legacySub[0]))},
		{id: 0},
	}

	tpStub := PyType_FromSlots(unsafe.Pointer(&topSlots[0]))
	if tpStub == nil {
		t.Fatalf("PyType_FromSlots returned nil (hasErr=%v)", HasError())
	}
	tpVal := val.ArenaFromStub(tpStub)
	if !tpVal.IsType() {
		t.Fatalf("expected type, got %v", tpVal)
	}
	tp := tpVal.AsType()
	if tp.Name != "slotmod.Sample" {
		t.Fatalf("expected name slotmod.Sample, got %q", tp.Name)
	}
	if doc, ok := tp.Dict.Get(val.InternString("__doc__")); !ok || !doc.IsAnyString() || doc.AsString() != "sample doc" {
		t.Fatalf("expected __doc__='sample doc', got %v (ok=%v)", doc, ok)
	}
	if tp.Flags&val.FlagHasCExtBase == 0 || tp.Basicsize <= 32 {
		t.Fatalf("expected extra basicsize applied, got flags=%x basicsize=%d", tp.Flags, tp.Basicsize)
	}
	_Py_DecRef(tpStub)

	// Negative relative basicsize via Py_tp_basicsize.
	relName := []byte("slotmod.RelSample\x00")
	neg := int64(-24)
	relSlots := []pySlot{
		{id: uint16(slot_tp_name), flags: pySlotFlagStatic, ptr: uintptr(unsafe.Pointer(&relName[0]))},
		{id: uint16(slot_tp_basicsize), flags: pySlotFlagIntptr, ptr: uintptr(neg)},
		{id: 0},
	}
	relStub := PyType_FromSlots(unsafe.Pointer(&relSlots[0]))
	if relStub == nil {
		t.Fatalf("PyType_FromSlots(rel) returned nil (hasErr=%v)", HasError())
	}
	relTp := val.ArenaFromStub(relStub).AsType()
	if relTp.Name != "slotmod.RelSample" || relTp.Flags&val.FlagHasCExtBase == 0 || relTp.Basicsize < 24 {
		t.Fatalf("unexpected rel type: name=%q flags=%x basicsize=%d", relTp.Name, relTp.Flags, relTp.Basicsize)
	}
	_Py_DecRef(relStub)

	h1, c1, r1 := arena.LiveCounts()
	// Three PyType_FromSlots types were created above (warm-up + Sample +
	// RelSample); each contributes exactly perTypeCustom compact blocks. Any
	// growth beyond that would be an accumulating leak.
	if c1-c0 != 3*perTypeCustom {
		t.Fatalf("PyType_FromSlots custom block growth = %d, want 3×%d per-type metadata (no accumulating leak): before=(%d,%d,%d) after=(%d,%d,%d)", c1-c0, perTypeCustom, h0, c0, r0, h1, c1, r1)
	}
	_ = h1
	_ = r1
}

func TestPyBytesLiveBufferWriteThroughZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	bStub := PyBytes_FromStringAndSize(nil, 4)
	if bStub == nil {
		t.Fatal("PyBytes_FromStringAndSize(nil, 4) returned nil")
	}
	p := PyBytes_AsString(bStub)
	if p == nil {
		t.Fatal("PyBytes_AsString returned nil")
	}
	buf := unsafe.Slice((*byte)(p), 5)
	copy(buf[:4], []byte{0xde, 0xad, 0xbe, 0xef})
	if buf[4] != 0 {
		t.Fatalf("expected trailing NUL byte, got %d", buf[4])
	}
	got := val.ArenaFromStub(bStub).AsBytes().Data
	if len(got) != 4 || got[0] != 0xde || got[1] != 0xad || got[2] != 0xbe || got[3] != 0xef {
		t.Fatalf("expected live write-through bytes [de ad be ef], got %x", got)
	}
	_Py_DecRef(bStub)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("PyBytes live-buffer leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestPyErrSetObjectArgNormalization guards the _PyErr_CreateException
// semantics: a tuple value is splatted as type(*value), a NULL/None value
// calls type(), and any other value is passed as type(value). This keeps
// exception args identical to CPython (e.g. a native extension raising
// UnsupportedAlgorithm via PyErr_SetObject(type, (msg, reason)) runs the
// Python __init__ that sets _reason, and an empty tuple yields args == ()).
func TestPyErrSetObjectArgNormalization(t *testing.T) {
	EnableGIL()
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()

	excArgs := func() val.Value {
		exc := ErrOccurred()
		if inst := exc.AsInstanceChecked(); inst != nil {
			if av, ok := val.ExceptionArgs(inst); ok {
				return av
			}
		}
		return val.NoneVal()
	}

	// Tuple value is splatted: PyErr_SetObject(ValueError, (1, 2)) -> args == (1, 2).
	PyErr_SetObject(val.ArenaToStub(val.TypeVal(val.ValueErrorType)),
		val.ArenaToStub(val.NewTupleVal(val.Int64Val(1), val.Int64Val(2))))
	got := excArgs()
	if !got.IsTuple() || len(got.AsTuple().Items) != 2 ||
		got.AsTuple().Items[0].AsInt64() != 1 || got.AsTuple().Items[1].AsInt64() != 2 {
		t.Fatalf("tuple value args = %v, want (1, 2)", got)
	}
	ClearError()

	// Empty tuple -> no args (not a 1-tuple containing ()).
	PyErr_SetObject(val.ArenaToStub(val.TypeVal(val.ValueErrorType)), val.ArenaToStub(val.NewTupleVal()))
	got = excArgs()
	if !got.IsTuple() || len(got.AsTuple().Items) != 0 {
		t.Fatalf("empty tuple value args = %v, want ()", got)
	}
	ClearError()

	// None -> no args.
	PyErr_SetObject(val.ArenaToStub(val.TypeVal(val.ValueErrorType)), val.ArenaToStub(val.NoneVal()))
	got = excArgs()
	if !got.IsTuple() || len(got.AsTuple().Items) != 0 {
		t.Fatalf("None value args = %v, want ()", got)
	}
	ClearError()

	// Non-tuple value -> single arg.
	PyErr_SetObject(val.ArenaToStub(val.TypeVal(val.ValueErrorType)), val.ArenaToStub(val.Int64Val(7)))
	got = excArgs()
	if !got.IsTuple() || len(got.AsTuple().Items) != 1 || got.AsTuple().Items[0].AsInt64() != 7 {
		t.Fatalf("scalar value args = %v, want (7,)", got)
	}
	ClearError()
}

// TestPyListGetItemRefCPython315SignatureZeroLeak covers the CPython 3.14+
// signature of PyList_GetItemRef, which returns the item directly instead of
// filling an out-parameter. The shim used to expose the pre-3.14 form, which
// truncated the returned pointer to 32 bits and made an extension dereference
// a bogus Py_TYPE pointer.
func TestPyListGetItemRefCPython315SignatureZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()
	EnableGIL()
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()

	list := PyList_New(2)
	if list == nil {
		t.Fatal("PyList_New returned nil")
	}
	first := PyBytes_FromStringAndSize(nil, 3)
	if first == nil {
		t.Fatal("PyBytes_FromStringAndSize returned nil")
	}
	if rc := PyList_SetItem(list, 0, first); rc != 0 {
		t.Fatalf("PyList_SetItem rc=%d", rc)
	}

	// The item comes back as a usable pointer with the full 64 bits intact.
	item := PyList_GetItemRef(list, 0)
	if item == nil {
		t.Fatal("PyList_GetItemRef returned nil")
	}
	if uintptr(item)>>32 == 0 {
		t.Fatalf("PyList_GetItemRef returned a 32-bit truncated pointer: %#x", uintptr(item))
	}
	got := val.ArenaFromStub(item).AsBytes().Data
	if len(got) != 3 {
		t.Fatalf("item bytes length = %d, want 3", len(got))
	}
	_Py_DecRef(item)
	_Py_DecRef(first)
	_Py_DecRef(list)

	// An out-of-range index reports NULL with an IndexError set.
	ClearError()
	list2 := PyList_New(0)
	if list2 == nil {
		t.Fatal("PyList_New returned nil")
	}
	if got := PyList_GetItemRef(list2, 3); got != nil {
		t.Fatalf("out-of-range PyList_GetItemRef = %#x, want nil", uintptr(got))
	}
	if !HasError() {
		t.Fatal("out-of-range PyList_GetItemRef did not set an error")
	}
	exc := ErrOccurred()
	if !val.IsInstance(exc, val.IndexErrorType) {
		t.Fatalf("out-of-range error type = %s, want IndexError", exc.Type().Name)
	}
	ClearError()
	_Py_DecRef(list2)

	// A non-list argument reports NULL with a TypeError set.
	ClearError()
	if got := PyList_GetItemRef(val.ArenaToStub(val.NoneVal()), 0); got != nil {
		t.Fatalf("non-list PyList_GetItemRef = %#x, want nil", uintptr(got))
	}
	if !HasError() {
		t.Fatal("non-list PyList_GetItemRef did not set an error")
	}
	ClearError()

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("PyList_GetItemRef leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestBufferProtocolPEP688BufferHookZeroLeak covers the PEP 688 __buffer__
// hook: a type may expose a buffer that differs from its own storage, and the
// buffer protocol has to honour the hook instead of reading the raw bytes.
func TestBufferProtocolPEP688BufferHookZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()
	EnableGIL()
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()

	payload := []byte("abc")
	hookType := val.MustNewType("HookBytes", []*val.PyType{val.BytesType}, nil)
	hookType.Dict.Set(val.InternString("__buffer__"), val.NewBuiltinFuncVal("__buffer__",
		func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			return val.NewMemoryViewVal(val.NewBytesVal(payload))
		}))
	inst := val.NewInstanceOfType(hookType)
	stub := val.ArenaToStub(inst)

	// The Py_buffer has the layout of the C struct, so it has to be aligned
	// like one.
	view := new([10]uint64)
	viewPtr := unsafe.Pointer(&view[0])
	if rc := PyObject_GetBuffer(stub, viewPtr, 0); rc != 0 {
		t.Fatalf("PyObject_GetBuffer rc=%d", rc)
	}
	bufPtr := *(*unsafe.Pointer)(unsafe.Add(viewPtr, 0))
	length := *(*int64)(unsafe.Add(viewPtr, 16))
	if length != int64(len(payload)) {
		t.Fatalf("hook buffer length = %d, want %d", length, len(payload))
	}
	if bufPtr == nil {
		t.Fatal("hook buffer pointer is nil")
	}
	got := unsafe.Slice((*byte)(bufPtr), int(length))
	if string(got) != string(payload) {
		t.Fatalf("hook buffer = %q, want %q", got, payload)
	}
	PyBuffer_Release(viewPtr)
	ClearError()
	_Py_DecRef(stub)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("__buffer__ hook leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestNonContiguousMemoryViewBufferRejectedZeroLeak covers the CPython
// contiguity rule: a request that does not ask for strides must not be
// served from a view whose storage is not C-contiguous.
func TestNonContiguousMemoryViewBufferRejectedZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()
	EnableGIL()
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()

	// A strided view: five elements, two bytes apart.
	mv := val.NewStridedMemoryViewVal(make([]byte, 10), 5, 2, true)
	stub := val.ArenaToStub(mv)

	view := new([10]uint64)
	viewPtr := unsafe.Pointer(&view[0])
	if rc := PyObject_GetBuffer(stub, viewPtr, 0); rc == 0 {
		PyBuffer_Release(viewPtr)
		t.Fatal("non-contiguous view was accepted for a PyBUF_SIMPLE request")
	}
	if !HasError() {
		t.Fatal("non-contiguous view did not set an error")
	}
	exc := ErrOccurred()
	if !val.IsInstance(exc, val.BufferErrorType) {
		t.Fatalf("non-contiguous error type = %s, want BufferError", exc.Type().Name)
	}
	ClearError()

	// A request that asks for strides is served, and reports the stride.
	ClearError()
	view2 := new([10]uint64)
	view2Ptr := unsafe.Pointer(&view2[0])
	if rc := PyObject_GetBuffer(stub, view2Ptr, val.PyBUF_STRIDES); rc != 0 {
		t.Fatalf("strided request rc=%d", rc)
	}
	ndim := *(*int32)(unsafe.Add(view2Ptr, 36))
	strides := *(*unsafe.Pointer)(unsafe.Add(view2Ptr, 56))
	if ndim != 1 {
		t.Fatalf("ndim = %d, want 1", ndim)
	}
	if strides == nil {
		t.Fatal("strides pointer is nil")
	}
	if got := *(*int64)(strides); got != 2 {
		t.Fatalf("stride = %d, want 2", got)
	}
	PyBuffer_Release(view2Ptr)
	ClearError()
	_Py_DecRef(stub)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("contiguity check leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// testBuildArg mirrors struct BuildArg in shim/fython_abi3_shim.c (32 bytes):
// {int tag; int _pad; uint64 bits; void *ptr; double d;}. Tags match the shim's
// BA_INT/BA_UINT/BA_DOUBLE/BA_OBJ/BA_STR/BA_PTR enum.
type testBuildArg struct {
	Tag  int32
	_    int32
	Bits uint64
	Ptr  unsafe.Pointer
	D    float64
}

const (
	testBAInt    = 0
	testBAUint   = 1
	testBADouble = 2
	testBAObj    = 3
	testBAStr    = 4
	testBAPtr    = 5
)

// TestPyArgUnpackTupleCPython315SignatureZeroLeak covers the CPython signature
// int PyArg_UnpackTuple(PyObject *args, const char *name, Py_ssize_t min,
// Py_ssize_t max, ...). The shim used to omit min/max, so on AArch64 va_start
// landed on the integer `min` and a short tuple wrote through a bogus pointer.
func TestPyArgUnpackTupleCPython315SignatureZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	_ = val.ArenaShadowType(val.StrType)
	_ = val.ArenaShadowType(val.IntType)
	_ = val.ArenaShadowType(val.TupleType)
	h0, c0, r0 := arena.LiveCounts()
	EnableGIL()
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()

	name := append([]byte("Event"), 0)

	// A 2-tuple within [1,3] unpacks both items as borrowed references.
	// The items are heap strings (longer than the arena's small-string cache)
	// so their stubs are unique to this test.
	first := val.NewStringVal("abcdefgh")
	second := val.NewStringVal("ijklmnop")
	args := val.ArenaToStub(val.NewTupleVal(first, second))
	var a, b unsafe.Pointer
	out := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&a), unsafe.Pointer(&b)}

	// The tuple is longer than max: the unpack must fail and write nothing.
	ClearError()
	if rc := PyArg_UnpackTuple(args, unsafe.Pointer(&name[0]), 1, 1, unsafe.Pointer(&out[0])); rc != 0 || !HasError() {
		t.Fatalf("too-many rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()

	if rc := PyArg_UnpackTuple(args, unsafe.Pointer(&name[0]), 1, 3, unsafe.Pointer(&out[0])); rc != 1 {
		t.Fatalf("PyArg_UnpackTuple rc=%d hasErr=%v", rc, HasError())
	}
	if a == nil || b == nil {
		t.Fatalf("PyArg_UnpackTuple did not fill out-params: a=%v b=%v", a, b)
	}
	if val.ArenaFromStub(a).AsString() != "abcdefgh" || val.ArenaFromStub(b).AsString() != "ijklmnop" {
		t.Fatalf("unpacked values mismatch: a=%v b=%v", val.ArenaFromStub(a), val.ArenaFromStub(b))
	}
	_Py_DecRef(a)
	_Py_DecRef(b)
	_Py_DecRef(args)

	// Too few items -> TypeError and no out-param writes (the pre-fix shim would
	// have written through the integer `min`).
	ClearError()
	short := val.ArenaToStub(val.NewTupleVal())
	var c unsafe.Pointer
	out2 := [maxVarArgs]unsafe.Pointer{unsafe.Pointer(&c)}
	if rc := PyArg_UnpackTuple(short, unsafe.Pointer(&name[0]), 2, 3, unsafe.Pointer(&out2[0])); rc != 0 || !HasError() {
		t.Fatalf("too-few rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()
	_Py_DecRef(short)

	// Non-tuple -> TypeError.
	ClearError()
	if rc := PyArg_UnpackTuple(val.ArenaToStub(val.NoneVal()), unsafe.Pointer(&name[0]), 0, 3, unsafe.Pointer(&out2[0])); rc != 0 || !HasError() {
		t.Fatalf("non-tuple rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("PyArg_UnpackTuple leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestPyErrFormatCPython315SignatureZeroLeak covers the CPython signature
// PyObject *PyErr_Format(PyObject *exception, const char *format, ...) and the
// Go-side formatter that honours the CPython object units (%R/%S/%U/%A) that
// libc's vsnprintf cannot render. The shim used to return void and truncate.
func TestPyErrFormatCPython315SignatureZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	_ = val.ArenaShadowType(val.ValueErrorType)
	_ = val.ArenaShadowType(val.StrType)
	_ = val.ArenaShadowType(val.IntType)
	_ = val.ArenaShadowType(val.TupleType)
	h0, c0, r0 := arena.LiveCounts()
	EnableGIL()
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()

	excType := val.ArenaShadowType(val.ValueErrorType)

	cstr := append([]byte("cstr"), 0)
	ostr := val.ArenaToStub(val.NewStringVal("objectstring"))
	orepr := val.ArenaToStub(val.NewStringVal("reprstring"))
	fmtBytes := append([]byte("%s/%S/%R"), 0)
	packed := []testBuildArg{
		{Tag: testBAStr, Ptr: unsafe.Pointer(&cstr[0])},
		{Tag: testBAObj, Ptr: ostr},
		{Tag: testBAObj, Ptr: orepr},
	}
	if ret := PyErr_Format(excType, unsafe.Pointer(&fmtBytes[0]), unsafe.Pointer(&packed[0]), int64(len(packed))); ret != nil {
		t.Fatalf("PyErr_Format returned %#x, want nil", uintptr(ret))
	}
	if !HasError() {
		t.Fatal("PyErr_Format did not set an error")
	}
	exc := ErrOccurred()
	if !val.IsInstance(exc, val.ValueErrorType) {
		t.Fatalf("PyErr_Format type = %s, want ValueError", exc.Type().Name)
	}
	msg := ""
	if inst := exc.AsInstanceChecked(); inst != nil {
		if av, ok := val.ExceptionArgs(inst); ok && av.IsTuple() && len(av.AsTuple().Items) > 0 {
			msg = av.AsTuple().Items[0].AsString()
		}
	}
	if msg != "cstr/objectstring/reprstring" {
		t.Fatalf("PyErr_Format message = %q, want %q", msg, "cstr/objectstring/reprstring")
	}
	ClearError()
	_Py_DecRef(ostr)
	_Py_DecRef(orepr)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("PyErr_Format leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestPyCapsuleImportReturnsInnerPointerZeroLeak covers the CPython signature
// void *PyCapsule_Import(const char *name, int no_inherit): the function must
// hand back the capsule's inner pointer, not the capsule object itself.
func TestPyCapsuleImportReturnsInnerPointerZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()
	EnableGIL()
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()

	var payload int
	inner := unsafe.Pointer(&payload)
	cname := append([]byte("mymod.mycapsule"), 0)
	caps := PyCapsule_New(inner, unsafe.Pointer(&cname[0]), nil)
	if caps == nil {
		t.Fatal("PyCapsule_New returned nil")
	}
	// PyCapsule_New already registers the capsule under its C name.
	got := PyCapsule_Import(unsafe.Pointer(&cname[0]), 0)
	if got != inner {
		t.Fatalf("PyCapsule_Import = %#x, want inner %#x (capsule object %#x)", uintptr(got), uintptr(inner), uintptr(caps))
	}
	_Py_DecRef(caps)

	// An unknown, dot-less name -> ImportError and NULL.
	ClearError()
	missing := append([]byte("nope"), 0)
	if got := PyCapsule_Import(unsafe.Pointer(&missing[0]), 0); got != nil {
		t.Fatalf("PyCapsule_Import(unknown) = %#x, want nil", uintptr(got))
	}
	if !HasError() {
		t.Fatal("PyCapsule_Import(unknown) did not set an error")
	}
	ClearError()

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("PyCapsule_Import leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestCPython315ExtendedSymbolsZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	_ = Py_GetConstantBorrowed(0)
	_ = val.ArenaBorrowStub(val.TypeVal(val.StrType))
	_ = val.ArenaBorrowStub(val.TypeVal(val.IntType))
	h0, c0, r0 := arena.LiveCounts()
	EnableGIL()
	ctx := &val.ExecContext{}
	rel := AcquireGIL(ctx)
	defer rel()
	ClearError()

	z := PyComplex_FromDoubles(3.5, -2.25)
	var re, im float64
	PyComplex_RealAsDoublePtr(z, unsafe.Pointer(&re))
	PyComplex_ImagAsDoublePtr(z, unsafe.Pointer(&im))
	if re != 3.5 || im != -2.25 {
		t.Fatalf("complex got (%v, %v), want (3.5, -2.25)", re, im)
	}
	_Py_DecRef(z)

	d := PyDict_New()
	k := val.ArenaToStub(val.NewStringVal("a"))
	v := PyLong_FromInt32(42)
	if PyDict_SetItem(d, k, v) != 0 || PyDict_Contains(d, k) != 1 {
		t.Fatal("PyDict_Contains failed")
	}
	dc := PyDict_Copy(d)
	if PyDict_Contains(dc, k) != 1 {
		t.Fatal("PyDict_Copy missing key")
	}
	ks := PyDict_Keys(dc)
	if PyList_Size(ks) != 1 {
		t.Fatalf("PyDict_Keys len=%d", PyList_Size(ks))
	}
	_Py_DecRef(ks)
	if PyDict_DelItem(dc, k) != 0 || PyDict_Contains(dc, k) != 0 {
		t.Fatal("PyDict_DelItem failed")
	}
	if PyDict_Update(dc, d) != 0 || PyDict_Contains(dc, k) != 1 {
		t.Fatal("PyDict_Update failed")
	}
	PyDict_Clear(dc)
	if PyDict_Size(dc) != 0 {
		t.Fatal("PyDict_Clear failed")
	}
	_Py_DecRef(dc)
	_Py_DecRef(d)
	_Py_DecRef(k)
	_Py_DecRef(v)

	s := PySet_New(nil)
	sv := PyLong_FromUInt32(99)
	if PySet_Add(s, sv) != 0 || PySet_Contains(s, sv) != 1 {
		t.Fatal("PySet_New/Contains failed")
	}
	_Py_DecRef(s)
	_Py_DecRef(sv)

	lst := PyList_New(0)
	var els [4]unsafe.Pointer
	for i := range int32(4) {
		els[i] = PyLong_FromInt32(i)
		_ = PyList_Append(lst, els[i])
	}
	sl := PyList_GetSlice(lst, 1, 3)
	if PyList_Size(sl) != 2 || PyObject_LengthHint(sl, -1) != 2 {
		t.Fatalf("PyList_GetSlice/LengthHint failed: size=%d", PyList_Size(sl))
	}
	if PyIter_Check(sl) != 0 {
		t.Fatal("list should not pass PyIter_Check")
	}
	it := PyObject_GetIter(sl)
	if PyIter_Check(it) != 1 {
		t.Fatal("list iterator should pass PyIter_Check")
	}
	_Py_DecRef(it)
	_Py_DecRef(sl)
	_Py_DecRef(lst)
	for i := range els {
		_Py_DecRef(els[i])
	}

	bigBytes := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a}
	bigObj := PyLong_FromNativeBytes(unsafe.Pointer(&bigBytes[0]), uint64(len(bigBytes)), pyAsNativeBytesLittleEndian|pyAsNativeBytesUnsignedBuffer)
	if bigObj == nil {
		t.Fatal("PyLong_FromNativeBytes returned nil")
	}
	var outBuf [16]byte
	needed := PyLong_AsNativeBytes(bigObj, unsafe.Pointer(&outBuf[0]), int64(len(outBuf)), pyAsNativeBytesLittleEndian|pyAsNativeBytesUnsignedBuffer)
	if needed != 10 || outBuf[0] != 0x01 || outBuf[9] != 0x0a {
		t.Fatalf("PyLong_AsNativeBytes needed=%d buf=%x", needed, outBuf[:10])
	}
	var i64 int64
	var neg int32
	var ndigits int64
	if rc := PyLong_ExportMeta(bigObj, unsafe.Pointer(&i64), unsafe.Pointer(&neg), unsafe.Pointer(&ndigits)); rc != 1 || neg != 0 || ndigits <= 0 {
		t.Fatalf("PyLong_ExportMeta rc=%d neg=%d ndigits=%d", rc, neg, ndigits)
	}
	digits := make([]uint32, ndigits)
	if PyLong_ExportDigits(bigObj, unsafe.Pointer(&digits[0]), ndigits) != 0 {
		t.Fatal("PyLong_ExportDigits failed")
	}
	rebuilt := PyLong_FromBase30(neg, unsafe.Pointer(&digits[0]), ndigits)
	eqObj := PyObject_RichCompare(bigObj, rebuilt, pyEQ)
	if eqObj == nil || PyObject_IsTrue(eqObj) != 1 {
		t.Fatal("PyLong_FromBase30 round-trip mismatch")
	}
	_Py_DecRef(eqObj)
	_Py_DecRef(rebuilt)
	_Py_DecRef(bigObj)

	mod := val.ArenaToStub(val.NewModuleVal("m", ""))
	ak := val.ArenaToStub(val.NewStringVal("x"))
	av := PyLong_FromInt32(7)
	if PyObject_SetAttr(mod, ak, av) != 0 {
		t.Fatal("PyObject_SetAttr failed")
	}
	var gotAttr unsafe.Pointer
	if rc := PyObject_GetOptionalAttr(mod, ak, unsafe.Pointer(&gotAttr)); rc != 1 || gotAttr == nil {
		t.Fatalf("PyObject_GetOptionalAttr found rc=%d", rc)
	}
	_Py_DecRef(gotAttr)
	if PyObject_HasAttrWithError(mod, ak) != 1 {
		t.Fatal("PyObject_HasAttrWithError found != 1")
	}
	mk := val.ArenaToStub(val.NewStringVal("missing"))
	if rc := PyObject_GetOptionalAttr(mod, mk, unsafe.Pointer(&gotAttr)); rc != 0 || gotAttr != nil {
		t.Fatalf("PyObject_GetOptionalAttr missing rc=%d", rc)
	}
	if PyObject_HasAttrWithError(mod, mk) != 0 {
		t.Fatal("PyObject_HasAttrWithError missing != 0")
	}
	_Py_DecRef(mk)
	_Py_DecRef(ak)
	_Py_DecRef(av)
	_Py_DecRef(mod)

	iv := PyLong_FromInt32(5)
	intT := val.ArenaShadowType(val.IntType)
	strT := val.ArenaShadowType(val.StrType)
	if PyObject_IsInstance(iv, intT) != 1 || PyObject_IsInstance(iv, strT) != 0 ||
		PyObject_IsSubclass(intT, intT) != 1 || PyObject_IsSubclass(intT, strT) != 0 {
		t.Fatal("PyObject_IsInstance/IsSubclass failed")
	}
	_Py_DecRef(iv)
	cNone := Py_GetConstant(0)
	if cNone == nil {
		t.Fatal("Py_GetConstant(0) returned nil")
	}
	_Py_DecRef(cNone)

	fn := val.ArenaToStub(val.NewBuiltinFuncVal("echo", func(_ *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) != 2 || len(kwnames) != 1 || kwnames[0].AsString() != "b" {
			return val.Int64Val(-1)
		}
		return val.Int64Val(args[0].AsInt64() + args[1].AsInt64())
	}))
	a0 := PyLong_FromInt32(10)
	a1 := PyLong_FromInt32(32)
	callArgs := [2]unsafe.Pointer{a0, a1}
	kwKeyVal := val.InternString("b")
	kwKey := val.ArenaToStub(kwKeyVal)
	kwTuple := val.ArenaToStub(val.NewTupleVal(kwKeyVal))
	nargsfU := uint64(1) | pyVectorcallArgumentsOffset
	nargsf := int64(nargsfU)
	vres := PyObject_Vectorcall(fn, unsafe.Pointer(&callArgs[0]), nargsf, kwTuple)
	if vres == nil || PyLong_AsLong(vres) != 42 {
		t.Fatalf("PyObject_Vectorcall got %v", vres)
	}
	_Py_DecRef(vres)
	_Py_DecRef(kwTuple)
	_Py_DecRef(kwKey)
	_Py_DecRef(a0)
	_Py_DecRef(a1)
	_Py_DecRef(fn)

	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("CPython 3.15 extended symbols leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestCompactLayoutAndDictNextZeroLeak(t *testing.T) {
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	// Compact float ob_fval at offset 16 (PyFloat_AS_DOUBLE ABI layout).
	fv := val.Float64Val(98.5)
	fstub := val.ArenaToStub(fv)
	if got := *(*float64)(unsafe.Add(fstub, 16)); got != 98.5 {
		t.Fatalf("compact float ob_fval = %v, want 98.5", got)
	}
	_Py_DecRef(fstub)

	// Compact bytes ob_sval at offset 32 (PyBytes_AS_STRING ABI layout) + writeback.
	bval := val.NewBytesVal([]byte("hello"))
	bstub := val.ArenaToStub(bval)
	if got := string(unsafe.Slice((*byte)(unsafe.Add(bstub, 32)), 5)); got != "hello" {
		t.Fatalf("compact bytes ob_sval = %q, want %q", got, "hello")
	}
	*(*byte)(unsafe.Add(bstub, 32)) = 'H'
	if synced := string(val.ArenaFromStub(bstub).AsBytes().Data); synced != "Hello" {
		t.Fatalf("compact bytes writeback = %q, want %q", synced, "Hello")
	}
	_Py_DecRef(bstub)

	// Compact ASCII unicode round-trip.
	sval := val.NewStringVal("<div>Alice & Bob</div>")
	sstub := val.ArenaToStub(sval)
	if got := val.ArenaFromStub(sstub).AsString(); got != "<div>Alice & Bob</div>" {
		t.Fatalf("compact unicode round-trip = %q", got)
	}
	_Py_DecRef(sstub)

	// PyDict_Next zero-slice iteration order.
	d := PyDict_New()
	k1 := val.ArenaToStub(val.NewStringVal("a"))
	k2 := val.ArenaToStub(val.NewStringVal("b"))
	v1 := PyLong_FromInt32(1)
	v2 := PyLong_FromInt32(2)
	PyDict_SetItem(d, k1, v1)
	PyDict_SetItem(d, k2, v2)
	var pos int64
	var outK, outV unsafe.Pointer
	count := 0
	for PyDict_Next(d, unsafe.Pointer(&pos), unsafe.Pointer(&outK), unsafe.Pointer(&outV)) != 0 {
		count++
	}
	if count != 2 {
		t.Fatalf("PyDict_Next visited %d entries, want 2", count)
	}
	_Py_DecRef(k1)
	_Py_DecRef(k2)
	_Py_DecRef(v1)
	_Py_DecRef(v2)
	_Py_DecRef(d)

	// Deferred-free identity stability inside a C scope.
	d1 := val.NewDictVal(2)
	d2 := val.NewDictVal(2)
	p1 := val.ArenaToStub(d1)
	_Py_DecRef(p1)
	p2 := val.ArenaToStub(d2)
	if p1 == p2 {
		t.Fatalf("expected distinct PyObject* addresses inside C scope, both %p", p1)
	}
	_Py_DecRef(p2)

	release()
	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("compact layout / Dict_Next leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestOrjsonExtendedSymbolsZeroLeak(t *testing.T) {
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	arena := val.GetDefaultArena()

	// 1. PyErr_NewException (creates a heap PyType whose shadow is arena-cached)
	excName := append([]byte("orjson.JSONDecodeError"), 0)
	excType := PyErr_NewException(unsafe.Pointer(&excName[0]), nil, nil)
	if excType == nil {
		t.Fatal("PyErr_NewException returned nil")
	}
	_Py_DecRef(excType)

	// Warm DictType's immortal type shadow before snapshotting live counts.
	typeStub := val.ArenaToStub(val.TypeVal(val.DictType))
	h0, c0, r0 := arena.LiveCounts()

	// 2. PyDict_NewPresized + _PyDict_SetItem_KnownHash_LockHeld + PyMapping_GetItemString
	d := PyDict_NewPresized(8)
	if d == nil {
		t.Fatal("PyDict_NewPresized returned nil")
	}
	kBytes := append([]byte("alpha"), 0)
	kIntern := PyUnicode_InternFromString(unsafe.Pointer(&kBytes[0]))
	if kIntern == nil {
		t.Fatal("PyUnicode_InternFromString returned nil")
	}
	kh := Py_HashBuffer(unsafe.Pointer(&kBytes[0]), 5)
	if kh == -1 {
		t.Fatal("Py_HashBuffer returned -1")
	}
	vObj := PyLong_FromLongLong(12345)
	if PyDict_SetItemKnownHashLockHeld(d, kIntern, vObj, kh) != 0 {
		t.Fatal("PyDict_SetItemKnownHashLockHeld failed")
	}
	gotVal := PyMapping_GetItemString(d, unsafe.Pointer(&kBytes[0]))
	if gotVal == nil || val.ArenaFromStub(gotVal).AsInt64() != 12345 {
		t.Fatalf("PyMapping_GetItemString got %v, want 12345", gotVal)
	}
	_Py_DecRef(gotVal)
	_Py_DecRef(vObj)
	_Py_DecRef(kIntern)
	_Py_DecRef(d)

	// 3. PyObject_HasAttr + PyType_GetDict
	attrName := val.ArenaToStub(val.NewStringVal("keys"))
	if PyObject_HasAttr(typeStub, attrName) != 1 {
		t.Fatal("PyObject_HasAttr(dict, 'keys') != 1")
	}
	td := PyType_GetDict(typeStub)
	if td == nil {
		t.Fatal("PyType_GetDict(dict) returned nil")
	}
	_Py_DecRef(td)
	_Py_DecRef(attrName)

	// 4. _PyLong_AsByteArray (CPython 3.13+ 6-argument signature)
	bigVal := PyLong_FromLongLong(-0x01020304)
	var outBuf [8]byte
	if rc := PyLong_AsByteArray(bigVal, unsafe.Pointer(&outBuf[0]), 8, 1, 1, 1); rc != 0 {
		t.Fatalf("PyLong_AsByteArray signed negative failed: rc=%d", rc)
	}
	if outBuf[0] != 0xfc || outBuf[1] != 0xfc || outBuf[2] != 0xfd || outBuf[3] != 0xfe || outBuf[7] != 0xff {
		t.Fatalf("PyLong_AsByteArray two's complement mismatch: %x", outBuf)
	}
	_Py_DecRef(bigVal)

	// 5. _PyBytes_Resize: direct ob_sval write, shrink, grow, and error (*pv = NULL)
	bStub := PyBytes_FromStringAndSize(nil, 16)
	if bStub == nil {
		t.Fatal("PyBytes_FromStringAndSize(nil, 16) returned nil")
	}
	raw := unsafe.Slice((*byte)(unsafe.Add(bStub, 32)), 16)
	copy(raw, "hello world!!!!!")
	if rc := PyBytes_Resize(unsafe.Pointer(&bStub), 5); rc != 0 || bStub == nil {
		t.Fatalf("PyBytes_Resize shrink failed: rc=%d bStub=%p", rc, bStub)
	}
	if got := string(val.ArenaFromStub(bStub).AsBytes().Data); got != "hello" {
		t.Fatalf("PyBytes_Resize shrink data = %q, want %q", got, "hello")
	}
	if rc := PyBytes_Resize(unsafe.Pointer(&bStub), 10); rc != 0 || bStub == nil {
		t.Fatalf("PyBytes_Resize grow failed: rc=%d bStub=%p", rc, bStub)
	}
	if got := string(val.ArenaFromStub(bStub).AsBytes().Data[:5]); got != "hello" {
		t.Fatalf("PyBytes_Resize grow prefix = %q, want %q", got, "hello")
	}
	// Negative newsize must fail and set *pv = NULL.
	if rc := PyBytes_Resize(unsafe.Pointer(&bStub), -1); rc != -1 || bStub != nil {
		t.Fatalf("PyBytes_Resize(-1) = (rc=%d, bStub=%p), want (-1, nil)", rc, bStub)
	}
	ClearError()

	// 6. Compact PyMemoryView stub (PyMemoryView_Type)
	mvVal := val.NewMemoryViewVal(val.NewBytesVal([]byte("abcdef")))
	mvStub := val.ArenaToStub(mvVal)
	if mvStub == nil {
		t.Fatal("ArenaToStub(memoryview) returned nil")
	}
	_Py_DecRef(mvStub)

	release()
	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("orjson extended symbols leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestUnicodeFromFormatAndDirectTrampolinesNoLeak verifies PyUnicode_FromFormat
// specifier parity (including >32 args overflow), direct cgo trampoline table
// wiring, and exact refcount balance with zero arena leaks.
func TestUnicodeFromFormatAndDirectTrampolinesNoLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	_ = val.ArenaBorrowStub(val.NoneVal())
	_ = val.ArenaToStub(val.TypeVal(val.StrType))
	h0, c0, r0 := arena.LiveCounts()

	// PyUnicode_FromFormat occupies slot 214.
	table := BuildDispatchTable()
	if len(table) != 277 {
		t.Fatalf("BuildDispatchTable len = %d, want 277", len(table))
	}
	if table[214] == 0 {
		t.Fatal("slot 214 (PyUnicode_FromFormat) is 0")
	}
	if hasDirectCgoTrampolines {
		for _, slot := range []int{0, 2, 4, 8, 12, 14, 15, 16, 17, 18, 22, 23, 24, 28, 31, 33, 60, 61, 62, 89, 91, 92, 98, 105, 106, 110, 114, 117, 136, 145, 156, 160, 166, 181, 197, 206, 210, 212, 215, 218, 227, 229, 235, 236} {
			if table[slot] == 0 {
				t.Fatalf("hot trampoline slot %d is 0", slot)
			}
		}
	}

	// Build packed args matching shim/fython_abi3_shim.c BuildArg (32 bytes each).
	type buildArg struct {
		tag  int32
		pad  int32
		bits uint64
		ptr  unsafe.Pointer
		d    float64
	}
	sObj := val.ArenaToStub(val.NewStringVal("hi"))
	cstr := append([]byte("world"), 0)
	fb := append([]byte("fallback"), 0)
	fmtBytes := append([]byte("NativeEvent(path=%R, inode=%llu, flags=%#x, id=%d, s=%s, u=%U, v1=%V, v2=%V, ch=%c, pct=%%)"), 0)
	args := []buildArg{
		{tag: 3, ptr: sObj},
		{tag: 1, bits: 1234567890123},
		{tag: 1, bits: 0x2a},
		{tag: 0, bits: 7},
		{tag: 4, ptr: unsafe.Pointer(&cstr[0])},
		{tag: 3, ptr: sObj},
		{tag: 3, ptr: sObj},
		{tag: 4, ptr: unsafe.Pointer(&fb[0])},
		{tag: 3, ptr: nil},
		{tag: 4, ptr: unsafe.Pointer(&fb[0])},
		{tag: 0, bits: 'Z'},
	}
	out := PyUnicode_FromFormat(unsafe.Pointer(&fmtBytes[0]), unsafe.Pointer(&args[0]), int64(len(args)))
	if out == nil {
		t.Fatal("PyUnicode_FromFormat returned nil")
	}
	want := `NativeEvent(path='hi', inode=1234567890123, flags=0x2a, id=7, s=world, u=hi, v1=hi, v2=fallback, ch=Z, pct=%)`
	if got := val.ArenaFromStub(out).AsString(); got != want {
		t.Fatalf("PyUnicode_FromFormat = %q, want %q", got, want)
	}
	_Py_DecRef(out)

	// Verify >32 argument overflow works without truncation (40 ints).
	var fmt40 []byte
	var args40 []buildArg
	var want40 strings.Builder
	for i := range 40 {
		if i > 0 {
			fmt40 = append(fmt40, ',')
			want40.WriteByte(',')
		}
		fmt40 = append(fmt40, '%', 'd')
		args40 = append(args40, buildArg{tag: 0, bits: uint64(i)})
		want40.WriteString(strconv.Itoa(i))
	}
	fmt40 = append(fmt40, 0)
	out40 := PyUnicode_FromFormat(unsafe.Pointer(&fmt40[0]), unsafe.Pointer(&args40[0]), int64(len(args40)))
	if out40 == nil {
		t.Fatal("PyUnicode_FromFormat(>32 args) returned nil")
	}
	if got := val.ArenaFromStub(out40).AsString(); got != want40.String() {
		t.Fatalf("PyUnicode_FromFormat(>32 args) = %q, want %q", got, want40.String())
	}
	_Py_DecRef(out40)
	_Py_DecRef(sObj)

	release()
	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("PyUnicode_FromFormat/trampoline leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestNextTierExtensionCAPIAndZeroLeak verifies the C-API slots added for
// rpds-py, jsonschema, regex, and shared Cython extensions with zero arena leaks.
func TestNextTierExtensionCAPIAndZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	_ = val.ArenaBorrowStub(val.NoneVal())
	_ = val.ArenaToStub(val.TypeVal(val.StrType))
	h0, c0, r0 := arena.LiveCounts()

	// PyObject_RichCompareBool
	a := val.ArenaToStub(val.Int64Val(10))
	b := val.ArenaToStub(val.Int64Val(10))
	c := val.ArenaToStub(val.Int64Val(20))
	if PyObject_RichCompareBool(a, b, 2) != 1 || PyObject_RichCompareBool(a, c, 2) != 0 || PyObject_RichCompareBool(a, c, 0) != 1 {
		t.Fatal("PyObject_RichCompareBool mismatch")
	}
	_Py_DecRef(a)
	_Py_DecRef(b)
	_Py_DecRef(c)

	// PyTuple_GetSlice
	tup := PyTuple_New(4)
	for i := range int64(4) {
		it := val.ArenaToStub(val.Int64Val(i + 1))
		PyTuple_SetItem(tup, i, it)
	}
	sl := PyTuple_GetSlice(tup, 1, 3)
	if PyTuple_Size(sl) != 2 {
		t.Fatalf("PyTuple_GetSlice size = %d, want 2", PyTuple_Size(sl))
	}
	_Py_DecRef(sl)
	_Py_DecRef(tup)

	// PyUnicode_FromKindAndData (kinds 1, 2, 4), GetLength, Substring, Concat, Join, FindChar, FromOrdinal
	u1buf := []byte{'c', 'a', 'f', 0xE9}
	u1 := PyUnicode_FromKindAndData(1, unsafe.Pointer(&u1buf[0]), int64(len(u1buf)))
	if PyUnicode_GetLength(u1) != 4 || val.ArenaFromStub(u1).AsString() != "café" {
		t.Fatalf("kind 1 mismatch: %q", val.ArenaFromStub(u1).AsString())
	}
	u2buf := []uint16{'a', 0x03B1, 'z'}
	u2 := PyUnicode_FromKindAndData(2, unsafe.Pointer(&u2buf[0]), int64(len(u2buf)))
	if PyUnicode_GetLength(u2) != 3 || val.ArenaFromStub(u2).AsString() != "aαz" {
		t.Fatalf("kind 2 mismatch: %q", val.ArenaFromStub(u2).AsString())
	}
	u4buf := []uint32{'x', 0x1F600, 'y'}
	u4 := PyUnicode_FromKindAndData(4, unsafe.Pointer(&u4buf[0]), int64(len(u4buf)))
	if PyUnicode_GetLength(u4) != 3 || val.ArenaFromStub(u4).AsString() != "x😀y" {
		t.Fatalf("kind 4 mismatch: %q", val.ArenaFromStub(u4).AsString())
	}
	sub := PyUnicode_Substring(u4, 1, 2)
	if val.ArenaFromStub(sub).AsString() != "😀" {
		t.Fatalf("PyUnicode_Substring mismatch: %q", val.ArenaFromStub(sub).AsString())
	}
	if PyUnicode_FindChar(u4, 0x1F600, 0, 3, 1) != 1 || PyUnicode_FindChar(u4, 'z', 0, 3, 1) != -1 {
		t.Fatal("PyUnicode_FindChar mismatch")
	}
	ord := PyUnicode_FromOrdinal('Ω')
	if val.ArenaFromStub(ord).AsString() != "Ω" {
		t.Fatal("PyUnicode_FromOrdinal mismatch")
	}
	cat := PyUnicode_Concat(u1, ord)
	if val.ArenaFromStub(cat).AsString() != "caféΩ" {
		t.Fatal("PyUnicode_Concat mismatch")
	}
	sep := val.ArenaToStub(val.NewStringVal("-"))
	seq := PyList_New(2)
	PyList_SetItem(seq, 0, u1)
	PyList_SetItem(seq, 1, ord)
	joined := PyUnicode_Join(sep, seq)
	if val.ArenaFromStub(joined).AsString() != "café-Ω" {
		t.Fatalf("PyUnicode_Join mismatch: %q", val.ArenaFromStub(joined).AsString())
	}
	if PyList_Reverse(seq) != 0 {
		t.Fatal("PyList_Reverse failed")
	}
	_Py_DecRef(joined)
	_Py_DecRef(seq)
	_Py_DecRef(sep)
	_Py_DecRef(cat)
	_Py_DecRef(sub)
	_Py_DecRef(u4)
	_Py_DecRef(u2)
	_Py_DecRef(u1)

	// PyUnicode_DecodeLatin1, DecodeUTF8, Format, PyObject_Format
	l1 := []byte{0xE9}
	dl1 := PyUnicode_DecodeLatin1(unsafe.Pointer(&l1[0]), 1, nil)
	if val.ArenaFromStub(dl1).AsString() != "é" {
		t.Fatal("PyUnicode_DecodeLatin1 mismatch")
	}
	badUTF8 := []byte{0xFF}
	rep := []byte("replace\x00")
	du8 := PyUnicode_DecodeUTF8(unsafe.Pointer(&badUTF8[0]), 1, unsafe.Pointer(&rep[0]))
	if val.ArenaFromStub(du8).AsString() != "\uFFFD" {
		t.Fatal("PyUnicode_DecodeUTF8 replace mismatch")
	}
	fmtStr := val.ArenaToStub(val.NewStringVal("n=%d"))
	arg := val.ArenaToStub(val.Int64Val(7))
	fmtd := PyUnicode_Format(fmtStr, arg)
	if val.ArenaFromStub(fmtd).AsString() != "n=7" {
		t.Fatalf("PyUnicode_Format mismatch: %q", val.ArenaFromStub(fmtd).AsString())
	}
	ofmt := PyObject_Format(arg, nil)
	if val.ArenaFromStub(ofmt).AsString() != "7" {
		t.Fatal("PyObject_Format mismatch")
	}
	_Py_DecRef(ofmt)
	_Py_DecRef(fmtd)
	_Py_DecRef(arg)
	_Py_DecRef(fmtStr)
	_Py_DecRef(du8)
	_Py_DecRef(dl1)

	// PyLong_AsSize_t, AsUnsignedLong, AsInt, FromString, FromUnicodeObject
	numCStr := []byte("12345\x00")
	li := PyLong_FromString(unsafe.Pointer(&numCStr[0]), nil, 10)
	if PyLong_AsSize_t(li) != 12345 || PyLong_AsUnsignedLong(li) != 12345 || PyLong_AsInt(li) != 12345 {
		t.Fatal("PyLong conversions mismatch")
	}
	us := val.ArenaToStub(val.NewStringVal("ff"))
	lhex := PyLong_FromUnicodeObject(us, 16)
	if PyLong_AsInt(lhex) != 255 {
		t.Fatal("PyLong_FromUnicodeObject mismatch")
	}
	_Py_DecRef(lhex)
	_Py_DecRef(us)
	_Py_DecRef(li)

	// PyBytes_FromObject
	ba := val.ArenaToStub(val.NewBytesVal([]byte("ok")))
	bcopy := PyBytes_FromObject(ba)
	if PyBytes_Size(bcopy) != 2 {
		t.Fatal("PyBytes_FromObject mismatch")
	}
	_Py_DecRef(bcopy)
	_Py_DecRef(ba)

	// Dict helpers: PyDict_GetItem, KnownHash, SetDefault, SetDefaultRef, Pop, Arg_Validate, Mapping_Keys/Values
	d := PyDict_New()
	k := val.ArenaToStub(val.NewStringVal("k"))
	v := val.ArenaToStub(val.Int64Val(42))
	if PyArg_ValidateKeywordArguments(d) != 1 {
		t.Fatal("PyArg_ValidateKeywordArguments empty failed")
	}
	var res unsafe.Pointer
	if rc := PyDict_SetDefaultRef(d, k, v, unsafe.Pointer(&res)); rc != 0 || PyLong_AsInt(res) != 42 {
		t.Fatalf("PyDict_SetDefaultRef insert failed: rc=%d", rc)
	}
	_Py_DecRef(res)
	if PyDict_GetItem(d, k) == nil || PyDict_GetItemKnownHash(d, k, 0) == nil {
		t.Fatal("PyDict_GetItem/KnownHash missed key")
	}
	if PyDict_SetDefault(d, k, v) == nil {
		t.Fatal("PyDict_SetDefault returned nil")
	}
	keys := PyMapping_Keys(d)
	vals := PyMapping_Values(d)
	if PyList_Size(keys) != 1 || PyList_Size(vals) != 1 {
		t.Fatal("PyMapping_Keys/Values mismatch")
	}
	_Py_DecRef(vals)
	_Py_DecRef(keys)
	if rc := PyDict_Pop(d, k, unsafe.Pointer(&res)); rc != 1 || PyLong_AsInt(res) != 42 {
		t.Fatalf("PyDict_Pop failed: rc=%d", rc)
	}
	_Py_DecRef(res)
	if rc := PyDict_Pop(d, k, unsafe.Pointer(&res)); rc != 0 || res != nil {
		t.Fatalf("PyDict_Pop missing failed: rc=%d res=%p", rc, res)
	}
	_Py_DecRef(v)
	_Py_DecRef(k)
	_Py_DecRef(d)

	// PyNumber_InPlaceAdd
	x := val.ArenaToStub(val.Int64Val(3))
	y := val.ArenaToStub(val.Int64Val(4))
	sum := PyNumber_InPlaceAdd(x, y)
	if PyLong_AsInt(sum) != 7 {
		t.Fatal("PyNumber_InPlaceAdd mismatch")
	}
	_Py_DecRef(sum)
	_Py_DecRef(y)
	_Py_DecRef(x)

	release()
	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("next-tier C-API leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestTypeMetadataAndMethodLayoutZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	EnableGIL()
	release := AcquireGIL(&val.ExecContext{})

	// PyErr_Occurred returns the exception type, not the instance.
	ClearError()
	pyErrSetString(val.ValueErrorType, "boom")
	occ := PyErr_Occurred()
	if occ == nil {
		t.Fatal("PyErr_Occurred returned nil")
	}
	if occ != val.ArenaShadowType(val.ValueErrorType) {
		t.Fatalf("PyErr_Occurred returned %p, want ValueErrorType shadow %p", occ, val.ArenaShadowType(val.ValueErrorType))
	}
	ClearError()

	// PyType_Type shadow block metadata (basicsize=944, itemsize=40, Py_TPFLAGS_READY).
	populateShadowTypeCallbacks(val.TypeType)
	typeShadow := val.ArenaShadowType(val.TypeType)
	if typeShadow == nil {
		t.Fatal("TypeType shadow is nil")
	}
	if bs := *(*int64)(unsafe.Add(typeShadow, 32)); bs != 944 {
		t.Fatalf("PyType_Type tp_basicsize = %d, want 944", bs)
	}
	if is := *(*int64)(unsafe.Add(typeShadow, 40)); is != 40 {
		t.Fatalf("PyType_Type tp_itemsize = %d, want 40", is)
	}
	if flags := *(*uint64)(unsafe.Add(typeShadow, 168)); flags&0x1000 == 0 {
		t.Fatalf("PyType_Type missing Py_TPFLAGS_READY: flags=0x%x", flags)
	}
	if *(*unsafe.Pointer)(unsafe.Add(typeShadow, 264)) == nil {
		t.Fatal("PyType_Type tp_dict is nil")
	}
	if *(*unsafe.Pointer)(unsafe.Add(typeShadow, 336)) == nil {
		t.Fatal("PyType_Type tp_bases is nil")
	}
	if *(*unsafe.Pointer)(unsafe.Add(typeShadow, 344)) == nil {
		t.Fatal("PyType_Type tp_mro is nil")
	}

	// PyType_FromSpecWithBases accepts a single PyTypeObject* as bases.
	baseName := []byte("SingleBaseHeap\x00")
	var spec struct {
		name      unsafe.Pointer
		basicsize int32
		itemsize  int32
		flags     uint32
		pad       uint32
		slots     unsafe.Pointer
	}
	var emptySlots [2]uintptr
	spec.name = unsafe.Pointer(&baseName[0])
	spec.slots = unsafe.Pointer(&emptySlots[0])
	baseObj := PyType_FromSpecWithBases(unsafe.Pointer(&spec), typeShadow)
	if baseObj == nil {
		t.Fatal("PyType_FromSpecWithBases with single PyTypeObject* base failed")
	}
	if bs := *(*int64)(unsafe.Add(baseObj, 32)); bs != 944 {
		t.Fatalf("derived metatype tp_basicsize = %d, want 944", bs)
	}
	_Py_DecRef(baseObj)

	// Measure zero-leak on PyMethod_New + PyErr_Occurred after immortal type metadata is initialized.
	h0, c0, r0 := arena.LiveCounts()
	fnVal := val.NewBuiltinFuncVal("echo", func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) > 0 {
			return args[0]
		}
		return val.NoneVal()
	})
	fnStub := val.ArenaToStub(fnVal)
	selfStub := val.ArenaToStub(val.Int64Val(7))
	methStub := PyMethod_New(fnStub, selfStub)
	if methStub == nil {
		t.Fatal("PyMethod_New returned nil")
	}
	if *(*unsafe.Pointer)(unsafe.Add(methStub, 16)) == nil {
		t.Fatal("PyMethod_New im_func (+16) is nil")
	}
	if *(*unsafe.Pointer)(unsafe.Add(methStub, 24)) == nil {
		t.Fatal("PyMethod_New im_self (+24) is nil")
	}
	_Py_DecRef(methStub)
	_Py_DecRef(selfStub)
	_Py_DecRef(fnStub)

	release()
	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("method layout leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestExternalStubAndSetAttrDeleteNoLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	var fakeObj [8]uint64
	tpStub := val.ArenaToStub(val.TypeVal(val.ObjectType))
	op := PyObject_Init(unsafe.Pointer(&fakeObj[0]), tpStub)
	if op != unsafe.Pointer(&fakeObj[0]) {
		t.Fatalf("PyObject_Init returned %p, want %p", op, &fakeObj[0])
	}
	v := val.ArenaFromStub(op)
	if v.Kind() != val.KindNative {
		t.Fatalf("expected KindNative for registered external stub, got %v", v.Kind())
	}
	_Py_DecRef(op)
	_Py_DecRef(tpStub)

	// PyObject_SetAttr with NULL deletes attribute cleanly.
	modVal := val.NewModuleVal("tmp_del_test", "")
	modStub := val.ArenaToStub(modVal)
	keyStub := val.ArenaToStub(val.NewStringVal("x"))
	valStub := val.ArenaToStub(val.Int64Val(99))
	if rc := PyObject_SetAttr(modStub, keyStub, valStub); rc != 0 {
		t.Fatalf("PyObject_SetAttr set rc=%d", rc)
	}
	if rc := PyObject_SetAttr(modStub, keyStub, nil); rc != 0 {
		t.Fatalf("PyObject_SetAttr delete rc=%d", rc)
	}
	if _, ok := modVal.AsModule().Dict.Get(val.InternString("x")); ok {
		t.Fatal("expected attribute x to be deleted")
	}
	_Py_DecRef(valStub)
	_Py_DecRef(keyStub)
	_Py_DecRef(modStub)

	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("external stub/setattr leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestCDeallocHookSkipsNonNativeCustomStub(t *testing.T) {
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	// Ensure BoundMethodType uses a custom payload stub (basicsize >= 48).
	if val.BoundMethodType.Basicsize < 48 {
		val.BoundMethodType.Basicsize = 48
	}
	target := val.NewDictVal(4)
	fn := val.NewBuiltinFuncVal("echo_self", func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		return args[0]
	})
	bm := val.NewBoundMethodVal(target, fn)
	origSelf := bm.AsBoundMethod().Self

	stub := val.ArenaToStub(bm)
	if stub == nil {
		t.Fatal("ArenaToStub(boundMethod) returned nil")
	}
	// Dropping the custom stub triggers DeallocStub -> CDeallocHook.
	// Before the KindNative guard, CDeallocHook wrote DeallocCalled=true (0x01)
	// at offset +24, corrupting the low byte of bm.Self.ptr.
	_Py_DecRef(stub)

	gotSelf := bm.AsBoundMethod().Self
	if gotSelf.HeaderPtr() != origSelf.HeaderPtr() {
		t.Fatalf("bm.Self.ptr corrupted after custom stub dealloc: got %p, want %p", gotSelf.HeaderPtr(), origSelf.HeaderPtr())
	}

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("bound method custom stub leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestTypeShadowMROTupleAndModuleNotFoundZeroLeak(t *testing.T) {
	_ = val.ArenaBorrowStub(val.NoneVal())
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	base := val.MustNewType("mro_base_test", []*val.PyType{val.ObjectType}, nil)
	sub := val.MustNewType("mro_sub_test", []*val.PyType{base}, nil)
	baseShadow := val.ArenaShadowType(base)
	mroTuple := val.ArenaToStub(val.NewTupleVal(val.TypeVal(sub), val.TypeVal(base), val.TypeVal(val.ObjectType)))
	gotBase := *(*unsafe.Pointer)(unsafe.Add(mroTuple, 0x20+8))
	if gotBase != baseShadow {
		t.Fatalf("tp_mro tuple item[1] = %p, want shadow type %p", gotBase, baseShadow)
	}
	_Py_DecRef(mroTuple)

	// PyImport_Import must preserve ModuleNotFoundError prefix.
	prevImport := importFunc
	importFuncMu.Lock()
	importFunc = func(ctx *val.ExecContext, name string) (val.Value, error) {
		return val.NoneVal(), errSimple("ModuleNotFoundError: No module named '" + name + "'")
	}
	importFuncMu.Unlock()
	defer func() {
		importFuncMu.Lock()
		importFunc = prevImport
		importFuncMu.Unlock()
	}()
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	missingName := val.ArenaToStub(val.NewStringVal("definitely_missing_ext_mod"))
	res := PyImport_Import(missingName)
	_Py_DecRef(missingName)
	if res != nil {
		t.Fatal("expected nil from PyImport_Import for missing module")
	}
	if !ctx.HasException() || !val.IsInstance(ctx.ActiveException, val.ModuleNotFoundErrorType) {
		t.Fatalf("expected ModuleNotFoundError, got %v", ctx.ActiveException)
	}
	ctx.ClearException()
	release()

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("type shadow MRO / ModuleNotFoundError leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestShadowTypeMROAndTstateExcSyncZeroLeak(t *testing.T) {
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	defer release()

	// Python subclass of a C-extension base with a pure-Python mixin ahead in bases
	// must populate tp_base (solid base) and tp_mro (+0x158) on its shadow PyTypeObject.
	mixin := val.MustNewType("Mixin", []*val.PyType{val.ObjectType}, val.NewDictVal(2).AsDict())
	cBase := val.MustNewType("CBase", []*val.PyType{val.ObjectType}, val.NewDictVal(2).AsDict())
	cBase.Basicsize = 64
	cBase.Flags |= val.FlagHasCExtBase
	sub := val.MustNewType("Sub", []*val.PyType{mixin, cBase}, val.NewDictVal(2).AsDict())

	subBlk := val.ArenaShadowType(sub)
	cBaseBlk := val.ArenaShadowType(cBase)
	if subBlk == nil || cBaseBlk == nil {
		t.Fatal("shadow type block is nil")
	}
	tpBase := *(*unsafe.Pointer)(unsafe.Add(subBlk, 256))
	if tpBase != cBaseBlk {
		t.Fatalf("shadow tp_base = %p, want solid C base %p", tpBase, cBaseBlk)
	}
	tpMRO := *(*unsafe.Pointer)(unsafe.Add(subBlk, 344))
	if tpMRO == nil {
		t.Fatal("shadow tp_mro (+0x158) is NULL")
	}
	if PyType_IsSubtype(subBlk, cBaseBlk) != 1 {
		t.Fatal("PyType_IsSubtype(sub, cBase) = 0, want 1")
	}

	// Clearing tstate->current_exception inline must reconcile Go's HasError() to false.
	d := val.ArenaToStub(val.NewDictVal(2))
	k := val.ArenaToStub(val.NewStringVal("missing"))
	if got := PyObject_GetItem(d, k); got != nil {
		t.Fatalf("expected NULL for missing key, got %p", got)
	}
	if !HasError() {
		t.Fatal("expected HasError() == true after missing PyObject_GetItem")
	}
	PyErr_Clear()
	if HasError() {
		t.Fatal("expected HasError() == false after PyErr_Clear")
	}
	_Py_DecRef(k)
	_Py_DecRef(d)
}

func TestInitInheritanceIterNextAndExcFlagZeroLeak(t *testing.T) {
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	defer release()
	arena := val.GetDefaultArena()

	// 1. Inherited tp_init (+296) must not be overwritten by genericTpInitCb.
	sentinel := val.ArenaShadowType(val.ObjectType)
	if sentinel == nil {
		t.Fatal("object shadow type is nil")
	}
	base, err := val.NewType("test_init_base", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType base: %v", err)
	}
	base.Native = &val.NativeTypeInfo{CInit: sentinel}
	sub, err := val.NewType("test_init_sub", []*val.PyType{base}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType sub: %v", err)
	}
	subBlk := val.ArenaShadowType(sub)
	if subBlk == nil {
		t.Fatal("sub shadow type is nil")
	}
	*(*uintptr)(unsafe.Add(subBlk, 296)) = 0
	populateShadowTypeCallbacks(sub)
	if got := *(*unsafe.Pointer)(unsafe.Add(subBlk, 296)); got != sentinel {
		t.Fatalf("sub shadow tp_init = %p, want inherited %p", got, sentinel)
	}

	// 2. populateTypeMetaFields propagates Py_TPFLAGS_BASE_EXC_SUBCLASS (1<<30).
	excSub, err := val.NewType("test_exc_sub", []*val.PyType{val.ValueErrorType}, val.NewDictVal(2).AsDict())
	if err != nil {
		t.Fatalf("NewType excSub: %v", err)
	}
	excBlk := val.ArenaShadowType(excSub)
	*(*uint64)(unsafe.Add(excBlk, 168)) = 0
	populateTypeMetaFields(excSub, excBlk)
	if PyType_GetFlags(excBlk)&pyTPFlagsBaseExcSubclass == 0 {
		t.Fatal("expected Py_TPFLAGS_BASE_EXC_SUBCLASS (1<<30) on Exception subclass shadow")
	}

	// 3. PyObject_GetIter populates tp_iternext (+224) on iterator shadow types.
	// Snapshot LiveCounts after immortal shadow metadata creation above.
	h0, c0, r0 := arena.LiveCounts()
	d := val.NewDictVal(2)
	d.AsDict().Set(val.InternString("a"), val.Int64Val(1))
	dStub := val.ArenaToStub(d)
	itStub := PyObject_GetIter(dStub)
	if itStub == nil {
		t.Fatal("PyObject_GetIter(dict) returned nil")
	}
	itType := *(*unsafe.Pointer)(unsafe.Add(itStub, 8))
	if itType == nil || *(*uintptr)(unsafe.Add(itType, 224)) == 0 {
		t.Fatal("expected non-zero tp_iternext (+224) on iterator shadow type")
	}
	_Py_DecRef(itStub)
	_Py_DecRef(dStub)

	// 4. PyIter_NextItem clears StopIteration raised via ctx.Raise and returns 0.
	stopType, err := val.NewType("test_stop_iter", []*val.PyType{val.ObjectType}, val.NewDictVal(2).AsDict())
	if err != nil {
		t.Fatalf("NewType stopType: %v", err)
	}
	stopType.Dict.Set(val.InternString("__next__"), val.NewBuiltinFuncVal("test_stop_iter.__next__", func(c *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		c.Raise(val.NewException(val.StopIterationType, ""))
		return val.NoneVal()
	}))
	stopStub := val.ArenaToStub(val.NewInstanceOfType(stopType))
	var item unsafe.Pointer
	rc := PyIter_NextItem(stopStub, unsafe.Pointer(&item))
	if rc != 0 || ctx.HasException() {
		t.Fatalf("PyIter_NextItem with ctx.Raise(StopIteration): rc=%d hasExc=%v, want 0/false", rc, ctx.HasException())
	}
	_Py_DecRef(stopStub)

	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestCompactListStubMirrorsGoSideMutations verifies the general invariant that
// a Go-side list mutation performed through the Python-level list API (which
// does not route through the PyList_* C-API entry points) is mirrored into the
// compact PyListObject stub, so C/Cython inline PyList_GET_SIZE/GET_ITEM reads
// observe the mutated list. Regression for a stale ob_item/ob_size after
// `del lst[:k]`, which made lxml iterparse re-yield the first queued events.
func TestCompactListStubMirrorsGoSideMutations(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	l := val.NewListVal(val.Int64Val(0), val.Int64Val(1), val.Int64Val(2), val.Int64Val(3))
	stub := val.ArenaToStub(l)
	lst := l.AsList()

	// Simulate `del l[:2]` then the general Go->stub sync each mutator performs.
	lst.Items = lst.Items[2:]
	val.ArenaSyncListFromGo(l)
	if got := *(*int64)(unsafe.Add(stub, 16)); got != 2 {
		t.Fatalf("stub ob_size after del l[:2] = %d, want 2", got)
	}
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(stub, 24))
	for i, want := range []int64{2, 3} {
		el := val.ArenaFromStub(*(*unsafe.Pointer)(unsafe.Add(itemsPtr, i*8)))
		if !el.IsInt64() || el.AsInt64() != want {
			t.Fatalf("stub ob_item[%d] = %v, want %d", i, el, want)
		}
	}
	sl := PyList_GetSlice(stub, 0, 2)
	if got := val.ArenaFromStub(sl).AsList().Len(); got != 2 {
		t.Fatalf("PyList_GetSlice len after sync = %d, want 2", got)
	}
	_Py_DecRef(sl)

	// Simulate `lst.pop(0)` then sync.
	lst.Items = lst.Items[1:]
	val.ArenaSyncListFromGo(l)
	if got := *(*int64)(unsafe.Add(stub, 16)); got != 1 {
		t.Fatalf("stub ob_size after pop = %d, want 1", got)
	}
	if el := val.ArenaFromStub(*(*unsafe.Pointer)(*(*unsafe.Pointer)(unsafe.Add(stub, 24)))); !el.IsInt64() || el.AsInt64() != 3 {
		t.Fatalf("stub ob_item[0] after pop = %v, want 3", el)
	}

	// Repeated Go->stub syncs of the same list must neither inflate refcounts nor leak.
	el3 := *(*unsafe.Pointer)(*(*unsafe.Pointer)(unsafe.Add(stub, 24)))
	rcBefore := *(*int64)(el3)
	hs0, cs0, rs0 := arena.LiveCounts()
	for range 64 {
		val.ArenaSyncListFromGo(l)
	}
	if rcAfter := *(*int64)(el3); rcAfter != rcBefore {
		t.Fatalf("repeated Go->stub sync inflated refcnt: before=%d after=%d", rcBefore, rcAfter)
	}
	hs1, cs1, rs1 := arena.LiveCounts()
	if hs1 != hs0 || cs1 != cs0 || rs1 != rs0 {
		t.Fatalf("repeated Go->stub sync leaked: before=(%d,%d,%d) after=(%d,%d,%d)", hs0, cs0, rs0, hs1, cs1, rs1)
	}

	// Simulate `lst.clear()` then sync; dropped item stubs must be released.
	lst.Items = lst.Items[:0]
	val.ArenaSyncListFromGo(l)
	if got := *(*int64)(unsafe.Add(stub, 16)); got != 0 {
		t.Fatalf("stub ob_size after clear = %d, want 0", got)
	}
	_Py_DecRef(stub)
	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("list stub arena leak after clear+decref: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestListPopRetainsPoppedStub verifies the CPython list_pop ownership
// invariant: ArenaSyncListFromGoRetain updates ob_size/ob_item without
// decref'ing the popped element's stub to zero before returning it to C.
func TestListPopRetainsPoppedStub(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	l := val.NewListVal(val.Int64Val(77))
	stub := val.ArenaToStub(l)
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(stub, 24))
	elStub := *(*unsafe.Pointer)(itemsPtr)
	rcBefore := *(*int64)(elStub)

	lst := l.AsList()
	popped := lst.Items[0]
	lst.Items = lst.Items[:0]
	val.ArenaSyncListFromGoRetain(l, popped)

	if got := *(*int64)(unsafe.Add(stub, 16)); got != 0 {
		t.Fatalf("stub ob_size after pop = %d, want 0", got)
	}
	if rcAfter := *(*int64)(elStub); rcAfter != rcBefore {
		t.Fatalf("popped element stub refcnt = %d, want %d (must be retained for caller)", rcAfter, rcBefore)
	}
	if got := val.ArenaFromStub(elStub); !got.IsInt64() || got.AsInt64() != 77 {
		t.Fatalf("popped element stub value = %v, want 77", got)
	}

	_Py_DecRef(elStub)
	_Py_DecRef(stub)
	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("list pop retain arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestUnicodeSubclassTpNewPreservesPayload verifies that PyUnicode_Type.tp_new
// called directly for a C-extension subclass of str preserves both the unicode
// payload and the subclass ob_type/MRO identity with zero arena leaks.
func TestUnicodeSubclassTpNewPreservesPayload(t *testing.T) {
	arena := val.GetDefaultArena()
	sub, err := val.NewType("test_unicode_sub", []*val.PyType{val.StrType}, val.NewDictVal(2).AsDict())
	if err != nil {
		t.Fatalf("NewType: %v", err)
	}
	sub.Basicsize = 88
	sub.Flags |= val.FlagHasCExtBase
	subShadow := val.ArenaShadowType(sub)
	populateShadowTypeCallbacks(sub)
	h0, c0, r0 := arena.LiveCounts()

	uniShadow := val.ArenaShadowType(val.StrType)
	tpNew := *(*uintptr)(unsafe.Add(uniShadow, 312))
	if tpNew == 0 {
		t.Fatal("PyUnicode_Type.tp_new (+312) is NULL")
	}

	args := PyTuple_New(1)
	argStr := val.ArenaToStub(val.NewStringVal("hello"))
	_ = PyTuple_SetItem(args, 0, argStr) // steals argStr ref
	res := goTpNew(subShadow, args, nil)
	_Py_DecRef(args)
	if res == nil {
		t.Fatal("goTpNew returned nil for str subclass")
	}
	if gotType := *(*unsafe.Pointer)(unsafe.Add(res, 8)); gotType != subShadow {
		t.Fatalf("subclass ob_type = %p, want %p", gotType, subShadow)
	}
	if gotLen := *(*int64)(unsafe.Add(res, 0x10)); gotLen != 5 {
		t.Fatalf("subclass unicode length = %d, want 5", gotLen)
	}
	gv := val.ArenaFromStub(res)
	if !gv.IsAnyString() || gv.AsString() != "hello" {
		t.Fatalf("subclass Go value = %v, want 'hello'", gv)
	}
	if gv.Type() != sub {
		t.Fatalf("subclass Go type = %v, want %v", gv.Type(), sub)
	}
	_Py_DecRef(res)
	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("unicode subclass tp_new arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestCompactListStubSyncAndInheritedTpNew(t *testing.T) {
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	// 1. PyList_Append syncs inline ob_size (+16) and ob_item (+24).
	lst := PyList_New(0)
	if lst == nil {
		t.Fatal("PyList_New(0) returned nil")
	}
	v1 := val.ArenaToStub(val.Int64Val(11))
	v2 := val.ArenaToStub(val.Int64Val(22))
	if PyList_Append(lst, v1) != 0 || PyList_Append(lst, v2) != 0 {
		t.Fatal("PyList_Append failed")
	}
	_Py_DecRef(v1)
	_Py_DecRef(v2)
	if got := *(*int64)(unsafe.Add(lst, 16)); got != 2 {
		t.Fatalf("inline ob_size after PyList_Append = %d, want 2", got)
	}
	itemsPtr := *(*unsafe.Pointer)(unsafe.Add(lst, 24))
	if itemsPtr == nil {
		t.Fatal("inline ob_item is NULL after PyList_Append")
	}
	if el := val.ArenaFromStub(*(*unsafe.Pointer)(itemsPtr)); el.AsInt64() != 11 {
		t.Fatalf("inline ob_item[0] = %v, want 11", el)
	}

	// 2. PyList_Reverse reverses inline ob_item in place.
	if PyList_Reverse(lst) != 0 {
		t.Fatal("PyList_Reverse failed")
	}
	itemsPtr = *(*unsafe.Pointer)(unsafe.Add(lst, 24))
	if el := val.ArenaFromStub(*(*unsafe.Pointer)(itemsPtr)); el.AsInt64() != 22 {
		t.Fatalf("inline ob_item[0] after reverse = %v, want 22", el)
	}

	// 3. Shrinking ob_size in C (after decref'ing dropped slots) truncates/clears the Go list.
	itemsPtr = *(*unsafe.Pointer)(unsafe.Add(lst, 24))
	_Py_DecRef(*(*unsafe.Pointer)(unsafe.Add(itemsPtr, 8)))
	*(*int64)(unsafe.Add(lst, 16)) = 1
	val.ArenaSyncListStub(lst)
	if PyList_Size(lst) != 1 {
		t.Fatalf("PyList_Size after shrink to 1 = %d, want 1", PyList_Size(lst))
	}
	_Py_DecRef(*(*unsafe.Pointer)(itemsPtr))
	*(*int64)(unsafe.Add(lst, 16)) = 0
	val.ArenaSyncListStub(lst)
	if PyList_Size(lst) != 0 {
		t.Fatalf("PyList_Size after shrink to 0 = %d, want 0", PyList_Size(lst))
	}
	_Py_DecRef(lst)
	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("list stub arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}

	// 4. populateShadowTypeCallbacks inherits CNew/CInit even when shadow defaults are stamped.
	ensureGenericTpCallbacks()
	base, err := val.NewType("test_native_base_slots", []*val.PyType{val.ObjectType}, val.NewDictVal(2).AsDict())
	if err != nil {
		t.Fatalf("NewType base: %v", err)
	}
	// Use non-Go shadow type pointers as distinct sentinel values so cgocheck2
	// does not reject writing Go stack addresses into non-Go shadow memory.
	fakeNew := val.ArenaShadowType(val.IntType)
	fakeInit := val.ArenaShadowType(val.StrType)
	base.Native = &val.NativeTypeInfo{CNew: fakeNew, CInit: fakeInit}
	sub, err := val.NewType("test_native_sub_slots", []*val.PyType{base}, val.NewDictVal(2).AsDict())
	if err != nil {
		t.Fatalf("NewType sub: %v", err)
	}
	subBlk := val.ArenaShadowType(sub)
	populateShadowTypeCallbacks(sub)
	if got := *(*unsafe.Pointer)(unsafe.Add(subBlk, 312)); got != fakeNew {
		t.Fatalf("inherited tp_new (+312) = %p, want %p", got, fakeNew)
	}
	if got := *(*unsafe.Pointer)(unsafe.Add(subBlk, 296)); got != fakeInit {
		t.Fatalf("inherited tp_init (+296) = %p, want %p", got, fakeInit)
	}
}

// TestPySliceNewPreservesActiveException verifies that PySlice_New does not
// fail or drop an active exception (including tstate->current_exception at
// offset +0x88) when invoked during cleanup/finally blocks, with zero leaks.
func TestPySliceNewPreservesActiveException(t *testing.T) {
	shimPath := "../../shim/libfython_abi3.so"
	if runtime.GOOS == "darwin" {
		shimPath = "../../shim/libfython_abi3.dylib"
	}
	h, err := dynload.Open(shimPath)
	if err != nil {
		t.Skipf("shim not available: %v", err)
	}
	if err := BindToShim(h); err != nil {
		t.Fatalf("BindToShim: %v", err)
	}
	EnableGIL()
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()

	builtins := val.NewModuleVal("builtins", "")
	builtins.AsModule().Dict.Set(val.InternString("slice"), val.TypeVal(val.SliceType))
	importFuncMu.Lock()
	prevImport := importFunc
	importFunc = func(_ *val.ExecContext, name string) (val.Value, error) {
		if name == "builtins" {
			return builtins, nil
		}
		return val.NoneVal(), nil
	}
	importFuncMu.Unlock()
	defer func() {
		importFuncMu.Lock()
		importFunc = prevImport
		importFuncMu.Unlock()
	}()

	sliceSym, err := dynload.Sym(h, "PySlice_New")
	if err != nil || sliceSym == 0 {
		t.Fatalf("PySlice_New symbol missing: %v", err)
	}
	var sliceNew func(a, b, c unsafe.Pointer) unsafe.Pointer
	dynload.RegisterFunc(&sliceNew, sliceSym)

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	SetError(val.NewException(val.ValueErrorType, "boom"))
	if !HasError() {
		t.Fatal("expected HasError() == true before PySlice_New")
	}
	s := sliceNew(nil, nil, nil)
	if s == nil {
		t.Fatal("PySlice_New returned NULL with an active exception")
	}
	if !HasError() {
		t.Fatal("PySlice_New dropped the active exception")
	}
	if getTstateExcFn != nil && getTstateExcFn() == nil {
		t.Fatal("PySlice_New cleared tstate->current_exception (+0x88)")
	}
	if got := ErrOccurred(); !val.IsInstance(got, val.ValueErrorType) {
		t.Fatalf("active exception after PySlice_New = %v, want ValueError", got)
	}
	_Py_DecRef(s)
	ClearError()
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("PySlice_New arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestCExtSubclassDoesNotInheritBuiltinTpCall verifies that PyType_Ready for a
// static C-extension subclass of a Go builtin (such as str) does not inherit
// the base type's constructor Slots.TpCall, allowing subclass tp_new to run.
func TestCExtSubclassDoesNotInheritBuiltinTpCall(t *testing.T) {
	shimPath := "../../shim/libfython_abi3.so"
	if runtime.GOOS == "darwin" {
		shimPath = "../../shim/libfython_abi3.dylib"
	}
	h, err := dynload.Open(shimPath)
	if err != nil {
		t.Skipf("shim not available: %v", err)
	}
	if err := BindToShim(h); err != nil {
		t.Fatalf("BindToShim: %v", err)
	}
	mallocSym, err := dynload.Sym(h, "PyObject_Malloc")
	if err != nil || mallocSym == 0 {
		t.Fatalf("PyObject_Malloc symbol missing: %v", err)
	}
	freeSym, err := dynload.Sym(h, "PyObject_Free")
	if err != nil || freeSym == 0 {
		t.Fatalf("PyObject_Free symbol missing: %v", err)
	}
	var cMalloc func(n int64) unsafe.Pointer
	var cFree func(p unsafe.Pointer)
	dynload.RegisterFunc(&cMalloc, mallocSym)
	dynload.RegisterFunc(&cFree, freeSym)

	arena := val.GetDefaultArena()

	strShadow := val.ArenaShadowType(val.StrType)
	blk := cMalloc(512)
	if blk == nil {
		t.Fatal("PyObject_Malloc failed")
	}
	clear(unsafe.Slice((*byte)(blk), 512))
	defer cFree(blk)
	*(*int64)(blk) = val.ImmortalRefcnt
	*(*unsafe.Pointer)(unsafe.Add(blk, 8)) = val.ArenaShadowType(val.TypeType)
	name := append([]byte("test_c_str_sub"), 0)
	namePtr := cMalloc(int64(len(name)))
	if namePtr == nil {
		t.Fatal("PyObject_Malloc name failed")
	}
	defer cFree(namePtr)
	copy(unsafe.Slice((*byte)(namePtr), len(name)), name)
	*(*unsafe.Pointer)(unsafe.Add(blk, 24)) = namePtr
	*(*int64)(unsafe.Add(blk, 32)) = 80
	*(*unsafe.Pointer)(unsafe.Add(blk, 256)) = strShadow // tp_base
	*(*uint64)(unsafe.Add(blk, 168)) = 1 << 10           // Py_TPFLAGS_BASETYPE

	if rc := PyType_Ready(blk); rc != 0 {
		t.Fatalf("PyType_Ready rc = %d, want 0", rc)
	}
	sub := val.ArenaTypeFromShadow(blk)
	if sub == nil {
		t.Fatal("ArenaTypeFromShadow returned nil")
	}
	if sub.Slots.TpCall != nil {
		t.Fatalf("C-extension str subclass inherited builtin Slots.TpCall")
	}
	// Re-readying an already-initialized type must not leak any arena slots.
	h0, c0, r0 := arena.LiveCounts()
	if rc := PyType_Ready(blk); rc != 0 {
		t.Fatalf("second PyType_Ready rc = %d, want 0", rc)
	}
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("PyType_Ready str subclass arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestApplySequenceMethodsErrorPropagation verifies that static PyTypeObject
// tp_as_sequence wrappers (sq_item, sq_length, sq_ass_item, sq_contains)
// propagate C exceptions cleanly so sequence iteration via NewSeqIter
// terminates on IndexError instead of looping indefinitely, raises SystemError
// when sq_item returns NULL without an exception, installs __getitem__ /
// __setitem__, and leaves zero arena leaks.
func TestApplySequenceMethodsErrorPropagation(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())

	items := []int64{10, 20, 30}
	var raiseNoExc bool

	sqLenCB := dynload.NewCallback(func(a unsafe.Pointer) int64 {
		return -1
	})
	sqItemCB := dynload.NewCallback(func(a unsafe.Pointer, idx int64) unsafe.Pointer {
		if raiseNoExc {
			return nil
		}
		if idx < 0 || idx >= int64(len(items)) {
			pyErrSetString(val.IndexErrorType, "index out of range")
			return nil
		}
		return val.ArenaToStub(val.Int64Val(items[idx]))
	})
	sqAssItemCB := dynload.NewCallback(func(a unsafe.Pointer, idx int64, v unsafe.Pointer) int32 {
		pyErrSetString(val.TypeErrorType, "cannot assign item")
		return -1
	})
	sqContainsCB := dynload.NewCallback(func(a, b unsafe.Pointer) int32 {
		pyErrSetString(val.RuntimeErrorType, "contains failed")
		return -1
	})

	var seqMethods [10]uintptr
	seqMethods[0] = sqLenCB
	seqMethods[3] = sqItemCB
	seqMethods[5] = sqAssItemCB
	seqMethods[7] = sqContainsCB

	gt := val.MustNewType("test_static_seq", []*val.PyType{val.ObjectType}, nil)
	applySequenceMethods(gt, unsafe.Pointer(&seqMethods[0]))

	if gt.Slots.SqItem == nil || gt.Slots.SqAssItem == nil || gt.Slots.SqLen == nil {
		t.Fatal("expected SqItem, SqAssItem, and SqLen slots to be installed")
	}
	if _, ok := gt.Dict.Get(val.DunderGetItem); !ok {
		t.Fatal("expected __getitem__ to be installed from sq_item")
	}
	if _, ok := gt.Dict.Get(val.DunderSetItem); !ok {
		t.Fatal("expected __setitem__ to be installed from sq_ass_item")
	}

	obj := val.NewInstanceOfType(gt)
	v99 := val.Int64Val(99)
	objStub := val.ArenaToStub(obj)
	v99Stub := val.ArenaToStub(v99)
	defer _Py_DecRef(objStub)
	defer _Py_DecRef(v99Stub)

	h0, c0, r0 := arena.LiveCounts()

	ctx := &val.ExecContext{}
	rel := AcquireGIL(ctx)
	ClearError()

	// 1. NewSeqIter yields [10, 20, 30] and stops cleanly on IndexError.
	it := val.NewSeqIter(ctx, obj)
	if it.IsNone() || it.Kind() != val.KindIter {
		t.Fatalf("NewSeqIter returned %v, want iterator", it)
	}
	var got []int64
	for range 10 {
		v, ok := it.AsIter().Next()
		if !ok {
			break
		}
		got = append(got, v.AsInt64())
	}
	if ctx.HasException() {
		t.Fatalf("unexpected lingering exception after seq iter: %v", ctx.ActiveException)
	}
	if len(got) != 3 || got[0] != 10 || got[1] != 20 || got[2] != 30 {
		t.Fatalf("seq iter got %v, want [10 20 30]", got)
	}

	// 2. sq_item returning NULL with no exception sets SystemError.
	raiseNoExc = true
	_ = gt.Slots.SqItem(ctx, obj, val.Int64Val(0))
	if !ctx.HasException() || !val.IsInstance(ctx.ActiveException, val.SystemErrorType) {
		t.Fatalf("sq_item NULL without exc got %v, want SystemError", ctx.ActiveException)
	}
	ClearError()

	// 3. sq_length returning -1 pulls/keeps error (no hang / clean return).
	if n := gt.Slots.SqLen(ctx, obj); n != -1 {
		t.Fatalf("sq_length error returned %d, want -1", n)
	}
	ClearError()

	// 4. sq_ass_item returning -1 propagates TypeError.
	_ = gt.Slots.SqAssItem(ctx, obj, val.Int64Val(0), val.Int64Val(99))
	if !ctx.HasException() || !val.IsInstance(ctx.ActiveException, val.TypeErrorType) {
		t.Fatalf("sq_ass_item error got %v, want TypeError", ctx.ActiveException)
	}
	ClearError()

	// 5. sq_contains returning -1 propagates RuntimeError.
	containsFn, ok := gt.Dict.Get(val.InternString("__contains__"))
	if !ok {
		t.Fatal("expected __contains__ to be installed")
	}
	_ = ctx.Invoke2(containsFn, obj, val.Int64Val(10))
	if !ctx.HasException() || !val.IsInstance(ctx.ActiveException, val.RuntimeErrorType) {
		t.Fatalf("sq_contains error got %v, want RuntimeError", ctx.ActiveException)
	}
	ClearError()
	rel()

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("applySequenceMethods arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestStaticTpIterNextNullExhausts verifies the CPython tp_iternext contract
// for static PyTypeObject types: returning NULL without an exception signals
// iterator exhaustion (IterExhausted / StopIteration), while returning a
// non-NULL Py_None stub yields None.
func TestStaticTpIterNextNullExhausts(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	noneStub := val.ArenaBorrowStub(val.NoneVal())
	step := 0
	var ownedStubs []unsafe.Pointer
	nextCB := dynload.NewCallback(func(a unsafe.Pointer) unsafe.Pointer {
		step++
		switch step {
		case 1:
			s := val.ArenaToStub(val.Int64Val(42))
			ownedStubs = append(ownedStubs, s)
			return s
		case 2:
			return noneStub
		default:
			return nil
		}
	})

	var typeObj [64]uintptr
	typeObj[224/8] = nextCB
	gt := val.MustNewType("test_static_iter", []*val.PyType{val.ObjectType}, nil)
	applyStaticMethodSlots(gt, unsafe.Pointer(&typeObj[0]))

	obj := val.NewInstanceOfType(gt)
	objStub := val.ArenaToStub(obj)
	defer _Py_DecRef(objStub)
	h0, c0, r0 := arena.LiveCounts()

	ctx := &val.ExecContext{}
	rel := AcquireGIL(ctx)
	ClearError()

	v1, st1 := gt.Slots.TpIterNext(ctx, obj)
	if st1 != val.IterYielded || !v1.IsInt64() || v1.AsInt64() != 42 {
		t.Fatalf("step 1: got (%v, %v), want (42, IterYielded)", v1, st1)
	}
	v2, st2 := gt.Slots.TpIterNext(ctx, obj)
	if st2 != val.IterYielded || !v2.IsNone() {
		t.Fatalf("step 2: got (%v, %v), want (None, IterYielded)", v2, st2)
	}
	_, st3 := gt.Slots.TpIterNext(ctx, obj)
	if st3 != val.IterExhausted || ctx.HasException() {
		t.Fatalf("step 3: got st=%v hasExc=%v, want (IterExhausted, false)", st3, ctx.HasException())
	}

	// Calling __next__ after exhaustion must raise StopIteration.
	nextFn, ok := gt.Dict.Get(val.DunderNext)
	if !ok {
		t.Fatal("expected __next__ to be installed")
	}
	_ = ctx.Invoke1(nextFn, obj)
	if !ctx.HasException() || !val.IsInstance(ctx.ActiveException, val.StopIterationType) {
		t.Fatalf("__next__ on exhausted iter got exc=%v, want StopIteration", ctx.ActiveException)
	}

	for _, s := range ownedStubs {
		_Py_DecRef(s)
	}
	ClearError()
	rel()

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("static tp_iternext arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

type errSimple string

func (e errSimple) Error() string { return string(e) }

func TestDictSubclassItemDispatch(t *testing.T) {
	arena := val.GetDefaultArena()
	ctx := &val.ExecContext{}
	rel := AcquireGIL(ctx)
	defer rel()
	ClearError()

	var setLog, getLog, delLog []string

	subDict := val.NewDictVal(3).AsDict()
	subDict.Set(val.InternString("__setitem__"), val.NewBuiltinFuncVal("__setitem__", func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 3 {
			t.Fatalf("expected 3 args to __setitem__, got %d", len(args))
		}
		k := args[1].AsString()
		setLog = append(setLog, k)
		args[0].AsDict().Set(args[1], args[2])
		return val.NoneVal()
	}))
	subDict.Set(val.InternString("__getitem__"), val.NewBuiltinFuncVal("__getitem__", func(c *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 2 {
			t.Fatalf("expected 2 args to __getitem__, got %d", len(args))
		}
		k := args[1].AsString()
		getLog = append(getLog, k)
		v, ok := args[0].AsDict().Get(args[1])
		if !ok {
			c.Raise(val.NewException(val.KeyErrorType, k))
			return val.NoneVal()
		}
		return v
	}))
	subDict.Set(val.InternString("__delitem__"), val.NewBuiltinFuncVal("__delitem__", func(c *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 2 {
			t.Fatalf("expected 2 args to __delitem__, got %d", len(args))
		}
		k := args[1].AsString()
		delLog = append(delLog, k)
		if !args[0].AsDict().Delete(args[1]) {
			c.Raise(val.NewException(val.KeyErrorType, k))
		}
		return val.NoneVal()
	}))
	subType, err := val.NewType("TrackedDict", []*val.PyType{val.DictType}, subDict)
	if err != nil {
		t.Fatalf("NewType TrackedDict failed: %v", err)
	}

	// Create a dict instance and give it the TrackedDict subclass type.
	subObj := val.NewDictVal(0)
	subObj.AsDict().Header.Type = subType

	// Warm immortal/cached type shadows before snapshotting live counts.
	kWarm := val.ArenaToStub(val.NewStringVal("warm"))
	vWarm := val.ArenaToStub(val.Int64Val(1))
	exactWarm := val.ArenaToStub(val.NewDictVal(0))
	_Py_DecRef(exactWarm)
	_Py_DecRef(vWarm)
	_Py_DecRef(kWarm)

	h0, c0, r0 := arena.LiveCounts()

	dStub := val.ArenaToStub(subObj)
	kStub := val.ArenaToStub(val.NewStringVal("alpha"))
	vStub := val.ArenaToStub(val.Int64Val(77))

	if rc := PyObject_SetItem(dStub, kStub, vStub); rc != 0 {
		t.Fatalf("PyObject_SetItem on dict subclass failed: rc=%d err=%v", rc, HasError())
	}
	if len(setLog) != 1 || setLog[0] != "alpha" {
		t.Fatalf("expected __setitem__ hook for 'alpha', got %v", setLog)
	}

	got := PyObject_GetItem(dStub, kStub)
	if got == nil || val.ArenaFromStub(got).AsInt64() != 77 {
		t.Fatalf("PyObject_GetItem on dict subclass got %v, want 77", got)
	}
	if len(getLog) != 1 || getLog[0] != "alpha" {
		t.Fatalf("expected __getitem__ hook for 'alpha', got %v", getLog)
	}
	_Py_DecRef(got)

	if rc := PyObject_DelItem(dStub, kStub); rc != 0 {
		t.Fatalf("PyObject_DelItem on dict subclass failed: rc=%d err=%v", rc, HasError())
	}
	if len(delLog) != 1 || delLog[0] != "alpha" {
		t.Fatalf("expected __delitem__ hook for 'alpha', got %v", delLog)
	}

	// Exact dict fast path still works without invoking subclass hooks.
	exactStub := val.ArenaToStub(val.NewDictVal(0))
	if rc := PyObject_SetItem(exactStub, kStub, vStub); rc != 0 {
		t.Fatalf("PyObject_SetItem on exact dict failed: rc=%d", rc)
	}
	egot := PyObject_GetItem(exactStub, kStub)
	if egot == nil || val.ArenaFromStub(egot).AsInt64() != 77 {
		t.Fatalf("PyObject_GetItem on exact dict got %v, want 77", egot)
	}
	_Py_DecRef(egot)
	if rc := PyObject_DelItem(exactStub, kStub); rc != 0 {
		t.Fatalf("PyObject_DelItem on exact dict failed: rc=%d", rc)
	}
	if len(setLog) != 1 || len(getLog) != 1 || len(delLog) != 1 {
		t.Fatalf("exact dict unexpectedly hit subclass hooks: set=%v get=%v del=%v", setLog, getLog, delLog)
	}

	_Py_DecRef(exactStub)
	_Py_DecRef(vStub)
	_Py_DecRef(kStub)
	_Py_DecRef(dStub)
	ClearError()

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("dict subclass item dispatch arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
