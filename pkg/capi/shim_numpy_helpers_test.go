package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestShimHandledExceptionZeroLeak verifies PyErr_GetHandledException and
// PyErr_SetHandledException preserve ownership, treat Py_None as NULL, and
// leave zero live stubs after clearing.
func TestShimHandledExceptionZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()

	var getHandled func() unsafe.Pointer
	var setHandled func(unsafe.Pointer)
	foundationBind(t, handle, "PyErr_GetHandledException", &getHandled)
	foundationBind(t, handle, "PyErr_SetHandledException", &setHandled)

	// Start clean.
	setHandled(nil)
	if got := getHandled(); got != nil {
		_Py_DecRef(got)
		t.Fatalf("expected NULL handled exception initially, got %p", got)
	}

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	exc := val.NewException(val.ValueErrorType, "handled-test")
	excStub := val.ArenaToStub(exc)
	setHandled(excStub)
	// Caller releases its own reference; the shim must hold a strong reference.
	_Py_DecRef(excStub)

	got1 := getHandled()
	if got1 == nil {
		t.Fatal("expected non-NULL handled exception")
	}
	if !val.ArenaFromStub(got1).IsInstance() || val.ArenaFromStub(got1).Type() != val.ValueErrorType {
		_Py_DecRef(got1)
		t.Fatalf("unexpected handled exception value: %v", val.ArenaFromStub(got1))
	}
	_Py_DecRef(got1)

	// Replacing with Py_None clears the handled exception.
	noneStub := val.ArenaBorrowStub(val.NoneVal())
	setHandled(noneStub)
	if got2 := getHandled(); got2 != nil {
		_Py_DecRef(got2)
		t.Fatalf("expected NULL after PyErr_SetHandledException(None), got %p", got2)
	}

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestShimSequenceSetItemZeroLeak verifies PySequence_SetItem handles item
// assignment, deletion (NULL value), negative indices, and NULL sequence error.
func TestShimSequenceSetItemZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()

	var seqSetItem func(unsafe.Pointer, int64, unsafe.Pointer) int32
	foundationBind(t, handle, "PySequence_SetItem", &seqSetItem)

	if rc := seqSetItem(nil, 0, nil); rc != -1 || !HasError() {
		t.Fatalf("expected (-1, error) for NULL sequence, got rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	lst := val.NewListVal(val.Int64Val(1), val.Int64Val(2), val.Int64Val(3))
	lstStub := val.ArenaToStub(lst)
	v99 := val.ArenaToStub(val.Int64Val(99))

	if rc := seqSetItem(lstStub, 1, v99); rc != 0 {
		t.Fatalf("PySequence_SetItem(1, 99) failed: rc=%d hasErr=%v", rc, HasError())
	}
	if rc := seqSetItem(lstStub, -1, v99); rc != 0 {
		t.Fatalf("PySequence_SetItem(-1, 99) failed: rc=%d hasErr=%v", rc, HasError())
	}
	_Py_DecRef(v99)

	items := lst.AsList().Items
	if len(items) != 3 || items[0].AsInt64() != 1 || items[1].AsInt64() != 99 || items[2].AsInt64() != 99 {
		t.Fatalf("unexpected list contents after set: %v", items)
	}

	// Delete middle element via NULL value.
	if rc := seqSetItem(lstStub, 1, nil); rc != 0 {
		t.Fatalf("PySequence_SetItem(1, NULL) delete failed: rc=%d hasErr=%v", rc, HasError())
	}
	items = lst.AsList().Items
	if len(items) != 2 || items[0].AsInt64() != 1 || items[1].AsInt64() != 99 {
		t.Fatalf("unexpected list contents after delete: %v", items)
	}

	_Py_DecRef(lstStub)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestShimContextVarResetZeroLeak verifies PyContextVar_Reset validates NULL
// arguments, invokes var.reset(token), and leaves zero live stubs.
func TestShimContextVarResetZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()

	var cvReset func(unsafe.Pointer, unsafe.Pointer) int32
	foundationBind(t, handle, "PyContextVar_Reset", &cvReset)

	if rc := cvReset(nil, nil); rc != -1 || !HasError() {
		t.Fatalf("expected (-1, error) for NULL args, got rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()

	var gotToken val.Value
	varType := val.MustNewType("FakeContextVar", []*val.PyType{val.ObjectType}, nil)
	varType.Dict.Set(val.InternString("reset"), val.NewBuiltinFuncVal("reset", func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) >= 2 {
			gotToken = args[1]
		}
		return val.NoneVal()
	}))
	// Warm the immortal shadow type before snapshotting arena counts.
	_ = val.ArenaShadowType(varType)
	varInst := val.NewInstanceOfType(varType)
	tokVal := val.NewStringVal("tok-1")

	arena := val.GetDefaultArena()

	varStub := val.ArenaToStub(varInst)
	tokStub := val.ArenaToStub(tokVal)

	// Warm any immortal shadow/sentinel state on first call.
	if rc := cvReset(varStub, tokStub); rc != 0 {
		t.Fatalf("warmup PyContextVar_Reset failed: rc=%d hasErr=%v err=%v", rc, HasError(), ErrOccurred().String())
	}
	h0, c0, r0 := arena.LiveCounts()

	if rc := cvReset(varStub, tokStub); rc != 0 {
		t.Fatalf("PyContextVar_Reset failed: rc=%d hasErr=%v err=%v", rc, HasError(), ErrOccurred().String())
	}
	if !gotToken.IsAnyString() || gotToken.AsString() != "tok-1" {
		t.Fatalf("expected token 'tok-1', got %v", gotToken)
	}

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak across cvReset call: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}

	_Py_DecRef(tokStub)
	_Py_DecRef(varStub)
}

// TestShimModuleExecDefAndFromDefAndSpec2ZeroLeak verifies
// PyModule_FromDefAndSpec2 and PyModule_ExecDef NULL guards, default
// PyModule_Create2 path, __spec__ assignment, and zero-slot exec handling.
func TestShimModuleExecDefAndFromDefAndSpec2ZeroLeak(t *testing.T) {
	handle := foundationOpenShim(t)
	release := AcquireGIL(&val.ExecContext{})
	defer release()
	ClearError()
	foundationWarmup()

	var execDef func(unsafe.Pointer, unsafe.Pointer) int32
	var fromDefAndSpec2 func(unsafe.Pointer, unsafe.Pointer, int32) unsafe.Pointer
	foundationBind(t, handle, "PyModule_ExecDef", &execDef)
	foundationBind(t, handle, "PyModule_FromDefAndSpec2", &fromDefAndSpec2)

	if rc := execDef(nil, nil); rc != -1 || !HasError() {
		t.Fatalf("expected (-1, error) for NULL PyModule_ExecDef, got rc=%d hasErr=%v", rc, HasError())
	}
	ClearError()

	if mod := fromDefAndSpec2(nil, nil, 1013); mod != nil || !HasError() {
		t.Fatalf("expected (NULL, error) for NULL PyModule_FromDefAndSpec2, got mod=%p hasErr=%v", mod, HasError())
	}
	ClearError()

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	// Construct a minimal zeroed PyModuleDef layout (128 bytes) with name set.
	// Slots pointer at offset 72 is NULL.
	defBuf := make([]byte, 128)
	nameBytes := append([]byte("test_zero_slot_mod"), 0)
	namePtr := unsafe.Pointer(&nameBytes[0])
	*(*unsafe.Pointer)(unsafe.Add(unsafe.Pointer(&defBuf[0]), 40)) = namePtr // m_name
	defPtr := unsafe.Pointer(&defBuf[0])

	specMod := val.NewModuleVal("fake_spec", "")
	specStub := val.ArenaToStub(specMod)

	modStub := fromDefAndSpec2(defPtr, specStub, 1013)
	if modStub == nil {
		t.Fatalf("PyModule_FromDefAndSpec2 returned NULL (hasErr=%v)", HasError())
	}
	modVal := val.ArenaFromStub(modStub)
	if !modVal.IsModule() || modVal.AsModule().Name != "test_zero_slot_mod" {
		_Py_DecRef(modStub)
		_Py_DecRef(specStub)
		t.Fatalf("unexpected module value: %v", modVal)
	}
	if gotSpec, ok := modVal.AsModule().Dict.Get(val.InternString("__spec__")); !ok || gotSpec.HeaderPtr() != specMod.HeaderPtr() {
		_Py_DecRef(modStub)
		_Py_DecRef(specStub)
		t.Fatalf("expected __spec__ to be set, got ok=%v spec=%v", ok, gotSpec)
	}

	if rc := execDef(modStub, defPtr); rc != 0 {
		_Py_DecRef(modStub)
		_Py_DecRef(specStub)
		t.Fatalf("PyModule_ExecDef with NULL slots failed: rc=%d hasErr=%v", rc, HasError())
	}

	_Py_DecRef(modStub)
	_Py_DecRef(specStub)

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
