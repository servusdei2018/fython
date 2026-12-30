package val

import (
	"testing"
	"unsafe"
)

// testPayloadInstance mirrors a Go-struct-backed native payload type: the
// PyInstance header sits at offset 0 and payload fields follow it.
type testPayloadInstance struct {
	inst PyInstance
	tag  int64
}

var _ [0 - unsafe.Offsetof(testPayloadInstance{}.inst)]byte

func TestPayloadTypeSubclassLayoutInvariant(t *testing.T) {
	arena := NewShadowArena()
	if h, c, r := arena.LiveCounts(); h != 0 || c != 0 || r != 0 {
		t.Fatalf("new arena LiveCounts = (%d, %d, %d), want zero", h, c, r)
	}

	base := MustNewType("PayloadBase", []*PyType{ObjectType}, nil)
	base.Flags |= FlagForbidDynamicAttrs
	base.InstanceAlloc = func(cls *PyType) Value {
		p := &testPayloadInstance{}
		InitInstanceWithType(cls, &p.inst)
		return ObjectVal(&p.inst.Header)
	}
	// A C API may advertise a shadow basicsize on a Go payload type. That
	// must never turn the type or its subclasses into C-extension instances.
	base.Basicsize = 40
	base.RefreshInstanceFlags()
	if base.Flags&FlagHasCExtBase != 0 {
		t.Fatalf("payload base wrongly marked FlagHasCExtBase")
	}
	if got, ok := ExplicitTypeBasicsize(base); !ok || got != 40 {
		t.Fatalf("ExplicitTypeBasicsize(base) = (%d, %v), want (40, true)", got, ok)
	}
	if blk := arena.ShadowType(base); blk == nil || *(*int64)(unsafe.Add(blk, 32)) != 40 {
		t.Fatalf("payload base shadow tp_basicsize = %v, want 40", blk)
	}

	plain := MustNewType("PayloadPlain", []*PyType{base}, nil)
	if plain.InstanceAlloc == nil {
		t.Fatal("subclass did not inherit InstanceAlloc")
	}
	if plain.Flags&FlagHasCExtBase != 0 {
		t.Fatalf("payload subclass wrongly marked FlagHasCExtBase")
	}
	if plain.Flags&FlagForbidDynamicAttrs != 0 {
		t.Fatalf("plain subclass must allow dynamic attributes")
	}

	pv := NewInstanceOfType(plain)
	if !pv.IsInstance() {
		t.Fatalf("NewInstanceOfType returned kind %v, want KindInstance", pv.Kind())
	}
	p := (*testPayloadInstance)(unsafe.Pointer(pv.HeaderPtr()))
	if p.inst.Header.Type != plain {
		t.Fatalf("payload header type = %v, want %v", p.inst.Header.Type, plain)
	}
	p.inst.SetAttr(InternString("tag"), Int64Val(7))
	if got, ok := p.inst.GetAttr(InternString("tag")); !ok || !got.IsInt64() || got.AsInt64() != 7 {
		t.Fatalf("dynamic payload attr = (%v, %v), want 7", got, ok)
	}

	slotsDict := NewDictVal(4).AsDict()
	slotsDict.Set(DunderSlots, NewTupleVal(InternString("slot")))
	slotted, err := NewType("PayloadSlots", []*PyType{base}, slotsDict)
	if err != nil {
		t.Fatalf("NewType slotted subclass: %v", err)
	}
	if slotted.InstanceAlloc == nil {
		t.Fatal("slotted subclass did not inherit InstanceAlloc")
	}
	if slotted.Flags&FlagForbidDynamicAttrs == 0 {
		t.Fatal("slotted subclass of no-dict payload base must forbid dynamic attrs")
	}
	sv := NewInstanceOfType(slotted)
	if !sv.IsInstance() {
		t.Fatalf("slotted NewInstanceOfType returned kind %v, want KindInstance", sv.Kind())
	}
	sp := (*testPayloadInstance)(unsafe.Pointer(sv.HeaderPtr()))
	if len(sp.inst.Slots) != 1 {
		t.Fatalf("slotted subclass root slots = %d, want 1", len(sp.inst.Slots))
	}
	sp.inst.SetAttr(InternString("slot"), Int64Val(9))
	if got, ok := sp.inst.GetAttr(InternString("slot")); !ok || !got.IsInt64() || got.AsInt64() != 9 {
		t.Fatalf("slotted payload attr = (%v, %v), want 9", got, ok)
	}

	bv := NewInstanceOfType(base)
	if !bv.IsInstance() || bv.AsInstance().Header.Type != base {
		t.Fatalf("base payload instance type mismatch")
	}

	if h, c, r := arena.LiveCounts(); h != 0 || c != 0 || r != 0 {
		t.Fatalf("arena LiveCounts after layout checks = (%d, %d, %d), want zero", h, c, r)
	}
}
