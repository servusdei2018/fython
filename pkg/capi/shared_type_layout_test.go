package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestShimExplicitSmallCLayoutPreserved(t *testing.T) {
	cls := val.MustNewType("shim_shared_layout_small", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	cls.Basicsize = 24
	cls.Native = &val.NativeTypeInfo{}
	storage := make([]byte, 512)
	blk := unsafe.Pointer(&storage[0])

	// Set up the shadow type before checking its C-visible layout.
	initShimTypeBlock(cls, blk)
	if got := *(*int64)(unsafe.Add(blk, 32)); got != 24 {
		t.Fatalf("shim tp_basicsize = %d, want 24", got)
	}
	arenaBlk := val.ArenaShadowType(cls)
	populateShadowTypeCallbacks(cls)

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()
	*(*int64)(unsafe.Add(blk, 32)) = 32
	*(*int64)(unsafe.Add(arenaBlk, 32)) = 32
	initShimTypeBlock(cls, blk)
	if got := *(*int64)(unsafe.Add(blk, 32)); got != 24 {
		t.Fatalf("refreshed shim tp_basicsize = %d, want 24", got)
	}
	if got := *(*int64)(unsafe.Add(arenaBlk, 32)); got != 24 {
		t.Fatalf("refreshed arena tp_basicsize = %d, want 24", got)
	}

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena counts changed: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
