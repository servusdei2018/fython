package val

import (
	"testing"
	"unsafe"
)

func TestExplicitSmallCLayoutPreserved(t *testing.T) {
	arena := NewShadowArena()
	if h, c, r := arena.LiveCounts(); h != 0 || c != 0 || r != 0 {
		t.Fatalf("new arena counts = (%d, %d, %d), want zero", h, c, r)
	}

	cls, err := NewType("shared_layout_small", []*PyType{ObjectType}, NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType: %v", err)
	}
	cls.Basicsize = 24
	cls.Native = &NativeTypeInfo{}
	blk := arena.ShadowType(cls)
	if blk == nil {
		t.Fatal("ShadowType returned nil")
	}
	if got := *(*int64)(unsafe.Add(blk, 32)); got != 24 {
		t.Fatalf("tp_basicsize = %d, want 24", got)
	}

	instance := NewCInstanceVal(cls)
	arena.mu.Lock()
	stub := arena.allocCustomVarLocked(instance, 0)
	arena.mu.Unlock()
	if stub == nil {
		t.Fatal("custom stub allocation returned nil")
	}
	if got := arena.customStubs[uintptr(stub)].size; got < CustomPayloadPrefixSize+24 {
		t.Fatalf("custom allocation = %d, want at least %d", got, CustomPayloadPrefixSize+24)
	}
	*stubRefcnt(stub) = 0
	arena.DeallocStub(stub)
	if h, c, r := arena.LiveCounts(); h != 0 || c != 0 || r != 0 {
		t.Fatalf("arena counts after cleanup = (%d, %d, %d), want zero", h, c, r)
	}
}

func TestExplicitCLayoutHintAndDefaultSize(t *testing.T) {
	arena := NewShadowArena()
	hint, err := NewType("shared_layout_hint", []*PyType{ObjectType}, NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType hint: %v", err)
	}
	hint.CExtBasicsize = 24
	hintBlk := arena.ShadowType(hint)
	if got := *(*int64)(unsafe.Add(hintBlk, 32)); got != 24 {
		t.Fatalf("hint tp_basicsize = %d, want 24", got)
	}
	if got := effectiveBasicsize(hint); got != 24 {
		t.Fatalf("effectiveBasicsize = %d, want 24", got)
	}

	plain, err := NewType("shared_layout_default", []*PyType{ObjectType}, NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType plain: %v", err)
	}
	plainBlk := arena.ShadowType(plain)
	if got := *(*int64)(unsafe.Add(plainBlk, 32)); got != 32 {
		t.Fatalf("default tp_basicsize = %d, want 32", got)
	}
}
