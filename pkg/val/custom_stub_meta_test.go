package val

import (
	"testing"
	"unsafe"
)

// TestCustomStubMetadataConsolidatedZeroLeak verifies that custom stub
// metadata (allocation size, handle index, and compact-stub kind) is stored in
// a single consolidated map entry per stub, that every compact stub kind and
// metadata update path works through that entry, and that all cleanup paths
// remove the entry without leaking handles, custom entries, or reverse refs.
func TestCustomStubMetadataConsolidatedZeroLeak(t *testing.T) {
	arena := NewShadowArena()
	// Initialize the five immortal singleton stubs before taking the baseline.
	_ = arena.ToStub(NoneVal())
	h0, c0, r0 := arena.LiveCounts()
	if c0 != 0 {
		t.Fatalf("new arena custom count = %d, want zero", c0)
	}

	type stubCase struct {
		name string
		val  Value
		kind uint8
	}
	cases := []stubCase{
		{"unicode", NewStringVal("hello"), customKindUnicode},
		{"bytes", NewBytesVal([]byte("abc")), customKindBytes},
		{"bytearray", NewByteArrayVal([]byte("xyz")), customKindByteArray},
		{"float", Float64Val(1.5), customKindFloat},
		{"long", Int64Val(123456789), customKindLong},
		{"dict", NewDictVal(4), customKindDict},
		{"memoryview", NewMemoryViewVal(NewBytesVal([]byte("mv"))), customKindMemoryView},
		{"tuple", NewTupleVal(), customKindTuple},
		{"list", NewListVal(), customKindList},
	}

	for _, tc := range cases {
		before := len(arena.customStubs)
		stub := arena.ToStub(tc.val)
		if stub == nil {
			t.Fatalf("%s: ToStub returned nil", tc.name)
		}
		if got := len(arena.customStubs); got != before+1 {
			t.Fatalf("%s: customStubs entries = %d, want %d (one consolidated entry per stub)", tc.name, got, before+1)
		}
		info, ok := arena.customStubs[uintptr(stub)]
		if !ok {
			t.Fatalf("%s: missing consolidated metadata entry", tc.name)
		}
		if info.kind != tc.kind {
			t.Fatalf("%s: kind = %d, want %d", tc.name, info.kind, tc.kind)
		}
		if info.size <= 0 {
			t.Fatalf("%s: size = %d, want > 0", tc.name, info.size)
		}
		if info.handle >= uint64(len(arena.handleTable)) {
			t.Fatalf("%s: handle = %d out of range %d", tc.name, info.handle, len(arena.handleTable))
		}
		if got := arena.FromStub(stub); got.Kind() != tc.val.Kind() {
			t.Fatalf("%s: FromStub kind = %v, want %v", tc.name, got.Kind(), tc.val.Kind())
		}
		// Metadata must survive FromStub.
		if got := arena.customStubs[uintptr(stub)]; got != info {
			t.Fatalf("%s: metadata changed across FromStub: %+v -> %+v", tc.name, info, got)
		}
		// Cleanup through DeallocStub must remove the consolidated entry.
		*(*int64)(stub) = 0
		arena.DeallocStub(stub)
		if _, ok := arena.customStubs[uintptr(stub)]; ok {
			t.Fatalf("%s: metadata entry survived DeallocStub", tc.name)
		}
		if h, c, r := arena.LiveCounts(); h != h0 || c != c0 || r != r0 {
			t.Fatalf("%s: counts after dealloc = (%d,%d,%d), want (%d,%d,%d)", tc.name, h, c, r, h0, c0, r0)
		}
	}

	// Bytes resize: shrinking keeps the same consolidated entry; growing
	// allocates a new stub with its own consolidated entry.
	bv := NewBytesVal([]byte("abcdef"))
	bs := arena.ToStub(bv)
	binfo := arena.customStubs[uintptr(bs)]
	shrunk, ok := arena.ResizeBytesStub(bs, 3)
	if !ok || shrunk != bs {
		t.Fatalf("ResizeBytesStub shrink = (%p, %v), want (%p, true)", shrunk, ok, bs)
	}
	if got := arena.customStubs[uintptr(bs)]; got != binfo {
		t.Fatalf("shrink changed metadata: %+v -> %+v", binfo, got)
	}
	grown, ok := arena.ResizeBytesStub(bs, 16)
	if !ok || grown == bs {
		t.Fatalf("ResizeBytesStub grow = (%p, %v), want new stub", grown, ok)
	}
	ginfo, ok := arena.customStubs[uintptr(grown)]
	if !ok || ginfo.kind != customKindBytes || ginfo.size <= binfo.size {
		t.Fatalf("grown metadata = (%+v, %v), want kind=bytes size>%d", ginfo, ok, binfo.size)
	}
	*(*int64)(bs) = 0
	arena.DeallocStub(bs)
	*(*int64)(grown) = 0
	arena.DeallocStub(grown)
	if h, c, r := arena.LiveCounts(); h != h0 || c != c0 || r != r0 {
		t.Fatalf("counts after bytes resize cleanup = (%d,%d,%d), want (%d,%d,%d)", h, c, r, h0, c0, r0)
	}

	// Dict length sync reads the consolidated handle/kind entry.
	dv := NewDictVal(4)
	ds := arena.ToStub(dv)
	if got := *(*int64)(unsafe.Add(ds, 16)); got != 0 {
		t.Fatalf("dict ma_used = %d, want 0", got)
	}
	dv.AsDict().Set(NewStringVal("k"), Int64Val(1))
	arena.SyncDictLen(ds)
	if got := *(*int64)(unsafe.Add(ds, 16)); got != 1 {
		t.Fatalf("dict ma_used after sync = %d, want 1", got)
	}
	if info := arena.customStubs[uintptr(ds)]; info.kind != customKindDict {
		t.Fatalf("dict metadata kind = %d, want %d", info.kind, customKindDict)
	}
	*(*int64)(ds) = 0
	arena.DeallocStub(ds)

	// Bytearray sync keeps the consolidated entry intact.
	bav := NewByteArrayVal([]byte("abc"))
	bas := arena.ToStub(bav)
	arena.mu.Lock()
	arena.syncByteArrayStubLocked(bas, bav.AsByteArray())
	arena.mu.Unlock()
	if info := arena.customStubs[uintptr(bas)]; info.kind != customKindByteArray {
		t.Fatalf("bytearray metadata kind = %d, want %d", info.kind, customKindByteArray)
	}
	*(*int64)(bas) = 0
	arena.DeallocStub(bas)

	// List mirror readiness is cleaned together with the consolidated entry.
	lv := NewListVal()
	ls := arena.ToStub(lv)
	arena.fillListTupleMirror(lv, nil)
	if len(arena.listMirrorReady) != 1 {
		t.Fatalf("listMirrorReady entries = %d, want 1", len(arena.listMirrorReady))
	}
	*(*int64)(ls) = 0
	arena.DeallocStub(ls)
	if len(arena.listMirrorReady) != 0 {
		t.Fatalf("listMirrorReady entries after dealloc = %d, want 0", len(arena.listMirrorReady))
	}

	// AllocUnicodeBuffer registers a consolidated unicode entry.
	ub := arena.AllocUnicodeBuffer(3, 0x7f)
	uinfo, ok := arena.customStubs[uintptr(ub)]
	if !ok || uinfo.kind != customKindUnicode || uinfo.size <= 0 {
		t.Fatalf("AllocUnicodeBuffer metadata = (%+v, %v)", uinfo, ok)
	}
	if got := arena.FromStub(ub); !got.IsAnyString() {
		t.Fatalf("FromStub(AllocUnicodeBuffer) kind = %v, want string", got.Kind())
	}
	*(*int64)(ub) = 0
	arena.DeallocStub(ub)

	// External stubs use the same consolidated entry with kind None and size 0.
	arena.mu.Lock()
	blk := arena.allocCustomBytesLocked(64)
	arena.mu.Unlock()
	*(*int64)(blk) = 1
	ev := arena.RegisterExternalStub(blk, ObjectType)
	if ev.Kind() != KindNative {
		t.Fatalf("RegisterExternalStub returned kind %v, want KindNative", ev.Kind())
	}
	einfo, ok := arena.customStubs[uintptr(blk)]
	if !ok || einfo.kind != customKindNone || einfo.size != 0 || einfo.handle >= uint64(len(arena.handleTable)) {
		t.Fatalf("external stub metadata = (%+v, %v)", einfo, ok)
	}
	if got := arena.RegisterExternalStub(blk, ObjectType); got.Kind() != ev.Kind() {
		t.Fatalf("re-registered external stub kind = %v, want %v", got.Kind(), ev.Kind())
	}
	if got := arena.FromStub(blk); got.Kind() != ev.Kind() {
		t.Fatalf("FromStub(external) kind = %v, want %v", got.Kind(), ev.Kind())
	}
	*(*int64)(blk) = 0
	arena.DeallocStub(blk)
	if _, ok := arena.customStubs[uintptr(blk)]; ok {
		t.Fatal("external stub metadata survived DeallocStub")
	}

	// ForgetStubForValue removes the consolidated entry and frees the handle.
	fv := NewDictVal(4)
	fs := arena.ToStub(fv)
	arena.ForgetStubForValue(fv)
	if _, ok := arena.customStubs[uintptr(fs)]; ok {
		t.Fatal("metadata entry survived ForgetStubForValue")
	}

	if h, c, r := arena.LiveCounts(); h != h0 || c != c0 || r != r0 {
		t.Fatalf("final arena counts = (%d,%d,%d), want (%d,%d,%d)", h, c, r, h0, c0, r0)
	}
	if len(arena.customStubs) != 0 || len(arena.reverse) != r0 || len(arena.listMirrorReady) != 0 {
		t.Fatalf("final side maps not clean: customStubs=%d reverse=%d listMirrorReady=%d",
			len(arena.customStubs), len(arena.reverse), len(arena.listMirrorReady))
	}
}
