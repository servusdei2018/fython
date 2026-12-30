package capi

import (
	"math"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

func TestFloatSubclassTpNewPreservesValueZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	defer release()
	ClearError()
	foundationWarmup()
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	subBlk := newTestStaticTypeBlock("test.SubFloat", val.TypeType, 32)
	*(*unsafe.Pointer)(unsafe.Add(subBlk, 256)) = val.ArenaShadowType(val.FloatType)
	if rc := PyType_Ready(subBlk); rc != 0 {
		t.Fatalf("PyType_Ready subFloat rc=%d", rc)
	}
	subType := val.ArenaTypeFromShadow(subBlk)
	subShadow := val.ArenaShadowType(subType)

	floatShadow := val.ArenaShadowType(val.FloatType)
	tpNew := *(*uintptr)(unsafe.Add(floatShadow, 312))
	if tpNew == 0 {
		t.Fatal("PyFloat_Type.tp_new is NULL")
	}
	var tpNewFn func(typ, args, kwargs unsafe.Pointer) unsafe.Pointer
	dynload.RegisterFunc(&tpNewFn, tpNew)

	callNew := func(typ unsafe.Pointer, items ...val.Value) unsafe.Pointer {
		args := PyTuple_New(int64(len(items)))
		for i, it := range items {
			st := val.ArenaToStub(it)
			if rc := PyTuple_SetItem(args, int64(i), st); rc != 0 {
				_Py_DecRef(args)
				t.Fatalf("PyTuple_SetItem(%d) rc=%d", i, rc)
			}
		}
		res := tpNewFn(typ, args, nil)
		_Py_DecRef(args)
		return res
	}

	// Exact float cases.
	for _, tc := range []struct {
		name string
		args []val.Value
		want float64
	}{
		{"empty", nil, 0.0},
		{"float", []val.Value{val.Float64Val(3.5)}, 3.5},
		{"int", []val.Value{val.Int64Val(-7)}, -7.0},
		{"bool", []val.Value{val.BoolVal(true)}, 1.0},
		{"str", []val.Value{val.NewStringVal("  -12.25 ")}, -12.25},
		{"inf", []val.Value{val.NewStringVal("inf")}, math.Inf(1)},
	} {
		res := callNew(floatShadow, tc.args...)
		if res == nil {
			t.Fatalf("%s: tp_new returned nil: %v", tc.name, ErrOccurred())
		}
		got := PyFloat_AsDouble(res)
		gotBits := *(*uint64)(unsafe.Add(res, 16))
		_Py_DecRef(res)
		if math.Float64bits(got) != math.Float64bits(tc.want) {
			t.Fatalf("%s: PyFloat_AsDouble = %v, want %v", tc.name, got, tc.want)
		}
		if gotBits != math.Float64bits(tc.want) {
			t.Fatalf("%s: ob_fval bits = %x, want %x", tc.name, gotBits, math.Float64bits(tc.want))
		}
	}

	// Invalid string raises ValueError.
	if res := callNew(floatShadow, val.NewStringVal("not-a-float")); res != nil {
		_Py_DecRef(res)
		t.Fatal("invalid string should return nil")
	}
	if !HasError() || !val.IsInstance(ErrOccurred(), val.ValueErrorType) {
		t.Fatalf("invalid string error = %v, want ValueError", ErrOccurred())
	}
	ClearError()

	// Too many args raises TypeError.
	if res := callNew(floatShadow, val.Float64Val(1.0), val.Float64Val(2.0)); res != nil {
		_Py_DecRef(res)
		t.Fatal("2 args should return nil")
	}
	if !HasError() || !val.IsInstance(ErrOccurred(), val.TypeErrorType) {
		t.Fatalf("2 args error = %v, want TypeError", ErrOccurred())
	}
	ClearError()

	// Non-empty kwargs raises TypeError.
	emptyArgs := PyTuple_New(0)
	kw := PyDict_New()
	k := val.ArenaToStub(val.NewStringVal("x"))
	v := val.ArenaToStub(val.Float64Val(1.0))
	if rc := PyDict_SetItem(kw, k, v); rc != 0 {
		t.Fatalf("PyDict_SetItem rc=%d", rc)
	}
	_Py_DecRef(k)
	_Py_DecRef(v)
	if res := tpNewFn(floatShadow, emptyArgs, kw); res != nil {
		_Py_DecRef(res)
		_Py_DecRef(kw)
		_Py_DecRef(emptyArgs)
		t.Fatal("non-empty kwargs should return nil")
	}
	_Py_DecRef(kw)
	_Py_DecRef(emptyArgs)
	if !HasError() || !val.IsInstance(ErrOccurred(), val.TypeErrorType) {
		t.Fatalf("kwargs error = %v, want TypeError", ErrOccurred())
	}
	ClearError()

	// __float__, __index__, and raising __float__.
	floatHolder, err := val.NewType("FloatHolder", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType FloatHolder: %v", err)
	}
	floatHolder.Dict.Set(val.InternString("__float__"), val.NewBuiltinFuncVal("__float__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.Float64Val(6.25)
	}))
	if res := callNew(floatShadow, val.NewInstanceOfType(floatHolder)); res == nil {
		t.Fatalf("__float__ tp_new returned nil: %v", ErrOccurred())
	} else {
		got := PyFloat_AsDouble(res)
		_Py_DecRef(res)
		if got != 6.25 {
			t.Fatalf("__float__ PyFloat_AsDouble = %v, want 6.25", got)
		}
	}

	idxHolder, err := val.NewType("IndexHolder", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType IndexHolder: %v", err)
	}
	idxHolder.Dict.Set(val.InternString("__index__"), val.NewBuiltinFuncVal("__index__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.Int64Val(9)
	}))
	if res := callNew(floatShadow, val.NewInstanceOfType(idxHolder)); res == nil {
		t.Fatalf("__index__ tp_new returned nil: %v", ErrOccurred())
	} else {
		got := PyFloat_AsDouble(res)
		_Py_DecRef(res)
		if got != 9.0 {
			t.Fatalf("__index__ PyFloat_AsDouble = %v, want 9.0", got)
		}
	}

	boomHolder, err := val.NewType("BoomFloatHolder", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType BoomFloatHolder: %v", err)
	}
	boomHolder.Dict.Set(val.InternString("__float__"), val.NewBuiltinFuncVal("__float__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		panic(val.NewException(val.RuntimeErrorType, "boom"))
	}))
	if res := callNew(floatShadow, val.NewInstanceOfType(boomHolder)); res != nil {
		_Py_DecRef(res)
		t.Fatal("raising __float__ should return nil")
	}
	if !HasError() || !val.IsInstance(ErrOccurred(), val.RuntimeErrorType) {
		t.Fatalf("raising __float__ error = %v, want RuntimeError", ErrOccurred())
	}
	ClearError()

	// Float subclass preserves ob_fval at offset +16 and PyFloat_AsDouble.
	subRes := callNew(subShadow, val.Float64Val(10.5))
	if subRes == nil {
		t.Fatalf("tp_new(subFloat, 10.5) returned nil: %v", ErrOccurred())
	}
	if gotType := val.ArenaTypeFromShadow(*(*unsafe.Pointer)(unsafe.Add(subRes, val.StubOffType))); gotType != subType {
		_Py_DecRef(subRes)
		t.Fatalf("subFloat ob_type = %v, want %v", gotType, subType)
	}
	if gotBits := *(*uint64)(unsafe.Add(subRes, 16)); gotBits != math.Float64bits(10.5) {
		_Py_DecRef(subRes)
		t.Fatalf("subFloat ob_fval bits = %x, want %x", gotBits, math.Float64bits(10.5))
	}
	if got := PyFloat_AsDouble(subRes); got != 10.5 {
		_Py_DecRef(subRes)
		t.Fatalf("subFloat PyFloat_AsDouble = %v, want 10.5", got)
	}
	// Passing a float subclass back into tp_new extracts its value.
	subRes2 := callNew(subShadow, val.ArenaFromStub(subRes))
	_Py_DecRef(subRes)
	if subRes2 == nil {
		t.Fatalf("tp_new(subFloat, subRes) returned nil: %v", ErrOccurred())
	}
	if got := PyFloat_AsDouble(subRes2); got != 10.5 {
		_Py_DecRef(subRes2)
		t.Fatalf("subFloat copy PyFloat_AsDouble = %v, want 10.5", got)
	}
	_Py_DecRef(subRes2)

	releaseTestTypeMetaStubs(subBlk)
	foundationCheckCounts(t, arena, h0, c0, r0)
}
