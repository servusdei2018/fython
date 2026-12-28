package val

import (
	"testing"
	"unsafe"
)

func TestListMirrorReadinessZeroLeak(t *testing.T) {
	arena := GetDefaultArena()
	_ = arena.BorrowStub(NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	inner1 := NewListVal(NewStringVal("x"), NewStringVal("y"))
	inner2 := NewListVal(NewStringVal("z"))
	outer := NewListVal(inner1, inner2)

	// Syncing a list without a stub creates and releases temporary child
	// stubs. Those temporary stubs must not sync their uninitialized mirrors
	// back into the Go child lists.
	ArenaSyncListFromGo(outer)
	if got := inner1.AsList().Items; len(got) != 2 || !got[0].StringEquals("x") || !got[1].StringEquals("y") {
		t.Fatalf("inner1 corrupted after outer sync: %v", got)
	}
	if got := inner2.AsList().Items; len(got) != 1 || !got[0].StringEquals("z") {
		t.Fatalf("inner2 corrupted after outer sync: %v", got)
	}

	// A real list stub must mirror its Go items and round-trip without loss.
	stub := arena.ToStub(inner1)
	if got := arena.FromStub(stub); !got.IsList() || len(got.AsList().Items) != 2 || !got.AsList().Items[0].StringEquals("x") {
		t.Fatalf("inner1 round-trip = %v", got)
	}
	*(*int64)(stub) = 0
	arena.DeallocStub(stub)

	if h, c, r := arena.LiveCounts(); h != h0 || c != c0 || r != r0 {
		t.Fatalf("list mirror test leaked: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h, c, r)
	}
}

func TestTypeBlockSizeHeapTypeLayoutZeroLeak(t *testing.T) {
	if TypeBlockSize < 1024 {
		t.Fatalf("TypeBlockSize = %d, want at least 1024 for PyHeapTypeObject/PyArray_DTypeMeta", TypeBlockSize)
	}
	arena := NewShadowArena()
	h0, c0, r0 := arena.LiveCounts()

	t1 := MustNewType("LayoutTypeOne", []*PyType{ObjectType}, nil)
	t2 := MustNewType("LayoutTypeTwo", []*PyType{ObjectType}, nil)
	b1 := arena.ShadowType(t1)
	b2 := arena.ShadowType(t2)
	if b1 == nil || b2 == nil {
		t.Fatal("ShadowType returned nil")
	}
	// Write into the tail of the first block (where C DTypeMeta extensions
	// live) and verify the second block's header is untouched.
	*(*uint64)(unsafe.Add(b1, 0x3d0)) = 0xfeedfacecafebeef
	if *(*uint64)(unsafe.Add(b2, 0x3d0)) == 0xfeedfacecafebeef {
		t.Fatal("type blocks overlap at offset 0x3d0")
	}
	if got := *(*unsafe.Pointer)(unsafe.Add(b2, 24)); got == nil {
		t.Fatal("second type block tp_name was corrupted")
	}
	if h, c, r := arena.LiveCounts(); h != h0 || c != c0 || r != r0 {
		t.Fatalf("type block layout test leaked: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h, c, r)
	}
}
