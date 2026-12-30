package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestTypeReadyBasesPrecedenceZeroLeak verifies that PyType_Ready reads
// tp_bases (@336) before tp_base (@256), preserving multiple bases and
// subclass/instance checks, while still falling back to tp_base when tp_bases
// is nil.
func TestTypeReadyBasesPrecedenceZeroLeak(t *testing.T) {
	arena := val.GetDefaultArena()
	_ = val.ArenaBorrowStub(val.NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	baseA, err := val.NewType("ReadyBaseA", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType ReadyBaseA: %v", err)
	}
	baseB, err := val.NewType("ReadyBaseB", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType ReadyBaseB: %v", err)
	}
	fallbackBase, err := val.NewType("ReadyFallbackBase", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType ReadyFallbackBase: %v", err)
	}

	// Build a PyTypeObject-sized buffer (tp_base @256, tp_bases @336).
	var rawMulti [512]byte
	nameMulti := []byte("sample.MultiReady\x00")
	*(*uintptr)(unsafe.Add(unsafe.Pointer(&rawMulti[0]), 24)) = uintptr(unsafe.Pointer(&nameMulti[0]))
	*(*int64)(unsafe.Add(unsafe.Pointer(&rawMulti[0]), 32)) = 16

	basesTuple := val.NewTupleVal(val.TypeVal(baseA), val.TypeVal(baseB))
	basesStub := val.ArenaToStub(basesTuple)
	fallbackStub := val.ArenaToStub(val.TypeVal(fallbackBase))

	*(*unsafe.Pointer)(unsafe.Add(unsafe.Pointer(&rawMulti[0]), 256)) = fallbackStub
	*(*unsafe.Pointer)(unsafe.Add(unsafe.Pointer(&rawMulti[0]), 336)) = basesStub

	if rc := PyType_Ready(unsafe.Pointer(&rawMulti[0])); rc != 0 {
		Py_DecRef(basesStub)
		Py_DecRef(fallbackStub)
		t.Fatalf("PyType_Ready(multi) returned %d", rc)
	}
	multiType := val.ArenaTypeFromShadow(unsafe.Pointer(&rawMulti[0]))
	if multiType == nil {
		Py_DecRef(basesStub)
		Py_DecRef(fallbackStub)
		t.Fatal("ArenaTypeFromShadow(multi) returned nil")
	}
	if len(multiType.Bases) != 2 || multiType.Bases[0] != baseA || multiType.Bases[1] != baseB {
		t.Fatalf("multiType.Bases = %v, want [%v %v]", multiType.Bases, baseA, baseB)
	}
	if !val.IsSubclass(multiType, baseA) || !val.IsSubclass(multiType, baseB) {
		t.Fatalf("expected multiType to be subclass of both baseA and baseB")
	}
	if val.IsSubclass(multiType, fallbackBase) {
		t.Fatalf("tp_base should not override non-empty tp_bases")
	}
	inst := val.NewInstanceOfType(multiType)
	if !val.IsInstance(inst, baseA) || !val.IsInstance(inst, baseB) {
		t.Fatalf("expected instance to match both tp_bases entries")
	}

	// Verify fallback to tp_base when tp_bases is nil.
	var rawSingle [512]byte
	nameSingle := []byte("sample.SingleReady\x00")
	*(*uintptr)(unsafe.Add(unsafe.Pointer(&rawSingle[0]), 24)) = uintptr(unsafe.Pointer(&nameSingle[0]))
	*(*int64)(unsafe.Add(unsafe.Pointer(&rawSingle[0]), 32)) = 16
	*(*unsafe.Pointer)(unsafe.Add(unsafe.Pointer(&rawSingle[0]), 256)) = fallbackStub

	if rc := PyType_Ready(unsafe.Pointer(&rawSingle[0])); rc != 0 {
		Py_DecRef(basesStub)
		Py_DecRef(fallbackStub)
		t.Fatalf("PyType_Ready(single) returned %d", rc)
	}
	singleType := val.ArenaTypeFromShadow(unsafe.Pointer(&rawSingle[0]))
	if singleType == nil {
		Py_DecRef(basesStub)
		Py_DecRef(fallbackStub)
		t.Fatal("ArenaTypeFromShadow(single) returned nil")
	}
	if len(singleType.Bases) != 1 || singleType.Bases[0] != fallbackBase {
		t.Fatalf("singleType.Bases = %v, want [%v]", singleType.Bases, fallbackBase)
	}
	if !val.IsSubclass(singleType, fallbackBase) {
		t.Fatalf("expected singleType to inherit from tp_base fallback")
	}

	// Verify idempotency: re-readying the already-registered static types
	// allocates zero additional arena entries.
	hMid, cMid, rMid := arena.LiveCounts()
	if rc := PyType_Ready(unsafe.Pointer(&rawMulti[0])); rc != 0 {
		Py_DecRef(basesStub)
		Py_DecRef(fallbackStub)
		t.Fatalf("second PyType_Ready(multi) returned %d", rc)
	}
	if rc := PyType_Ready(unsafe.Pointer(&rawSingle[0])); rc != 0 {
		Py_DecRef(basesStub)
		Py_DecRef(fallbackStub)
		t.Fatalf("second PyType_Ready(single) returned %d", rc)
	}
	if h1, c1, r1 := arena.LiveCounts(); h1 != hMid || c1 != cMid || r1 != rMid {
		Py_DecRef(basesStub)
		Py_DecRef(fallbackStub)
		t.Fatalf("arena leak on re-ready: got (%d,%d,%d), want (%d,%d,%d)", h1, c1, r1, hMid, cMid, rMid)
	}

	Py_DecRef(basesStub)
	Py_DecRef(fallbackStub)
	// Keep test-owned static type buffers referenced until assertions complete.
	_ = h0
	_ = c0
	_ = r0
}
