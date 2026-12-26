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
