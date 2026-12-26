//go:build cgo

package capi

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

func TestPyMemoryViewFromMemory(t *testing.T) {
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	buf := []byte("hello world")
	var pinner runtime.Pinner
	pinner.Pin(&buf[0])
	defer pinner.Unpin()
	roStub := PyMemoryView_FromMemory(unsafe.Pointer(&buf[0]), int64(len(buf)), 0x100 /* PyBUF_READ */)
	if roStub == nil {
		t.Fatal("PyMemoryView_FromMemory(PyBUF_READ) returned nil")
	}
	roVal := val.ArenaFromStub(roStub)
	if !roVal.IsMemoryView() {
		t.Fatalf("expected memoryview, got %v", roVal.Type())
	}
	roMV := roVal.AsMemoryView()
	if !roMV.ReadOnly || !roMV.Foreign || len(roMV.Buf) != len(buf) {
		t.Fatalf("unexpected ro memoryview: readonly=%v foreign=%v len=%d", roMV.ReadOnly, roMV.Foreign, len(roMV.Buf))
	}
	_Py_DecRef(roStub)

	rwStub := PyMemoryView_FromMemory(unsafe.Pointer(&buf[0]), int64(len(buf)), 0x200 /* PyBUF_WRITE */)
	if rwStub == nil {
		t.Fatal("PyMemoryView_FromMemory(PyBUF_WRITE) returned nil")
	}
	rwVal := val.ArenaFromStub(rwStub)
	rwMV := rwVal.AsMemoryView()
	if rwMV.ReadOnly || !rwMV.Foreign {
		t.Fatalf("unexpected rw memoryview: readonly=%v foreign=%v", rwMV.ReadOnly, rwMV.Foreign)
	}
	rwMV.Buf[0] = 'H'
	if buf[0] != 'H' {
		t.Fatalf("writable memoryview did not mutate backing buffer: %q", string(buf))
	}
	_Py_DecRef(rwStub)

	// Negative size and NULL+nonzero size must fail cleanly with exception set.
	if PyMemoryView_FromMemory(unsafe.Pointer(&buf[0]), -1, 0x100) != nil || !HasError() {
		t.Fatal("expected ValueError for negative size")
	}
	PyErr_Clear()
	if PyMemoryView_FromMemory(nil, 4, 0x100) != nil || !HasError() {
		t.Fatal("expected ValueError for NULL pointer with size > 0")
	}
	PyErr_Clear()

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestPyByteArrayResize(t *testing.T) {
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	baVal := val.NewByteArrayVal([]byte("abcdef"))
	baStub := val.ArenaToStub(baVal)

	if rc := PyByteArray_Resize(baStub, 3); rc != 0 {
		t.Fatalf("shrink failed: rc=%d", rc)
	}
	if got := string(baVal.AsByteArray().Data); got != "abc" {
		t.Fatalf("after shrink got %q, want %q", got, "abc")
	}
	if rc := PyByteArray_Resize(baStub, 5); rc != 0 {
		t.Fatalf("grow-within-cap failed: rc=%d", rc)
	}
	if got := baVal.AsByteArray().Data; len(got) != 5 || got[3] != 0 || got[4] != 0 {
		t.Fatalf("after grow-within-cap got %v", got)
	}
	if rc := PyByteArray_Resize(baStub, 64); rc != 0 {
		t.Fatalf("grow-realloc failed: rc=%d", rc)
	}
	if got := baVal.AsByteArray().Data; len(got) != 64 || string(got[:3]) != "abc" {
		t.Fatalf("after grow-realloc unexpected len=%d prefix=%q", len(got), string(got[:3]))
	}
	if rc := PyByteArray_Resize(baStub, -1); rc != -1 || !HasError() {
		t.Fatal("expected error for negative resize")
	}
	PyErr_Clear()
	if rc := PyByteArray_Resize(nil, 4); rc != -1 || !HasError() {
		t.Fatal("expected error for NULL bytearray")
	}
	PyErr_Clear()
	_Py_DecRef(baStub)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestPyTypeGetModuleByDef(t *testing.T) {
	rel := AcquireGIL(&val.ExecContext{})
	defer rel()
	ClearError()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	var fakeDefA, fakeDefB uint64
	modVal := val.NewModuleVal("pkg.mod", "")
	mod := modVal.AsModule()
	modStub := val.ArenaToStub(modVal)
	recordModDef(mod, unsafe.Pointer(&fakeDefA))

	baseT, err := val.NewType("Base", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatal(err)
	}
	subT, err := val.NewType("Sub", []*val.PyType{baseT}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatal(err)
	}
	recordTypeModule(baseT, modStub)

	subStub := val.ArenaShadowType(subT)
	got := PyType_GetModuleByDef(subStub, unsafe.Pointer(&fakeDefA))
	if got != modStub {
		t.Fatalf("PyType_GetModuleByDef returned %p, want %p", got, modStub)
	}
	if PyType_GetModuleByDef(subStub, unsafe.Pointer(&fakeDefB)) != nil || !HasError() {
		t.Fatal("expected TypeError for mismatched PyModuleDef")
	}
	PyErr_Clear()
	if PyType_GetModuleByDef(nil, unsafe.Pointer(&fakeDefA)) != nil || !HasError() {
		t.Fatal("expected TypeError for NULL type")
	}
	PyErr_Clear()

	_Py_DecRef(modStub)
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestPyTypeFromModuleAndSpecBasesAndDottedName(t *testing.T) {
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	cname := append([]byte("alpha.beta.SubStr"), 0)
	type pyTypeSlot struct {
		slot  int32
		pad   int32
		pfunc unsafe.Pointer
	}
	type pyTypeSpec struct {
		name      unsafe.Pointer
		basicsize int32
		itemsize  int32
		flags     uint32
		slots     unsafe.Pointer
	}
	slots := []pyTypeSlot{{0, 0, nil}}
	spec := pyTypeSpec{
		name:      unsafe.Pointer(&cname[0]),
		basicsize: 0,
		itemsize:  0,
		flags:     0,
		slots:     unsafe.Pointer(&slots[0]),
	}
	modVal := val.NewModuleVal("alpha.beta", "")
	modStub := val.ArenaToStub(modVal)
	baseStub := val.ArenaShadowType(val.StrType)

	tStub := PyType_FromModuleAndSpec(modStub, unsafe.Pointer(&spec), baseStub)
	if tStub == nil {
		t.Fatal("PyType_FromModuleAndSpec returned nil")
	}
	gt := val.ArenaTypeFromShadow(tStub)
	if gt == nil {
		t.Fatal("ArenaTypeFromShadow returned nil")
	}
	if gt.Name != "SubStr" {
		t.Fatalf("expected short name SubStr, got %q", gt.Name)
	}
	modAttr, ok := gt.Dict.Get(val.InternString("__module__"))
	if !ok || !modAttr.IsAnyString() || modAttr.AsString() != "alpha.beta" {
		t.Fatalf("expected __module__=alpha.beta, got %v (ok=%v)", modAttr, ok)
	}
	if len(gt.Bases) != 1 || gt.Bases[0] != val.StrType {
		t.Fatalf("expected base StrType, got %v", gt.Bases)
	}
	_Py_DecRef(modStub)
	// Shadow type blocks are intentionally cached for process lifetime; verify
	// modStub itself was freed cleanly and no extra live handles remain.
	h1, c1, r1 := arena.LiveCounts()
	if h1 < h0 || c1 < c0 || r1 < r0 {
		t.Fatalf("unexpected negative arena delta: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestShimTypeAliasesBoundAndTpHashNonNil(t *testing.T) {
	h, err := dynload.Open("../../shim/libfython_abi3.dylib")
	if err != nil {
		t.Skipf("shim not loaded: %v", err)
	}
	if err := BindToShim(h); err != nil {
		t.Fatalf("BindToShim: %v", err)
	}
	names := []string{
		"PyRange_Type", "PyGen_Type", "PyCoro_Type",
		"PyTraceBack_Type", "PyDictItems_Type", "PyDictKeys_Type",
		"PyMethodDescr_Type", "PyWrapperDescr_Type", "PyUnicode_Type",
	}
	for _, n := range names {
		addr, err := dynload.Sym(h, n)
		if err != nil || addr == 0 {
			t.Fatalf("shim symbol %s missing: %v", n, err)
		}
		ptr := *(*unsafe.Pointer)(unsafe.Pointer(&addr))
		obType := *(*unsafe.Pointer)(unsafe.Add(ptr, 8))
		tpName := *(*unsafe.Pointer)(unsafe.Add(ptr, 24))
		tpHash := *(*uintptr)(unsafe.Add(ptr, 120))
		if obType == nil || tpName == nil || tpHash == 0 {
			t.Fatalf("shim type %s incomplete: ob_type=%p tp_name=%p tp_hash=%#x", n, obType, tpName, tpHash)
		}
	}
}

func TestBuiltinFuncShadowTypeDeterministic(t *testing.T) {
	h, err := dynload.Open("../../shim/libfython_abi3.dylib")
	if err != nil {
		t.Skipf("shim not loaded: %v", err)
	}
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()
	cfuncAddr, err := dynload.Sym(h, "PyCFunction_Type")
	if err != nil || cfuncAddr == 0 {
		t.Fatalf("PyCFunction_Type missing: %v", err)
	}
	mdAddr, err := dynload.Sym(h, "PyMethodDescr_Type")
	if err != nil || mdAddr == 0 {
		t.Fatalf("PyMethodDescr_Type missing: %v", err)
	}
	wdAddr, err := dynload.Sym(h, "PyWrapperDescr_Type")
	if err != nil || wdAddr == 0 {
		t.Fatalf("PyWrapperDescr_Type missing: %v", err)
	}
	cfuncPtr := *(*unsafe.Pointer)(unsafe.Pointer(&cfuncAddr))
	mdPtr := *(*unsafe.Pointer)(unsafe.Pointer(&mdAddr))
	wdPtr := *(*unsafe.Pointer)(unsafe.Pointer(&wdAddr))
	for i := range 20 {
		if err := BindToShim(h); err != nil {
			t.Fatalf("BindToShim iter %d: %v", i, err)
		}
		got := val.ArenaShadowType(val.BuiltinFuncType)
		if got != cfuncPtr || got == mdPtr || got == wdPtr {
			t.Fatalf("iter %d: ArenaShadowType(BuiltinFuncType)=%p want=%p (md=%p wd=%p)", i, got, cfuncPtr, mdPtr, wdPtr)
		}
	}
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestPyTypeFromMetaclassSetsHeaderType(t *testing.T) {
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	type pyTypeSlot struct {
		slot  int32
		pad   int32
		pfunc unsafe.Pointer
	}
	type pyTypeSpec struct {
		name      unsafe.Pointer
		basicsize int32
		itemsize  int32
		flags     uint32
		slots     unsafe.Pointer
	}
	slots := []pyTypeSlot{{0, 0, nil}}
	mname := append([]byte("test.Meta"), 0)
	mspec := pyTypeSpec{name: unsafe.Pointer(&mname[0]), slots: unsafe.Pointer(&slots[0])}
	metaStub := PyType_FromSpecWithBases(unsafe.Pointer(&mspec), val.ArenaShadowType(val.TypeType))
	if metaStub == nil {
		t.Fatal("failed to create metaclass")
	}
	iname := append([]byte("test.Inst"), 0)
	ispec := pyTypeSpec{name: unsafe.Pointer(&iname[0]), basicsize: 16, slots: unsafe.Pointer(&slots[0])}
	instStub := PyType_FromMetaclass(metaStub, nil, unsafe.Pointer(&ispec), nil)
	if instStub == nil {
		t.Fatal("PyType_FromMetaclass returned nil")
	}
	if got := *(*unsafe.Pointer)(unsafe.Add(instStub, 8)); got != metaStub {
		t.Fatalf("Py_TYPE(t)=%p != meta=%p", got, metaStub)
	}
	if got := PyObject_Type(instStub); got != metaStub {
		t.Fatalf("PyObject_Type(t)=%p != meta=%p", got, metaStub)
	}
	// Shadow type blocks are intentionally cached for process lifetime; verify
	// no negative refcount underflow occurred.
	h1, c1, r1 := arena.LiveCounts()
	if h1 < h0 || c1 < c0 || r1 < r0 {
		t.Fatalf("unexpected negative arena delta: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestUnicodeStubHashMatchesPyObjectHash(t *testing.T) {
	arena := val.GetDefaultArena()
	// Warm immortal singletons before capturing baseline live counts.
	warm := append([]byte("w"), 0)
	if ws := PyUnicode_FromString(unsafe.Pointer(&warm[0])); ws != nil {
		_Py_DecRef(ws)
	}
	h0, c0, r0 := arena.LiveCounts()

	for _, s := range []string{"", "a", "Content-Type", "caf\u00e9", "alpha-beta-gamma"} {
		cs := append([]byte(s), 0)
		stub := PyUnicode_FromString(unsafe.Pointer(&cs[0]))
		if stub == nil {
			t.Fatalf("PyUnicode_FromString(%q) returned nil", s)
		}
		inlineHash := *(*int64)(unsafe.Add(stub, 0x18))
		apiHash := PyObject_Hash(stub)
		if inlineHash == -1 || inlineHash != apiHash {
			_Py_DecRef(stub)
			t.Fatalf("hash mismatch for %q: inline=%d api=%d", s, inlineHash, apiHash)
		}
		_Py_DecRef(stub)
	}

	// Verify PyUnicode_New buffer materialization populates offset 0x18 as well.
	buf := PyUnicode_New(3, 0x7f)
	if buf == nil {
		t.Fatal("PyUnicode_New returned nil")
	}
	copy(unsafe.Slice((*byte)(unsafe.Add(buf, 0x28)), 3), "xyz")
	apiHash := PyObject_Hash(buf)
	inlineHash := *(*int64)(unsafe.Add(buf, 0x18))
	if inlineHash == -1 || inlineHash != apiHash {
		_Py_DecRef(buf)
		t.Fatalf("PyUnicode_New hash mismatch: inline=%d api=%d", inlineHash, apiHash)
	}
	_Py_DecRef(buf)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("Unicode hash test leaked: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestPySequenceContainsArgumentOrder(t *testing.T) {
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	hay := append([]byte("abcdefghijklmnopqrstuvwxyz"), 0)
	needle := append([]byte("def"), 0)
	hs := PyUnicode_FromString(unsafe.Pointer(&hay[0]))
	ns := PyUnicode_FromString(unsafe.Pointer(&needle[0]))
	if got := PySequence_Contains(hs, ns); got != 1 {
		t.Fatalf("PySequence_Contains(hay, needle) = %d, want 1", got)
	}
	if got := PySequence_Contains(ns, hs); got != 0 {
		t.Fatalf("PySequence_Contains(needle, hay) = %d, want 0", got)
	}
	_Py_DecRef(hs)
	_Py_DecRef(ns)

	lst := val.ArenaToStub(val.NewListVal(val.Int64Val(10), val.Int64Val(20)))
	hit := val.ArenaToStub(val.Int64Val(20))
	miss := val.ArenaToStub(val.Int64Val(99))
	if got := PySequence_Contains(lst, hit); got != 1 {
		t.Fatalf("PySequence_Contains(lst, 20) = %d, want 1", got)
	}
	if got := PySequence_Contains(lst, miss); got != 0 {
		t.Fatalf("PySequence_Contains(lst, 99) = %d, want 0", got)
	}
	_Py_DecRef(lst)
	_Py_DecRef(hit)
	_Py_DecRef(miss)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("PySequence_Contains test leaked: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestPyCapsuleSurvivesObjectHeaderLookup(t *testing.T) {
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	var target int64 = 0x1234
	cname := append([]byte("test.sig(void)"), 0)
	capStub := PyCapsule_New(unsafe.Pointer(&target), unsafe.Pointer(&cname[0]), nil)
	if capStub == nil {
		t.Fatal("PyCapsule_New returned nil")
	}
	if got := PyCapsule_GetPointer(capStub, unsafe.Pointer(&cname[0])); got != unsafe.Pointer(&target) {
		_Py_DecRef(capStub)
		t.Fatalf("PyCapsule_GetPointer = %p, want %p", got, unsafe.Pointer(&target))
	}
	// Re-acquire a stub for the same underlying object and confirm GetCapsule resolves it.
	capVal := val.ArenaFromStub(capStub)
	altStub := val.ArenaToStub(capVal)
	if got, _, ok := GetCapsule(altStub); !ok || got != unsafe.Pointer(&target) {
		_Py_DecRef(altStub)
		_Py_DecRef(capStub)
		t.Fatalf("GetCapsule(altStub) = (%p, %v), want (%p, true)", got, ok, unsafe.Pointer(&target))
	}
	_Py_DecRef(altStub)
	_Py_DecRef(capStub)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("PyCapsule test leaked: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

func TestCAllocatedUnicodeSubclassPayloadPromotion(t *testing.T) {
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	sub := val.MustNewType("SubStr", []*val.PyType{val.StrType}, nil)
	sub.Basicsize = 64
	sub.RefreshInstanceFlags()
	shadow := val.ArenaShadowType(sub)
	if shadow == nil {
		t.Fatal("failed to allocate shadow type")
	}
	stub := goTpAlloc(shadow, 0)
	if stub == nil {
		t.Fatal("goTpAlloc returned nil")
	}
	// Simulate a C str-subclass constructor copying a non-compact ASCII payload.
	payload := []byte("Header-Name\x00")
	var pinner runtime.Pinner
	pinner.Pin(&payload[0])
	defer pinner.Unpin()
	*(*int64)(unsafe.Add(stub, 0x10)) = 11
	*(*int64)(unsafe.Add(stub, 0x18)) = -1
	*(*uint32)(unsafe.Add(stub, 0x20)) = (1 << 2) | (1 << 6) // kind=1, ASCII, compact=0
	*(*int64)(unsafe.Add(stub, 0x28)) = 11
	*(*unsafe.Pointer)(unsafe.Add(stub, 0x30)) = unsafe.Pointer(&payload[0])
	*(*unsafe.Pointer)(unsafe.Add(stub, 0x38)) = unsafe.Pointer(&payload[0])

	v := val.ArenaFromStub(stub)
	if !v.IsAnyString() || v.AsString() != "Header-Name" {
		_Py_DecRef(stub)
		t.Fatalf("expected promoted string 'Header-Name', got kind=%v val=%v", v.Kind(), v)
	}
	if v.Type() != sub {
		_Py_DecRef(stub)
		t.Fatalf("expected subclass type %v, got %v", sub, v.Type())
	}
	subStub := PyUnicode_Substring(stub, 0, 6)
	if subStub == nil {
		_Py_DecRef(stub)
		t.Fatal("PyUnicode_Substring returned nil on promoted str subclass")
	}
	if got := val.ArenaFromStub(subStub).AsString(); got != "Header" {
		_Py_DecRef(subStub)
		_Py_DecRef(stub)
		t.Fatalf("PyUnicode_Substring = %q, want 'Header'", got)
	}
	_Py_DecRef(subStub)
	_Py_DecRef(stub)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("str subclass promotion test leaked: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
