package val

import (
	"testing"
	"unsafe"
)

func TestShadowTypeObTypeMatchesMetaclass(t *testing.T) {
	arena := NewShadowArena()

	// Multi-level custom metaclass hierarchy: Meta2 -> Meta1 -> type.
	meta1, err := NewTypeWithMeta("Meta1", []*PyType{TypeType}, NewDictVal(4).AsDict(), TypeType)
	if err != nil {
		t.Fatalf("NewTypeWithMeta Meta1: %v", err)
	}
	meta2, err := NewTypeWithMeta("Meta2", []*PyType{meta1}, NewDictVal(4).AsDict(), TypeType)
	if err != nil {
		t.Fatalf("NewTypeWithMeta Meta2: %v", err)
	}
	cls1, err := NewTypeWithMeta("Cls1", []*PyType{ObjectType}, NewDictVal(4).AsDict(), meta1)
	if err != nil {
		t.Fatalf("NewTypeWithMeta Cls1: %v", err)
	}
	cls2, err := NewTypeWithMeta("Cls2", []*PyType{cls1}, NewDictVal(4).AsDict(), meta2)
	if err != nil {
		t.Fatalf("NewTypeWithMeta Cls2: %v", err)
	}

	// Verify ShadowType blocks directly (Py_TYPE(cls) target for C extensions).
	typeBlk := arena.ShadowType(TypeType)
	meta1Blk := arena.ShadowType(meta1)
	meta2Blk := arena.ShadowType(meta2)
	cls1Blk := arena.ShadowType(cls1)
	cls2Blk := arena.ShadowType(cls2)

	if got := *(*unsafe.Pointer)(unsafe.Add(typeBlk, 8)); got != typeBlk {
		t.Fatalf("type->ob_type = %p, want self %p", got, typeBlk)
	}
	if got := *(*unsafe.Pointer)(unsafe.Add(meta1Blk, 8)); got != typeBlk {
		t.Fatalf("Meta1->ob_type = %p, want type %p", got, typeBlk)
	}
	if got := *(*unsafe.Pointer)(unsafe.Add(meta2Blk, 8)); got != typeBlk {
		t.Fatalf("Meta2->ob_type = %p, want type %p", got, typeBlk)
	}
	if got := *(*unsafe.Pointer)(unsafe.Add(cls1Blk, 8)); got != meta1Blk {
		t.Fatalf("Cls1->ob_type = %p, want Meta1 %p (type=%p)", got, meta1Blk, typeBlk)
	}
	if got := *(*unsafe.Pointer)(unsafe.Add(cls2Blk, 8)); got != meta2Blk {
		t.Fatalf("Cls2->ob_type = %p, want Meta2 %p (type=%p)", got, meta2Blk, typeBlk)
	}

	// Verify ToStub(TypeVal(t)) also reports the exact metaclass in ob_type
	// and does not leak refcounted handles or reverse entries.
	_ = arena.ToStub(NoneVal()) // initialize immortal singletons first
	h0, c0, r0 := arena.LiveCounts()
	cls1Stub := arena.ToStub(TypeVal(cls1))
	cls2Stub := arena.ToStub(TypeVal(cls2))
	if got := *(*unsafe.Pointer)(unsafe.Add(cls1Stub, 8)); got != meta1Blk {
		t.Fatalf("ToStub(Cls1)->ob_type = %p, want Meta1 %p", got, meta1Blk)
	}
	if got := *(*unsafe.Pointer)(unsafe.Add(cls2Stub, 8)); got != meta2Blk {
		t.Fatalf("ToStub(Cls2)->ob_type = %p, want Meta2 %p", got, meta2Blk)
	}
	if got := arena.FromStub(cls2Stub); got.Type() != meta2 {
		t.Fatalf("FromStub(Cls2).Type() = %v, want %v", got.Type(), meta2)
	}
	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena.LiveCounts() leaked: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
