package capi

import (
	"errors"
	"strings"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestShimZeroSlotNumberHelpersZeroLeak covers the four zero-slot numeric
// helpers added to the abi3 shim (in-place rshift, in-place true divide,
// matrix multiply, and in-place floor divide) and the numeric type tables
// that let Cython read tp_as_number directly.
func TestShimZeroSlotNumberHelpersZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()

	// The shim's numeric helpers resolve operator.<op> through the active
	// import hook. Install a deterministic fake operator module and restore
	// the previous hook when the test finishes.
	importFuncMu.RLock()
	oldImport := importFunc
	importFuncMu.RUnlock()
	defer func() {
		importFuncMu.Lock()
		importFunc = oldImport
		importFuncMu.Unlock()
	}()

	var calls []string
	opMod := val.NewModuleVal("operator", "")
	opNames := []string{"irshift", "itruediv", "matmul", "ifloordiv"}
	for i, name := range opNames {
		idx := i
		opMod.AsModule().Dict.Set(val.InternString(name), val.NewBuiltinFuncVal("operator."+name, func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
			calls = append(calls, name)
			if len(args) != 2 {
				return val.Int64Val(-1)
			}
			return val.Int64Val(int64(100 + idx))
		}))
	}
	SetImportFunc(func(_ *val.ExecContext, name string) (val.Value, error) {
		if name == "operator" {
			return opMod, nil
		}
		return val.NoneVal(), errors.New("no module named " + name)
	})

	// Numeric type blocks must expose tp_as_number with the slots Cython reads.
	for _, tp := range []*val.PyType{val.IntType, val.FloatType, val.ComplexType, val.BoolType} {
		blk := val.ArenaShadowType(tp)
		if blk == nil {
			t.Fatalf("%s shadow type is nil", tp.Name)
		}
		num := *(*unsafe.Pointer)(unsafe.Add(blk, 96))
		if num == nil {
			t.Fatalf("%s tp_as_number is NULL", tp.Name)
		}
		for _, slot := range []struct {
			name string
			off  int
		}{
			{"nb_and", 13 * 8},
			{"nb_index", 33 * 8},
			{"nb_matrix_multiply", 34 * 8},
		} {
			if *(*unsafe.Pointer)(unsafe.Add(num, slot.off)) == nil {
				t.Fatalf("%s tp_as_number->%s is NULL", tp.Name, slot.name)
			}
		}
	}

	var irshift, itruediv, matmul, ifloordiv func(a, b unsafe.Pointer) unsafe.Pointer
	foundationBind(t, handle, "PyNumber_InPlaceRshift", &irshift)
	foundationBind(t, handle, "PyNumber_InPlaceTrueDivide", &itruediv)
	foundationBind(t, handle, "PyNumber_MatrixMultiply", &matmul)
	foundationBind(t, handle, "PyNumber_InPlaceFloorDivide", &ifloordiv)

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	a := PyLong_FromLong(8)
	b := PyLong_FromLong(2)
	helpers := []struct {
		name string
		fn   func(a, b unsafe.Pointer) unsafe.Pointer
		want int64
	}{
		{"irshift", irshift, 100},
		{"itruediv", itruediv, 101},
		{"matmul", matmul, 102},
		{"ifloordiv", ifloordiv, 103},
	}
	for _, h := range helpers {
		res := h.fn(a, b)
		if res == nil {
			t.Fatalf("%s returned nil: %v", h.name, ErrOccurred())
		}
		if got := PyLong_AsLong(res); got != h.want {
			_Py_DecRef(res)
			t.Fatalf("%s result = %d, want %d", h.name, got, h.want)
		}
		_Py_DecRef(res)
	}
	if got := strings.Join(calls, ","); got != "irshift,itruediv,matmul,ifloordiv" {
		t.Fatalf("operator calls = %q", got)
	}
	_Py_DecRef(a)
	_Py_DecRef(b)
	foundationCheckCounts(t, arena, h0, c0, r0)
}

// TestPyFloatAsDoubleProtocolFallbackZeroLeak covers PyFloat_AsDouble's
// __float__ / __index__ fallback and float-subclass fast path.
func TestPyFloatAsDoubleProtocolFallbackZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	defer release()
	ClearError()
	foundationWarmup()

	floatType := val.MustNewType("FloatProtocolType", []*val.PyType{val.ObjectType}, nil)
	floatType.Dict.Set(val.InternString("__float__"), val.NewBuiltinFuncVal("__float__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.Float64Val(2.5)
	}))
	badFloatType := val.MustNewType("BadFloatProtocolType", []*val.PyType{val.ObjectType}, nil)
	badFloatType.Dict.Set(val.InternString("__float__"), val.NewBuiltinFuncVal("__float__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.Int64Val(3)
	}))
	indexType := val.MustNewType("IndexProtocolType", []*val.PyType{val.ObjectType}, nil)
	indexType.Dict.Set(val.InternString("__index__"), val.NewBuiltinFuncVal("__index__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.Int64Val(7)
	}))
	badIndexType := val.MustNewType("BadIndexProtocolType", []*val.PyType{val.ObjectType}, nil)
	badIndexType.Dict.Set(val.InternString("__index__"), val.NewBuiltinFuncVal("__index__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.NewStringVal("not-an-int")
	}))
	floatSubType := val.MustNewType("FloatSubType", []*val.PyType{val.FloatType}, nil)

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	check := func(name string, stub unsafe.Pointer, want float64, wantErr bool) {
		t.Helper()
		var out float64
		PyFloat_AsDoublePtr(stub, unsafe.Pointer(&out))
		if wantErr {
			if !HasError() || !val.IsInstance(ErrOccurred(), val.TypeErrorType) {
				t.Fatalf("%s error = %v, want TypeError", name, ErrOccurred())
			}
			ClearError()
			return
		}
		if HasError() {
			t.Fatalf("%s raised %v", name, ErrOccurred())
		}
		if out != want {
			t.Fatalf("%s = %v, want %v", name, out, want)
		}
	}

	inst := val.NewInstanceOfType(floatType)
	stub := val.ArenaToStub(inst)
	check("__float__", stub, 2.5, false)
	_Py_DecRef(stub)

	inst = val.NewInstanceOfType(badFloatType)
	stub = val.ArenaToStub(inst)
	check("__float__ non-float", stub, 0, true)
	_Py_DecRef(stub)

	inst = val.NewInstanceOfType(indexType)
	stub = val.ArenaToStub(inst)
	check("__index__", stub, 7, false)
	_Py_DecRef(stub)

	inst = val.NewInstanceOfType(badIndexType)
	stub = val.ArenaToStub(inst)
	check("__index__ non-int", stub, 0, true)
	_Py_DecRef(stub)

	inst = val.NewInstanceOfType(floatSubType)
	inst.AsInstance().Slots = []val.Value{val.Float64Val(4.5)}
	stub = val.ArenaToStub(inst)
	check("float subclass", stub, 4.5, false)
	_Py_DecRef(stub)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

// TestPyCapsuleNameAndMetadataSemanticsZeroLeak covers capsule names,
// validation, context/destructor setters, and metadata fallback when the
// capsule's stub identity is recreated.
func TestPyCapsuleNameAndMetadataSemanticsZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	var capGetName func(caps unsafe.Pointer) unsafe.Pointer
	var capIsValid func(caps, name unsafe.Pointer) int32
	var capSetName func(caps, name unsafe.Pointer) int32
	var capSetContext func(caps, ctx unsafe.Pointer) int32
	var capGetContext func(caps unsafe.Pointer) unsafe.Pointer
	var capSetDestructor func(caps, dtor unsafe.Pointer) int32
	foundationBind(t, handle, "PyCapsule_GetName", &capGetName)
	foundationBind(t, handle, "PyCapsule_IsValid", &capIsValid)
	foundationBind(t, handle, "PyCapsule_SetName", &capSetName)
	foundationBind(t, handle, "PyCapsule_SetContext", &capSetContext)
	foundationBind(t, handle, "PyCapsule_GetContext", &capGetContext)
	foundationBind(t, handle, "PyCapsule_SetDestructor", &capSetDestructor)
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	var payload int64 = 0x1234
	name1 := val.ArenaAllocCString("capsule.name")
	name2 := val.ArenaAllocCString("capsule.renamed")
	caps := PyCapsule_New(unsafe.Pointer(&payload), name1, nil)
	if caps == nil {
		t.Fatal("PyCapsule_New returned nil")
	}
	if got := capGetName(caps); got == nil || GoString(got) != "capsule.name" {
		t.Fatalf("PyCapsule_GetName = %q", GoString(got))
	}
	if got := PyCapsule_GetPointer(caps, name1); got != unsafe.Pointer(&payload) {
		t.Fatalf("PyCapsule_GetPointer = %p, want %p", got, unsafe.Pointer(&payload))
	}
	if got := PyCapsule_GetPointer(caps, name2); got != nil {
		t.Fatalf("PyCapsule_GetPointer(wrong name) = %p, want nil", got)
	}
	if !HasError() || !val.IsInstance(ErrOccurred(), val.ValueErrorType) {
		t.Fatalf("wrong-name error = %v, want ValueError", ErrOccurred())
	}
	ClearError()
	if got := PyCapsule_GetPointer(caps, nil); got != nil {
		t.Fatalf("PyCapsule_GetPointer(nil name) = %p, want nil", got)
	}
	if !HasError() || !val.IsInstance(ErrOccurred(), val.ValueErrorType) {
		t.Fatalf("nil-name error = %v, want ValueError", ErrOccurred())
	}
	ClearError()
	if capIsValid(caps, name1) != 1 {
		t.Fatal("capIsValid(correct name) = 0")
	}
	if capIsValid(caps, name2) != 0 {
		t.Fatal("capIsValid(wrong name) = 1")
	}
	if HasError() {
		t.Fatalf("PyCapsule_IsValid leaked error: %v", ErrOccurred())
	}
	if capSetName(caps, name2) != 0 {
		t.Fatal("PyCapsule_SetName failed")
	}
	if got := capGetName(caps); got == nil || GoString(got) != "capsule.renamed" {
		t.Fatalf("renamed capsule = %q", GoString(got))
	}
	if got := PyCapsule_GetPointer(caps, name1); got != nil {
		t.Fatalf("old name still accepted: %p", got)
	}
	ClearError()
	if got := PyCapsule_GetPointer(caps, name2); got != unsafe.Pointer(&payload) {
		t.Fatalf("renamed pointer = %p", got)
	}
	var ctx int64 = 0x5678
	if capSetContext(caps, unsafe.Pointer(&ctx)) != 0 {
		t.Fatal("PyCapsule_SetContext failed")
	}
	if got := capGetContext(caps); got != unsafe.Pointer(&ctx) {
		t.Fatalf("PyCapsule_GetContext = %p, want %p", got, unsafe.Pointer(&ctx))
	}
	if capSetDestructor(caps, nil) != 0 {
		t.Fatal("PyCapsule_SetDestructor failed")
	}

	// Drop the registry entries to force the attribute fallback path.
	capsuleMu.Lock()
	delete(capsules, cPtrAddr(caps))
	if v := val.ArenaFromStub(caps); v.HeaderPtr() != nil {
		delete(capsulesByObj, uintptr(unsafe.Pointer(v.HeaderPtr())))
	}
	capsuleMu.Unlock()
	info, ok := GetCapsuleInfo(caps)
	if !ok || info.ptr != uintptr(unsafe.Pointer(&payload)) || !info.hasName || info.name != "capsule.renamed" {
		t.Fatalf("capsule fallback info = %+v ok=%v", info, ok)
	}

	unnamed := PyCapsule_New(unsafe.Pointer(&payload), nil, nil)
	if unnamed == nil {
		t.Fatal("unnamed PyCapsule_New returned nil")
	}
	if got := capGetName(unnamed); got != nil {
		t.Fatalf("unnamed capsule name = %q, want nil", GoString(got))
	}
	if got := PyCapsule_GetPointer(unnamed, nil); got != unsafe.Pointer(&payload) {
		t.Fatalf("unnamed pointer = %p", got)
	}
	if got := PyCapsule_GetPointer(unnamed, name1); got != nil {
		t.Fatalf("unnamed capsule accepted name: %p", got)
	}
	ClearError()
	if capIsValid(unnamed, nil) != 1 || capIsValid(unnamed, name1) != 0 {
		t.Fatal("unnamed PyCapsule_IsValid mismatch")
	}
	if HasError() {
		t.Fatalf("unnamed PyCapsule_IsValid leaked error: %v", ErrOccurred())
	}

	_Py_DecRef(caps)
	_Py_DecRef(unnamed)
	foundationCheckCounts(t, arena, h0, c0, r0)
}

// TestPyBuildValueStolenRefZeroLeak covers 'N' reference stealing and the
// failure path that must release already-stolen references.
func TestPyBuildValueStolenRefZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	fmtN := keepTestBytes([]byte("N\x00"))
	fmtNN := keepTestBytes([]byte("NN\x00"))
	fmtBad := keepTestBytes([]byte("NQ\x00"))

	obj := PyLong_FromLong(0x5EED1234)
	arg := testBuildArg{Tag: testBAObj, Ptr: obj}
	res := Py_BuildValue(fmtN, unsafe.Pointer(&arg), 1)
	if res == nil {
		t.Fatal("Py_BuildValue('N') returned nil")
	}
	if got := PyLong_AsLong(res); got != 0x5EED1234 {
		_Py_DecRef(res)
		t.Fatalf("Py_BuildValue('N') = %d, want %d", got, 0x5EED1234)
	}
	if res != obj {
		_Py_DecRef(res)
		t.Fatalf("Py_BuildValue('N') returned a different stub %p, want %p", res, obj)
	}
	if rc := *(*int64)(res); rc != 1 {
		_Py_DecRef(res)
		t.Fatalf("stolen refcount = %d, want 1", rc)
	}
	_Py_DecRef(res)

	obj2 := PyLong_FromLong(0x5EED1235)
	obj3 := PyLong_FromLong(0x5EED1236)
	args2 := [2]testBuildArg{
		{Tag: testBAObj, Ptr: obj2},
		{Tag: testBAObj, Ptr: obj3},
	}
	res2 := Py_BuildValue(fmtNN, unsafe.Pointer(&args2[0]), 2)
	if res2 == nil {
		t.Fatal("Py_BuildValue('NN') returned nil")
	}
	tv := val.ArenaFromStub(res2)
	if !tv.IsTuple() || len(tv.AsTuple().Items) != 2 ||
		!tv.AsTuple().Items[0].IsInt64() || tv.AsTuple().Items[0].AsInt64() != 0x5EED1235 ||
		!tv.AsTuple().Items[1].IsInt64() || tv.AsTuple().Items[1].AsInt64() != 0x5EED1236 {
		_Py_DecRef(res2)
		t.Fatalf("Py_BuildValue('NN') = %v", tv)
	}
	_Py_DecRef(res2)

	obj4 := PyLong_FromLong(0x5EED1237)
	arg3 := testBuildArg{Tag: testBAObj, Ptr: obj4}
	res3 := Py_BuildValue(fmtBad, unsafe.Pointer(&arg3), 1)
	if res3 != nil {
		_Py_DecRef(res3)
		t.Fatal("Py_BuildValue('NQ') returned non-nil")
	}
	if !HasError() {
		t.Fatal("Py_BuildValue('NQ') did not set an error")
	}
	ClearError()

	foundationCheckCounts(t, arena, h0, c0, r0)
}

// TestShimSequenceCheckAndSliceUnpackZeroLeak covers the CPython-compatible
// PySequence_Check slot check and PySlice_Unpack accepting __index__ objects.
func TestShimSequenceCheckAndSliceUnpackZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()

	var seqCheck func(o unsafe.Pointer) int32
	var sliceUnpack func(s unsafe.Pointer, start, stop, step unsafe.Pointer) int32
	foundationBind(t, handle, "PySequence_Check", &seqCheck)
	foundationBind(t, handle, "PySlice_Unpack", &sliceUnpack)

	// A C type with mapping slots but no sequence slots is not a sequence.
	mapOnly := newTestStaticTypeBlock("test.MapOnly", val.TypeType, 32)
	*(*unsafe.Pointer)(unsafe.Add(mapOnly, 112)) = val.ArenaAllocBytes(24)
	if rc := PyType_Ready(mapOnly); rc != 0 {
		t.Fatalf("PyType_Ready map-only rc=%d", rc)
	}
	mapType := val.ArenaTypeFromShadow(mapOnly)
	releaseTestTypeMetaStubs(mapOnly)

	indexType := val.MustNewType("SliceIndexType", []*val.PyType{val.ObjectType}, nil)
	indexType.Dict.Set(val.InternString("__index__"), val.NewBuiltinFuncVal("__index__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.Int64Val(2)
	}))

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	checkSeq := func(name string, v val.Value, want int32) {
		t.Helper()
		stub := val.ArenaToStub(v)
		if got := seqCheck(stub); got != want {
			_Py_DecRef(stub)
			t.Fatalf("PySequence_Check(%s) = %d, want %d", name, got, want)
		}
		_Py_DecRef(stub)
	}
	checkSeq("list", val.NewListVal(val.Int64Val(1)), 1)
	checkSeq("tuple", val.NewTupleVal(val.Int64Val(1)), 1)
	checkSeq("str", val.NewStringVal("abc"), 1)
	checkSeq("dict", val.NewDictVal(1), 0)
	checkSeq("int", val.Int64Val(1), 0)
	checkSeq("float", val.Float64Val(1), 0)
	mapInst := val.NewCInstanceVal(mapType)
	mapStub := val.AllocCInstanceStub(mapInst)
	if got := seqCheck(mapStub); got != 0 {
		_Py_DecRef(mapStub)
		t.Fatalf("PySequence_Check(map-only C type) = %d, want 0", got)
	}
	_Py_DecRef(mapStub)

	idxInst := val.NewInstanceOfType(indexType)
	idxStub := val.ArenaToStub(idxInst)
	sliceVal := val.NewSliceVal(idxInst, idxInst, val.NoneVal())
	sliceStub := val.ArenaToStub(sliceVal)
	var start, stop, step int64
	if rc := sliceUnpack(sliceStub, unsafe.Pointer(&start), unsafe.Pointer(&stop), unsafe.Pointer(&step)); rc != 0 {
		_Py_DecRef(sliceStub)
		_Py_DecRef(idxStub)
		t.Fatalf("PySlice_Unpack(__index__) rc=%d err=%v", rc, ErrOccurred())
	}
	if start != 2 || stop != 2 || step != 1 {
		_Py_DecRef(sliceStub)
		_Py_DecRef(idxStub)
		t.Fatalf("PySlice_Unpack(__index__) = (%d,%d,%d), want (2,2,1)", start, stop, step)
	}
	_Py_DecRef(sliceStub)

	noneSlice := val.NewSliceVal(val.NoneVal(), val.NoneVal(), val.NoneVal())
	noneStub := val.ArenaToStub(noneSlice)
	if rc := sliceUnpack(noneStub, unsafe.Pointer(&start), unsafe.Pointer(&stop), unsafe.Pointer(&step)); rc != 0 {
		_Py_DecRef(noneStub)
		_Py_DecRef(idxStub)
		t.Fatalf("PySlice_Unpack(None) rc=%d err=%v", rc, ErrOccurred())
	}
	if start != 0 || step != 1 || stop <= 0 {
		_Py_DecRef(noneStub)
		_Py_DecRef(idxStub)
		t.Fatalf("PySlice_Unpack(None) = (%d,%d,%d)", start, stop, step)
	}
	_Py_DecRef(noneStub)

	zeroStep := val.NewSliceVal(val.Int64Val(0), val.Int64Val(1), val.Int64Val(0))
	zeroStub := val.ArenaToStub(zeroStep)
	if rc := sliceUnpack(zeroStub, unsafe.Pointer(&start), unsafe.Pointer(&stop), unsafe.Pointer(&step)); rc != -1 {
		_Py_DecRef(zeroStub)
		_Py_DecRef(idxStub)
		t.Fatalf("PySlice_Unpack(step=0) rc=%d, want -1", rc)
	}
	if !HasError() || !val.IsInstance(ErrOccurred(), val.ValueErrorType) {
		_Py_DecRef(zeroStub)
		_Py_DecRef(idxStub)
		t.Fatalf("PySlice_Unpack(step=0) error = %v, want ValueError", ErrOccurred())
	}
	ClearError()
	_Py_DecRef(zeroStub)
	_Py_DecRef(idxStub)

	foundationCheckCounts(t, arena, h0, c0, r0)
}
