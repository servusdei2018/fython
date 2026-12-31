package capi

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/dynload"
	"github.com/servusdei2018/fython/pkg/val"
)

// TestPySlotsIntptrGeneralHandlingZeroLeak verifies that integer slots are
// always read into the integer field and never into an unsafe.Pointer,
// regardless of the PySlot_INTPTR flag. CPython's PySlot_INTPTR flag marks
// data slots generally (including pointer slots such as tp_name/tp_slots),
// while integer slots such as tp_extra_basicsize/tp_flags can have flags == 0.
// Values such as 0x40/0x78 look like invalid pointers to the GC; keeping them
// out of pointer fields prevents stack/heap scan failures.
func TestPySlotsIntptrGeneralHandlingZeroLeak(t *testing.T) {
	type pySlot struct {
		id       uint16
		flags    uint16
		reserved uint32
		ptr      uintptr
	}
	type legacySlot struct {
		id  int32
		pad int32
		ptr uintptr
	}

	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	name := []byte("intptr.Sample\x00")
	nested := []pySlot{
		{id: uint16(slot_tp_extra_basicsize), flags: 0, ptr: 0x78},
		{id: 0},
	}
	slots := []pySlot{
		// Pointer data slot carrying PySlot_INTPTR (as PyO3 emits).
		{id: uint16(slot_tp_name), flags: pySlotFlagIntptr, ptr: uintptr(unsafe.Pointer(&name[0]))},
		// Integer slots with flags == 0 (as PyO3 emits for SIZE/UINT64).
		{id: uint16(slot_tp_basicsize), flags: 0, ptr: 0x40},
		{id: uint16(slot_tp_itemsize), flags: 0, ptr: 0x78},
		{id: uint16(slot_tp_extra_basicsize), flags: 0, ptr: 0x18},
		{id: uint16(slot_tp_flags), flags: 0, ptr: 0x1000},
		// Module integer slot with PySlot_INTPTR.
		{id: uint16(slot_mod_state_size), flags: pySlotFlagIntptr, ptr: 0x40},
		// Pointer data slot carrying PySlot_INTPTR, recursing into nested slots.
		{id: uint16(slot_tp_slots), flags: pySlotFlagIntptr, ptr: uintptr(unsafe.Pointer(&nested[0]))},
		{id: 0},
	}
	legacy := []legacySlot{
		{id: slot_tp_name, ptr: uintptr(unsafe.Pointer(&name[0]))},
		{id: slot_tp_basicsize, ptr: 0x40},
		{id: slot_tp_itemsize, ptr: 0x78},
		{id: slot_tp_extra_basicsize, ptr: 0x18},
		{id: slot_tp_flags, ptr: 0x1000},
		{id: 0},
	}

	wantIDs := []int32{
		slot_tp_name,
		slot_tp_basicsize,
		slot_tp_itemsize,
		slot_tp_extra_basicsize,
		slot_tp_flags,
		slot_mod_state_size,
		slot_tp_extra_basicsize,
	}
	wantIvals := []uintptr{0, 0x40, 0x78, 0x18, 0x1000, 0x40, 0x78}

	checkEntries := func(label string, entries []typeSlotEntry) {
		t.Helper()
		if len(entries) != len(wantIDs) {
			t.Fatalf("%s: got %d entries, want %d: %+v", label, len(entries), len(wantIDs), entries)
		}
		for i, e := range entries {
			if e.id != wantIDs[i] {
				t.Fatalf("%s[%d]: id=%d, want %d", label, i, e.id, wantIDs[i])
			}
			if e.ival != wantIvals[i] {
				t.Fatalf("%s[%d]: ival=%#x, want %#x", label, i, e.ival, wantIvals[i])
			}
			if i == 0 {
				if e.pfunc != unsafe.Pointer(&name[0]) {
					t.Fatalf("%s[%d]: pfunc=%p, want %p", label, i, e.pfunc, unsafe.Pointer(&name[0]))
				}
			} else if e.pfunc != nil {
				t.Fatalf("%s[%d]: integer slot stored %p in pfunc", label, i, e.pfunc)
			}
		}
	}

	// Force GC/stack scans while the slot arrays and parsed entries are live.
	for range 32 {
		entries := readPySlots(unsafe.Pointer(&slots[0]))
		checkEntries("readPySlots", entries)
		runtime.GC()
		runtime.KeepAlive(entries)

		legacyEntries := readSlotArray(unsafe.Pointer(&legacy[0]))
		if len(legacyEntries) != 5 {
			t.Fatalf("readSlotArray: got %d entries, want 5", len(legacyEntries))
		}
		for j, e := range legacyEntries {
			if e.id != wantIDs[j] || e.ival != wantIvals[j] {
				t.Fatalf("readSlotArray[%d]: id=%d ival=%#x, want id=%d ival=%#x", j, e.id, e.ival, wantIDs[j], wantIvals[j])
			}
			if j == 0 {
				if e.pfunc != unsafe.Pointer(&name[0]) {
					t.Fatalf("readSlotArray[%d]: pfunc=%p, want %p", j, e.pfunc, unsafe.Pointer(&name[0]))
				}
			} else if e.pfunc != nil {
				t.Fatalf("readSlotArray[%d]: integer slot stored %p in pfunc", j, e.pfunc)
			}
		}
		runtime.GC()
		runtime.KeepAlive(legacyEntries)
	}

	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("slot parsing leaked arena state: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}

// TestPyTypeFromSlotsIntptrGeneralZeroLeak exercises PyType_FromSlots with the
// slot flag pattern emitted by PyO3 (pointer data slots flagged INTPTR,
// integer slots with flags == 0) and small integer values, then checks that
// only the fixed per-type shadow metadata footprint is allocated.
func TestPyTypeFromSlotsIntptrGeneralZeroLeak(t *testing.T) {
	type pySlot struct {
		id       uint16
		flags    uint16
		reserved uint32
		ptr      uintptr
	}

	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	warmName := []byte("intptr.Warm\x00")
	warmSlots := []pySlot{
		{id: uint16(slot_tp_name), flags: pySlotFlagStatic, ptr: uintptr(unsafe.Pointer(&warmName[0]))},
		{id: 0},
	}
	if warmStub := PyType_FromSlots(unsafe.Pointer(&warmSlots[0])); warmStub == nil {
		t.Fatalf("PyType_FromSlots(warm) returned nil (hasErr=%v)", HasError())
	}
	_, cw, _ := arena.LiveCounts()
	perTypeCustom := cw - c0

	typeName := []byte("intptr.Type\x00")
	typeSlots := []pySlot{
		{id: uint16(slot_tp_name), flags: pySlotFlagIntptr, ptr: uintptr(unsafe.Pointer(&typeName[0]))},
		{id: uint16(slot_tp_basicsize), flags: 0, ptr: 0x40},
		{id: uint16(slot_tp_itemsize), flags: 0, ptr: 0x78},
		{id: uint16(slot_mod_state_size), flags: pySlotFlagIntptr, ptr: 0x40},
		{id: 0},
	}
	tpStub := PyType_FromSlots(unsafe.Pointer(&typeSlots[0]))
	if tpStub == nil {
		t.Fatalf("PyType_FromSlots returned nil (hasErr=%v)", HasError())
	}
	tp := val.ArenaFromStub(tpStub).AsType()
	if tp.Name != "intptr.Type" {
		t.Fatalf("type name = %q, want intptr.Type", tp.Name)
	}
	if tp.Basicsize != 0x40 {
		t.Fatalf("basicsize = %d, want %d", tp.Basicsize, 0x40)
	}
	if tp.Itemsize != 0x78 {
		t.Fatalf("itemsize = %d, want %d", tp.Itemsize, 0x78)
	}
	_Py_DecRef(tpStub)

	h1, c1, r1 := arena.LiveCounts()
	if c1-c0 != 2*perTypeCustom {
		t.Fatalf("PyType_FromSlots custom block growth = %d, want 2×%d per-type metadata: before=(%d,%d,%d) after=(%d,%d,%d)", c1-c0, perTypeCustom, h0, c0, r0, h1, c1, r1)
	}
	_ = h1
	_ = r1
}

// TestSlotSqContainsErrorSyncZeroLeak verifies that PyType_FromSlots's
// slot_sq_contains wrapper returns true/false normally, clears a stale Go
// exception when C caught it inline and returned 0, and propagates genuine
// res < 0 errors (and Python __contains__ errors) with zero arena leaks.
func TestSlotSqContainsErrorSyncZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	ctx := &val.ExecContext{}
	rel := AcquireGIL(ctx)
	defer rel()
	ClearError()
	foundationWarmup()

	arena := val.GetDefaultArena()
	_ = val.ArenaShadowType(val.KeyErrorType)
	_ = val.ArenaShadowType(val.StrType)
	_ = val.ArenaShadowType(val.IntType)

	type pySlot struct {
		id       uint16
		flags    uint16
		reserved uint32
		ptr      uintptr
	}

	sqContainsCB := dynload.NewCallback(func(self, item unsafe.Pointer) int32 {
		v := val.ArenaFromStub(item)
		if v.IsAnyString() {
			switch v.AsString() {
			case "hit":
				return 1
			case "miss":
				return 0
			case "caught":
				// Simulate a C sq_contains that raised KeyError in Go/C and
				// cleared the C thread state before returning 0 (miss).
				ctx.Raise(val.NewException(val.KeyErrorType, "caught inline"))
				ClearError()
				return 0
			case "error":
				pyErrSetString(val.KeyErrorType, "genuine key error")
				return -1
			}
		}
		return 0
	})

	typeName := []byte("seqprobe.Contains\x00")
	slots := []pySlot{
		{id: uint16(slot_tp_name), flags: pySlotFlagIntptr, ptr: uintptr(unsafe.Pointer(&typeName[0]))},
		{id: uint16(slot_sq_contains), flags: 0, ptr: sqContainsCB},
		{id: 0},
	}
	tpStub := PyType_FromSlots(unsafe.Pointer(&slots[0]))
	if tpStub == nil {
		t.Fatalf("PyType_FromSlots returned nil (hasErr=%v)", HasError())
	}
	defer _Py_DecRef(tpStub)

	tp := val.ArenaFromStub(tpStub).AsType()
	containsFn, ok := tp.Dict.Get(val.InternString("__contains__"))
	if !ok {
		t.Fatal("expected __contains__ to be installed by slot_sq_contains")
	}
	inst := val.NewInstanceOfType(tp)
	hitVal := val.NewStringVal("hit")
	missVal := val.NewStringVal("miss")
	caughtVal := val.NewStringVal("caught")
	errorVal := val.NewStringVal("error")

	pyType := val.MustNewType("PyContainsRaise", []*val.PyType{val.ObjectType}, nil)
	pyType.Dict.Set(val.DunderContains, val.NewBuiltinFuncVal("PyContainsRaise.__contains__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		ctx.Raise(val.NewException(val.KeyErrorType, "py key error"))
		return val.BoolVal(false)
	}))
	_ = val.ArenaShadowType(pyType)

	h0, c0, r0 := arena.LiveCounts()

	// Own stubs for the borrowed args passed through slot_sq_contains.
	instStub := val.ArenaToStub(inst)
	hitStub := val.ArenaToStub(hitVal)
	missStub := val.ArenaToStub(missVal)
	caughtStub := val.ArenaToStub(caughtVal)
	errorStub := val.ArenaToStub(errorVal)

	if got := ctx.Invoke2(containsFn, inst, hitVal); !got.IsBool() || !got.AsBool() || ctx.HasException() {
		t.Fatalf("hit = (%v, exc=%v), want (true, nil)", got, ctx.ActiveException)
	}
	if got := ctx.Invoke2(containsFn, inst, missVal); !got.IsBool() || got.AsBool() || ctx.HasException() {
		t.Fatalf("miss = (%v, exc=%v), want (false, nil)", got, ctx.ActiveException)
	}
	if got := ctx.Invoke2(containsFn, inst, caughtVal); !got.IsBool() || got.AsBool() || ctx.HasException() {
		t.Fatalf("caught = (%v, exc=%v), want (false, nil)", got, ctx.ActiveException)
	}
	got := ctx.Invoke2(containsFn, inst, errorVal)
	if !got.IsBool() || got.AsBool() {
		t.Fatalf("error return = %v, want false", got)
	}
	if !ctx.HasException() || !val.IsInstance(ctx.ActiveException, val.KeyErrorType) {
		t.Fatalf("error exc = %v, want KeyError", ctx.ActiveException)
	}
	ClearError()

	_Py_DecRef(errorStub)
	_Py_DecRef(caughtStub)
	_Py_DecRef(missStub)
	_Py_DecRef(hitStub)
	_Py_DecRef(instStub)

	// Python __contains__ raising KeyError propagates unchanged.
	pyInst := val.NewInstanceOfType(pyType)
	pyStub := val.ArenaToStub(pyInst)
	keyStub := val.ArenaToStub(val.NewStringVal("k"))
	if rc := PySequence_Contains(pyStub, keyStub); rc != -1 {
		_Py_DecRef(keyStub)
		_Py_DecRef(pyStub)
		t.Fatalf("PySequence_Contains(py raising) = %d, want -1", rc)
	}
	if !ctx.HasException() || !val.IsInstance(ctx.ActiveException, val.KeyErrorType) {
		_Py_DecRef(keyStub)
		_Py_DecRef(pyStub)
		t.Fatalf("PySequence_Contains(py raising) exc = %v, want KeyError", ctx.ActiveException)
	}
	ClearError()
	_Py_DecRef(keyStub)
	_Py_DecRef(pyStub)

	foundationCheckCounts(t, arena, h0, c0, r0)
}
