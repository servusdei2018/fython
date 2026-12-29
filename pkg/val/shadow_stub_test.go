package val

import (
	"testing"
	"unsafe"
)

// TestFromStubCustomBeforeTypeReverseZeroLeak verifies custom stubs and type
// blocks resolve correctly with customStubs checked before typeReverse.
func TestFromStubCustomBeforeTypeReverseZeroLeak(t *testing.T) {
	arena := NewShadowArena()
	_ = arena.ToStub(NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	vals := []Value{
		NewStringVal("hello"),
		NewBytesVal([]byte("abc")),
		Int64Val(123456789),
		Float64Val(1.5),
		NewListVal(Int64Val(1)),
		NewTupleVal(Int64Val(2)),
		NewDictVal(4),
	}
	stubs := make([]unsafe.Pointer, len(vals))
	for i, v := range vals {
		s := arena.ToStub(v)
		if s == nil {
			t.Fatalf("ToStub(%d) returned nil", i)
		}
		stubs[i] = s
		arena.mu.Lock()
		_, isCustom := arena.customStubs[uintptr(s)]
		_, isType := arena.typeReverse[uintptr(s)]
		arena.mu.Unlock()
		if !isCustom || isType {
			t.Fatalf("stub %d custom=%v type=%v, want custom=true type=false", i, isCustom, isType)
		}
		if got := arena.FromStub(s); got.Kind() != v.Kind() {
			t.Fatalf("FromStub(%d) kind = %v, want %v", i, got.Kind(), v.Kind())
		}
	}

	tp := MustNewType("StubLookupType", []*PyType{ObjectType}, nil)
	blk := arena.ShadowType(tp)
	if blk == nil {
		t.Fatal("ShadowType returned nil")
	}
	arena.mu.Lock()
	_, isCustom := arena.customStubs[uintptr(blk)]
	_, isType := arena.typeReverse[uintptr(blk)]
	arena.mu.Unlock()
	if isCustom || !isType {
		t.Fatalf("type block custom=%v type=%v, want custom=false type=true", isCustom, isType)
	}
	if got := arena.FromStub(blk); !got.IsType() || got.AsType() != tp {
		t.Fatalf("FromStub(type block) = %v, want type %v", got, tp)
	}

	for _, s := range stubs {
		*(*int64)(s) = 0
		arena.DeallocStub(s)
	}
	if h, c, r := arena.LiveCounts(); h != h0 || c != c0 || r != r0 {
		t.Fatalf("fromStub custom/type test leaked: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h, c, r)
	}
}

// TestBorrowStubAndToStubRawZeroLeak verifies BorrowStub returns the same
// borrowed stub without extra refcount and toStubRaw does not activate owners.
func TestBorrowStubAndToStubRawZeroLeak(t *testing.T) {
	arena := NewShadowArena()
	_ = arena.ToStub(NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	owner := NewListVal(NewStringVal("borrow"), Int64Val(5))
	raw := arena.toStubRaw(owner)
	if raw == nil {
		t.Fatal("toStubRaw returned nil")
	}
	if arena.ownerVisible(owner) {
		t.Fatal("toStubRaw activated owner visibility")
	}
	rcBefore := *(*int64)(raw)
	borrowed := arena.BorrowStub(owner)
	if borrowed != raw {
		t.Fatalf("BorrowStub returned %p, want %p", borrowed, raw)
	}
	if rcAfter := *(*int64)(raw); rcAfter != rcBefore {
		t.Fatalf("BorrowStub changed refcount: %d -> %d", rcBefore, rcAfter)
	}
	if !arena.ownerVisible(owner) {
		t.Fatal("BorrowStub did not activate list owner")
	}

	tp := MustNewType("StubRawType", []*PyType{ObjectType}, nil)
	blk := arena.toStubRaw(TypeVal(tp))
	if blk == nil {
		t.Fatal("toStubRaw(type) returned nil")
	}
	if got := arena.FromStub(blk); !got.IsType() || got.AsType() != tp {
		t.Fatalf("FromStub(type) = %v, want %v", got, tp)
	}

	*(*int64)(raw) = 0
	arena.DeallocStub(raw)
	if arena.ownerVisible(owner) {
		t.Fatal("owner still visible after dealloc")
	}
	if h, c, r := arena.LiveCounts(); h != h0 || c != c0 || r != r0 {
		t.Fatalf("borrow/toStubRaw test leaked: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h, c, r)
	}
}
