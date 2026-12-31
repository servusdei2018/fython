package val

import (
	"testing"
	"unsafe"
)

func TestShadowSliceStubLayoutAndZeroLeak(t *testing.T) {
	arena := NewShadowArena()
	// Initialize immortal singletons (including None) before baseline.
	noneStub := arena.ToStub(NoneVal())
	sliceTypeStub := arena.ShadowType(SliceType)
	h0, c0, r0 := arena.LiveCounts()
	if c0 != 0 {
		t.Fatalf("baseline customStubs count = %d, want 0", c0)
	}

	cases := []struct {
		name  string
		start Value
		stop  Value
		step  Value
		borr  bool
	}{
		{"all_ints_toStub", Int64Val(10), Int64Val(20), Int64Val(2), false},
		{"all_none_toStub", NoneVal(), NoneVal(), NoneVal(), false},
		{"mixed_toStub", Int64Val(0), NoneVal(), Int64Val(-1), false},
		{"all_ints_toBorrow", Int64Val(1), Int64Val(5), Int64Val(1), true},
		{"mixed_toBorrow", NoneVal(), Int64Val(99), NoneVal(), true},
	}

	for _, tc := range cases {
		sl := NewSliceVal(tc.start, tc.stop, tc.step)
		var stub unsafe.Pointer
		if tc.borr {
			stub = arena.toBorrowRaw(sl)
		} else {
			stub = arena.toStubRaw(sl)
		}
		if stub == nil {
			t.Fatalf("%s: stub is nil", tc.name)
		}

		info, ok := arena.customStubs[uintptr(stub)]
		if !ok {
			t.Fatalf("%s: missing customStubs entry", tc.name)
		}
		if info.kind != customKindSlice {
			t.Fatalf("%s: kind = %d, want %d", tc.name, info.kind, customKindSlice)
		}
		if info.size != 40 {
			t.Fatalf("%s: size = %d, want 40", tc.name, info.size)
		}

		if got := *(*unsafe.Pointer)(unsafe.Add(stub, StubOffType)); got != sliceTypeStub {
			t.Fatalf("%s: ob_type = %p, want %p", tc.name, got, sliceTypeStub)
		}
		if got := *(*int64)(unsafe.Add(stub, StubOffRefcnt)); got != 1 {
			t.Fatalf("%s: ob_refcnt = %d, want 1", tc.name, got)
		}

		pStart := *(*unsafe.Pointer)(unsafe.Add(stub, pySliceStartOff))
		pStop := *(*unsafe.Pointer)(unsafe.Add(stub, pySliceStopOff))
		pStep := *(*unsafe.Pointer)(unsafe.Add(stub, pySliceStepOff))
		if pStart == nil || pStop == nil || pStep == nil {
			t.Fatalf("%s: nil field pointer start=%p stop=%p step=%p", tc.name, pStart, pStop, pStep)
		}

		if tc.start.IsNone() && pStart != noneStub {
			t.Fatalf("%s: start stub = %p, want immortal None %p", tc.name, pStart, noneStub)
		}
		if tc.stop.IsNone() && pStop != noneStub {
			t.Fatalf("%s: stop stub = %p, want immortal None %p", tc.name, pStop, noneStub)
		}
		if tc.step.IsNone() && pStep != noneStub {
			t.Fatalf("%s: step stub = %p, want immortal None %p", tc.name, pStep, noneStub)
		}

		if got := arena.FromStub(pStart); got.Kind() != tc.start.Kind() {
			t.Fatalf("%s: start kind = %v, want %v", tc.name, got.Kind(), tc.start.Kind())
		}
		if got := arena.FromStub(pStop); got.Kind() != tc.stop.Kind() {
			t.Fatalf("%s: stop kind = %v, want %v", tc.name, got.Kind(), tc.stop.Kind())
		}
		if got := arena.FromStub(pStep); got.Kind() != tc.step.Kind() {
			t.Fatalf("%s: step kind = %v, want %v", tc.name, got.Kind(), tc.step.Kind())
		}

		roundTrip := arena.FromStub(stub)
		if roundTrip.Kind() != KindSlice {
			t.Fatalf("%s: FromStub kind = %v, want KindSlice", tc.name, roundTrip.Kind())
		}
		if roundTrip.AsSlice() != sl.AsSlice() {
			t.Fatalf("%s: FromStub returned different *PySlice pointer", tc.name)
		}

		// Second ToStub must reuse the stub and bump refcnt without duplicating child refs.
		stub2 := arena.ToStub(sl)
		if stub2 != stub {
			t.Fatalf("%s: second ToStub returned %p, want %p", tc.name, stub2, stub)
		}
		if got := *(*int64)(unsafe.Add(stub, StubOffRefcnt)); got != 2 {
			t.Fatalf("%s: ob_refcnt after second ToStub = %d, want 2", tc.name, got)
		}

		// Decref back to 0 and deallocate; child stubs must be decref'd cleanly.
		arena.decrefStub(stub)
		arena.decrefStub(stub)
		if _, ok := arena.customStubs[uintptr(stub)]; ok {
			t.Fatalf("%s: customStubs entry survived DeallocStub", tc.name)
		}
		if h, c, r := arena.LiveCounts(); h != h0 || c != c0 || r != r0 {
			t.Fatalf("%s: LiveCounts after dealloc = (%d,%d,%d), want (%d,%d,%d)", tc.name, h, c, r, h0, c0, r0)
		}
	}

	// Verify borrowStubNoLockCheck path directly.
	sl := NewSliceVal(Int64Val(7), Int64Val(14), NoneVal())
	arena.mu.Lock()
	bstub := arena.borrowStubNoLockCheck(sl)
	arena.mu.Unlock()
	if bstub == nil {
		t.Fatal("borrowStubNoLockCheck returned nil")
	}
	if info := arena.customStubs[uintptr(bstub)]; info.kind != customKindSlice || info.size != 40 {
		t.Fatalf("borrowStubNoLockCheck info = %+v, want kind=%d size=40", info, customKindSlice)
	}
	arena.decrefStub(bstub)
	if h, c, r := arena.LiveCounts(); h != h0 || c != c0 || r != r0 {
		t.Fatalf("LiveCounts after borrowStubNoLockCheck dealloc = (%d,%d,%d), want (%d,%d,%d)", h, c, r, h0, c0, r0)
	}
}
