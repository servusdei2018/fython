package capi

import (
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

// Keep synthetic static type blocks and names alive for the test process so
// the arena's type-map addresses are never reused by a later allocation.
var testStaticKeepAlive [][]byte

func keepTestBytes(b []byte) unsafe.Pointer {
	testStaticKeepAlive = append(testStaticKeepAlive, b)
	return unsafe.Pointer(&b[0])
}

func newTestStaticTypeBlock(name string, meta *val.PyType, basicsize int64) unsafe.Pointer {
	p := val.ArenaAllocTypeBlock()
	*(*unsafe.Pointer)(unsafe.Add(p, 8)) = val.ArenaShadowType(meta)
	*(*unsafe.Pointer)(unsafe.Add(p, 24)) = val.ArenaAllocCString(name)
	*(*int64)(unsafe.Add(p, 32)) = basicsize
	*(*uint64)(unsafe.Add(p, 168)) = 1 << 10 // Py_TPFLAGS_BASETYPE
	return p
}

func releaseTestTypeMetaStubs(blk unsafe.Pointer) {
	for _, off := range []int{264, 336, 344} {
		if p := *(*unsafe.Pointer)(unsafe.Add(blk, off)); p != nil {
			_Py_DecRef(p)
		}
	}
}

func TestPyTypeReadyCustomMetaclassAndMemberDescriptorZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	meta := val.MustNewType("InvariantMeta", []*val.PyType{val.TypeType}, nil)
	blk := newTestStaticTypeBlock("invariant.CType", meta, 32)
	if rc := PyType_Ready(blk); rc != 0 {
		t.Fatalf("PyType_Ready rc=%d", rc)
	}
	gt := val.ArenaTypeFromShadow(blk)
	if gt == nil {
		t.Fatal("PyType_Ready did not register Go type")
	}
	if gt.Header.Type != meta {
		t.Fatalf("custom metaclass = %v, want %v", gt.Header.Type, meta)
	}

	// A member descriptor on the metaclass must read the C field from the
	// class object's PyTypeObject shadow block, not from a C instance.
	memberVal := val.NewStringVal("member-value")
	memberStub := val.ArenaToStub(memberVal)
	*(*unsafe.Pointer)(unsafe.Add(blk, 16)) = memberStub
	meta.Dict.Set(val.InternString("member_value"), makeMemberProperty(memberT_OBJECT, 16, 0, ""))
	got, ok := val.LookupAttrOptional(&val.ExecContext{}, val.TypeVal(gt), val.InternString("member_value"))
	if !ok || !got.IsAnyString() || got.AsString() != "member-value" {
		_Py_DecRef(memberStub)
		t.Fatalf("metaclass member descriptor = %v, %v; want member-value", got, ok)
	}
	_Py_DecRef(memberStub)
	releaseTestTypeMetaStubs(blk)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestPyNoneCanonicalSingletonZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	noneStub := val.ArenaBorrowStub(val.NoneVal())
	if got := val.ArenaFromStub(noneStub); !got.IsNone() {
		t.Fatalf("ArenaFromStub(Py_None) = %v, want None", got)
	}
	if got := Py_GetConstantBorrowed(0); got != noneStub {
		t.Fatalf("Py_GetConstantBorrowed(NONE) = %p, want %p", got, noneStub)
	}
	// Releasing a temporary handle must not make the None handle look freed.
	tmp := PyLong_FromLong(123)
	_Py_DecRef(tmp)
	if got := val.ArenaFromStub(noneStub); !got.IsNone() {
		t.Fatalf("ArenaFromStub(Py_None) after handle reuse = %v, want None", got)
	}

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestPyNumberTrueDivideAndReflectedZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	// PyNumber_TrueDivide must implement "/" rather than returning a zero Value.
	six := PyLong_FromLong(6)
	two := PyLong_FromLong(2)
	quot := PyNumber_TrueDivide(six, two)
	if quot == nil {
		t.Fatal("PyNumber_TrueDivide returned nil")
	}
	qv := val.ArenaFromStub(quot)
	if !qv.IsFloat64() || qv.AsFloat64() != 3.0 {
		t.Fatalf("PyNumber_TrueDivide(6,2) = %v, want 3.0", qv)
	}
	_Py_DecRef(quot)
	_Py_DecRef(six)
	_Py_DecRef(two)

	// A C type with nb_multiply must expose __rmul__ so int * ctype works.
	var firstArg, secondArg unsafe.Pointer
	mulCb := dynload.NewCallback(func(a, b unsafe.Pointer) unsafe.Pointer {
		firstArg, secondArg = a, b
		return PyLong_FromLong(42)
	})
	numPtr := val.ArenaAllocBytes(36 * 8)
	numMethods := unsafe.Slice((*uintptr)(numPtr), 36)
	numMethods[2] = mulCb // nb_multiply
	blk := newTestStaticTypeBlock("invariant.NumberType", val.TypeType, 32)
	*(*unsafe.Pointer)(unsafe.Add(blk, 96)) = numPtr // tp_as_number
	if rc := PyType_Ready(blk); rc != 0 {
		t.Fatalf("PyType_Ready number type rc=%d", rc)
	}
	gt := val.ArenaTypeFromShadow(blk)
	inst := val.NewCInstanceVal(gt)
	instStub := val.AllocCInstanceStub(inst)
	ctx := &val.ExecContext{}
	res := val.MulCtx(ctx, val.Int64Val(2), inst)
	if ctx.HasException() {
		_Py_DecRef(instStub)
		t.Fatalf("int * ctype raised %v", ctx.ActiveException)
	}
	if !res.IsInt64() || res.AsInt64() != 42 {
		_Py_DecRef(instStub)
		t.Fatalf("int * ctype = %v, want 42", res)
	}
	if firstArg != val.ArenaBorrowStub(val.Int64Val(2)) || secondArg != instStub {
		_Py_DecRef(instStub)
		t.Fatalf("reflected nb_multiply args = (%p,%p), want (%p,%p)", firstArg, secondArg, val.ArenaBorrowStub(val.Int64Val(2)), instStub)
	}
	_Py_DecRef(instStub)
	releaseTestTypeMetaStubs(blk)
	runtime.KeepAlive(numMethods)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestPySeqIterNewSequenceProtocolZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	tpIterCalled := 0
	tpIterCb := dynload.NewCallback(func(o unsafe.Pointer) unsafe.Pointer {
		tpIterCalled++
		return nil
	})
	sqItemCb := dynload.NewCallback(func(o unsafe.Pointer, idx int64) unsafe.Pointer {
		if idx < 0 || idx >= 2 {
			pyErrSetString(val.IndexErrorType, "out of range")
			return nil
		}
		return PyLong_FromLong(idx)
	})
	seqPtr := val.ArenaAllocBytes(10 * 8)
	seqMethods := unsafe.Slice((*uintptr)(seqPtr), 10)
	seqMethods[3] = sqItemCb // sq_item
	blk := newTestStaticTypeBlock("invariant.SeqType", val.TypeType, 32)
	*(*unsafe.Pointer)(unsafe.Add(blk, 104)) = seqPtr // tp_as_sequence
	*(*uintptr)(unsafe.Add(blk, 216)) = tpIterCb      // tp_iter
	if rc := PyType_Ready(blk); rc != 0 {
		t.Fatalf("PyType_Ready seq type rc=%d", rc)
	}
	gt := val.ArenaTypeFromShadow(blk)
	inst := val.NewCInstanceVal(gt)
	instStub := val.AllocCInstanceStub(inst)
	iterStub := PySeqIter_New(instStub)
	if iterStub == nil {
		_Py_DecRef(instStub)
		t.Fatal("PySeqIter_New returned nil")
	}
	if tpIterCalled != 0 {
		_Py_DecRef(iterStub)
		_Py_DecRef(instStub)
		t.Fatalf("PySeqIter_New called tp_iter %d times, want 0", tpIterCalled)
	}
	it := val.ArenaFromStub(iterStub).AsIter()
	for want := range int64(2) {
		v, ok := it.Next()
		if !ok || !v.IsInt64() || v.AsInt64() != want {
			_Py_DecRef(iterStub)
			_Py_DecRef(instStub)
			t.Fatalf("sequence iterator item %d = %v, %v", want, v, ok)
		}
	}
	if v, ok := it.Next(); ok {
		_Py_DecRef(iterStub)
		_Py_DecRef(instStub)
		t.Fatalf("sequence iterator yielded extra item %v", v)
	}
	_Py_DecRef(iterStub)
	_Py_DecRef(instStub)
	releaseTestTypeMetaStubs(blk)
	runtime.KeepAlive(seqMethods)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestCapsuleSurvivesFinishCResultZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	var payload int64 = 0x55aa
	namePtr := val.ArenaAllocCString("invariant.capsule")
	capsStub := PyCapsule_New(unsafe.Pointer(&payload), namePtr, nil)
	if capsStub == nil {
		t.Fatal("PyCapsule_New returned nil")
	}
	// finishCResult transfers the C new reference to the Go capsule object
	// instead of decref'ing it immediately.
	v := finishCResult(capsStub, nil)
	if v.HeaderPtr() == nil {
		t.Fatal("finishCResult returned nil capsule value")
	}
	if got := PyCapsule_GetPointer(capsStub, namePtr); got != unsafe.Pointer(&payload) {
		_Py_DecRef(capsStub)
		t.Fatalf("capsule pointer after finishCResult = %p, want %p", got, unsafe.Pointer(&payload))
	}
	// Release the transferred reference explicitly; the deferred cleanup must
	// observe that the stub is no longer live and become a no-op.
	_Py_DecRef(capsStub)
	// Let any pending cleanup run; it must not double-decref.
	time.Sleep(10 * time.Millisecond)
	runtime.GC()

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestTpNewSubtypeCheckZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	blk := newTestStaticTypeBlock("invariant.NonFloat", val.TypeType, 32)
	if rc := PyType_Ready(blk); rc != 0 {
		t.Fatalf("PyType_Ready non-float rc=%d", rc)
	}
	gt := val.ArenaTypeFromShadow(blk)
	floatShadow := val.ArenaShadowType(val.FloatType)
	tpNew := *(*uintptr)(unsafe.Add(floatShadow, 312))
	if tpNew == 0 {
		t.Fatal("PyFloat_Type.tp_new is NULL")
	}
	var tpNewFn func(typ, args, kwargs unsafe.Pointer) unsafe.Pointer
	dynload.RegisterFunc(&tpNewFn, tpNew)

	args := PyTuple_New(0)
	res := tpNewFn(val.ArenaShadowType(gt), args, nil)
	if res != nil {
		_Py_DecRef(res)
		_Py_DecRef(args)
		t.Fatal("PyFloat_Type.tp_new accepted a non-subtype")
	}
	if !HasError() || !val.IsInstance(ErrOccurred(), val.TypeErrorType) {
		_Py_DecRef(args)
		t.Fatalf("PyFloat_Type.tp_new non-subtype error = %v, want TypeError", ErrOccurred())
	}
	ClearError()

	args2 := PyTuple_New(1)
	argFloat := val.ArenaToStub(val.Float64Val(3.0))
	if rc := PyTuple_SetItem(args2, 0, argFloat); rc != 0 {
		_Py_DecRef(args2)
		_Py_DecRef(args)
		t.Fatalf("PyTuple_SetItem rc=%d", rc)
	}
	res2 := tpNewFn(floatShadow, args2, nil)
	if res2 == nil {
		_Py_DecRef(args2)
		_Py_DecRef(args)
		t.Fatalf("PyFloat_Type.tp_new(float) returned nil: %v", ErrOccurred())
	}
	_Py_DecRef(res2)
	_Py_DecRef(args2)
	_Py_DecRef(args)
	releaseTestTypeMetaStubs(blk)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestFloatIntProtocolForCInstanceZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	intCb := dynload.NewCallback(func(o unsafe.Pointer) unsafe.Pointer {
		return PyLong_FromLong(7)
	})
	floatCb := dynload.NewCallback(func(o unsafe.Pointer) unsafe.Pointer {
		return PyFloat_FromDouble(3.5)
	})
	numPtr := val.ArenaAllocBytes(36 * 8)
	numMethods := unsafe.Slice((*uintptr)(numPtr), 36)
	numMethods[16] = intCb   // nb_int
	numMethods[18] = floatCb // nb_float
	blk := newTestStaticTypeBlock("invariant.ScalarProtocol", val.TypeType, 32)
	*(*unsafe.Pointer)(unsafe.Add(blk, 96)) = numPtr // tp_as_number
	if rc := PyType_Ready(blk); rc != 0 {
		t.Fatalf("PyType_Ready scalar protocol rc=%d", rc)
	}
	gt := val.ArenaTypeFromShadow(blk)
	inst := val.NewCInstanceVal(gt)
	instStub := val.AllocCInstanceStub(inst)

	fv := val.FloatType.Slots.TpCall(ctx, val.TypeVal(val.FloatType), []val.Value{inst}, nil)
	if ctx.HasException() {
		_Py_DecRef(instStub)
		t.Fatalf("float(cinstance) raised %v", ctx.ActiveException)
	}
	if !fv.IsFloat64() || fv.AsFloat64() != 3.5 {
		_Py_DecRef(instStub)
		t.Fatalf("float(cinstance) = %v, want 3.5", fv)
	}
	iv := val.IntType.Slots.TpCall(ctx, val.TypeVal(val.IntType), []val.Value{inst}, nil)
	if ctx.HasException() {
		_Py_DecRef(instStub)
		t.Fatalf("int(cinstance) raised %v", ctx.ActiveException)
	}
	if !iv.IsInt64() || iv.AsInt64() != 7 {
		_Py_DecRef(instStub)
		t.Fatalf("int(cinstance) = %v, want 7", iv)
	}
	_Py_DecRef(instStub)
	releaseTestTypeMetaStubs(blk)
	runtime.KeepAlive(numMethods)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestPyBuildValueCharAndArgConverterZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	fmtChar := keepTestBytes([]byte("c\x00"))
	argBuf := make([]byte, 32)
	*(*uint64)(unsafe.Add(unsafe.Pointer(&argBuf[0]), 8)) = uint64('A')
	res := Py_BuildValue(fmtChar, unsafe.Pointer(&argBuf[0]), 1)
	if res == nil {
		t.Fatal("Py_BuildValue('c') returned nil")
	}
	if got := val.ArenaFromStub(res); !got.IsAnyString() || got.AsString() != "A" {
		_Py_DecRef(res)
		t.Fatalf("Py_BuildValue('c') = %v, want 'A'", got)
	}
	_Py_DecRef(res)

	if cgoCallbacksSupported {
		args := PyTuple_New(1)
		arg := val.ArenaToStub(val.Int64Val(123))
		if rc := PyTuple_SetItem(args, 0, arg); rc != 0 {
			_Py_DecRef(args)
			t.Fatalf("PyTuple_SetItem rc=%d", rc)
		}
		var out int64
		conv := dynload.NewCallback(func(obj, addr unsafe.Pointer) int32 {
			v := val.ArenaFromStub(obj)
			if !v.IsInt64() {
				return 0
			}
			*(*int64)(addr) = v.AsInt64()
			return 1
		})
		outArr := [16]uintptr{conv, uintptr(unsafe.Pointer(&out))}
		fmtConv := keepTestBytes([]byte("O&\x00"))
		if rc := PyArg_ParseTupleAndKeywords(args, nil, fmtConv, nil, unsafe.Pointer(&outArr[0])); rc != 1 {
			_Py_DecRef(args)
			t.Fatalf("PyArg_ParseTupleAndKeywords(O&) rc=%d err=%v", rc, ErrOccurred())
		}
		if out != 123 {
			_Py_DecRef(args)
			t.Fatalf("O& converter wrote %d, want 123", out)
		}
		_Py_DecRef(args)
	}

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestSingletonAliasCanonicalEllipsisZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	addr, err := dynload.Sym(handle, "_Py_EllipsisObject")
	if err != nil || addr == 0 {
		t.Fatalf("_Py_EllipsisObject: addr=%#x err=%v", addr, err)
	}
	want := foundationAddressPointer(addr)
	got := val.ArenaBorrowStub(val.EllipsisVal())
	if got != want {
		t.Fatalf("Ellipsis stub = %p, want canonical _Py_EllipsisObject %p", got, want)
	}
	if v := val.ArenaFromStub(got); !v.IsEllipsis() {
		t.Fatalf("ArenaFromStub(Ellipsis) = %v, want Ellipsis", v)
	}

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestBufferMetadataOffHeapZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	b := val.NewBytesVal([]byte("abcd"))
	stub := val.ArenaToStub(b)
	view := make([]byte, 80)
	viewPtr := unsafe.Pointer(&view[0])
	if rc := PyObject_GetBuffer(stub, viewPtr, 0); rc != 0 {
		_Py_DecRef(stub)
		t.Fatalf("PyObject_GetBuffer rc=%d", rc)
	}
	if got := PyBuffer_IsContiguous(viewPtr, 'C'); got != 1 {
		PyBuffer_Release(viewPtr)
		_Py_DecRef(stub)
		t.Fatalf("PyBuffer_IsContiguous = %d, want 1", got)
	}
	PyBuffer_Release(viewPtr)
	_Py_DecRef(stub)

	stub2 := val.ArenaToStub(val.NewBytesVal([]byte("wxyz")))
	view2 := make([]byte, 80)
	view2Ptr := unsafe.Pointer(&view2[0])
	buf := val.ArenaAllocBytes(4)
	if rc := PyBuffer_FillInfo(view2Ptr, stub2, buf, 4, 1, 0); rc != 0 {
		_Py_DecRef(stub2)
		t.Fatalf("PyBuffer_FillInfo rc=%d", rc)
	}
	if got := PyBuffer_IsContiguous(view2Ptr, 'C'); got != 1 {
		PyBuffer_Release(view2Ptr)
		t.Fatalf("FillInfo PyBuffer_IsContiguous = %d, want 1", got)
	}
	PyBuffer_Release(view2Ptr)

	foundationCheckCounts(t, arena, h0, c0, r0)
}

func TestPyArgParseIgnoresUnusedVarargSlotsZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	// Directly verify the bounded readers stop at the format/terminator count.
	// The backing arrays use uintptr so unused garbage slots are never scanned
	// as Go pointers.
	var a, b int64
	raw := [maxVarArgs]uintptr{}
	raw[0] = uintptr(unsafe.Pointer(&a))
	raw[1] = uintptr(unsafe.Pointer(&b))
	for i := 2; i < maxVarArgs; i++ {
		raw[i] = 4
	}
	if got := readPtrArray(unsafe.Pointer(&raw[0]), 2); len(got) != 2 {
		t.Fatalf("readPtrArray len=%d, want 2", len(got))
	}
	kw := [maxVarArgs]uintptr{}
	kw[0] = uintptr(unsafe.Pointer(&a))
	for i := 2; i < maxVarArgs; i++ {
		kw[i] = 4
	}
	if got := readPtrArrayUntilNil(unsafe.Pointer(&kw[0]), maxVarArgs); len(got) != 1 {
		t.Fatalf("readPtrArrayUntilNil len=%d, want 1", len(got))
	}
	units, _, _ := parseFormatUnits("L")
	if got := formatOutputCount(units); got != 1 {
		t.Fatalf("formatOutputCount(L)=%d, want 1", got)
	}
	units, _, _ = parseFormatUnits("O&O!")
	if got := formatOutputCount(units); got != 4 {
		t.Fatalf("formatOutputCount(O&O!)=%d, want 4", got)
	}

	// Unused vararg slots may contain arbitrary stack garbage. They must never
	// be read into Go pointer-typed storage, even across a GC stack shrink.
	args := PyTuple_New(1)
	arg := val.ArenaToStub(val.Int64Val(42))
	if rc := PyTuple_SetItem(args, 0, arg); rc != 0 {
		_Py_DecRef(args)
		t.Fatalf("PyTuple_SetItem rc=%d", rc)
	}
	var out int64
	outArr := [maxVarArgs]uintptr{}
	outArr[0] = uintptr(unsafe.Pointer(&out))
	for i := 1; i < maxVarArgs; i++ {
		outArr[i] = 4
	}
	fmtL := keepTestBytes([]byte("L\x00"))
	if rc := PyArg_ParseTuple(args, fmtL, unsafe.Pointer(&outArr[0])); rc != 1 || out != 42 {
		_Py_DecRef(args)
		t.Fatalf("PyArg_ParseTuple(L) rc=%d out=%d err=%v", rc, out, ErrOccurred())
	}

	kwDict := PyDict_New()
	kwlist := [maxVarArgs]uintptr{}
	kwlist[0] = uintptr(keepTestBytes([]byte("value\x00")))
	for i := 2; i < maxVarArgs; i++ {
		kwlist[i] = 4
	}
	out = 0
	outArr2 := [maxVarArgs]uintptr{}
	outArr2[0] = uintptr(unsafe.Pointer(&out))
	for i := 1; i < maxVarArgs; i++ {
		outArr2[i] = 4
	}
	if rc := PyArg_ParseTupleAndKeywords(args, kwDict, fmtL, unsafe.Pointer(&kwlist[0]), unsafe.Pointer(&outArr2[0])); rc != 1 || out != 42 {
		_Py_DecRef(kwDict)
		_Py_DecRef(args)
		t.Fatalf("PyArg_ParseTupleAndKeywords(L) rc=%d out=%d err=%v", rc, out, ErrOccurred())
	}
	runtime.GC()
	_Py_DecRef(kwDict)
	_Py_DecRef(args)

	foundationCheckCounts(t, arena, h0, c0, r0)
}
