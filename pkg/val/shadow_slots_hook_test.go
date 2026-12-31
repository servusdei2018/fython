package val

import "testing"

func TestShadowTypeSlotsHookRunsAfterRecursiveTypeMaterialization(t *testing.T) {
	origHook := ShadowTypeSlotsHook
	defer func() { ShadowTypeSlotsHook = origHook }()

	hooked := make(map[*PyType]int)
	ShadowTypeSlotsHook = func(tp *PyType) {
		hooked[tp]++
	}

	// Build a base -> sub hierarchy. Shadowing sub first recursively populates
	// base's shadow type block in typeMap without calling ShadowTypeSlotsHook.
	base := MustNewType("RecursiveShadowBase", []*PyType{ObjectType}, NewDictVal(4).AsDict())
	base.Slots.MpSubscript = func(ctx *ExecContext, a, b Value) Value { return NoneVal() }
	sub := MustNewType("RecursiveShadowSub", []*PyType{base}, NewDictVal(4).AsDict())

	if blk := ArenaShadowType(sub); blk == nil {
		t.Fatal("ArenaShadowType(sub) returned nil")
	}
	if hooked[base] != 0 {
		t.Fatalf("expected base not hooked yet after ArenaShadowType(sub), got %d", hooked[base])
	}

	// First instance of base crossing to C via ToStub must still trigger
	// ShadowTypeSlotsHook even though base is already in typeMap.
	inst := NewInstanceOfType(base)
	stub := ArenaToStub(inst)
	if stub == nil {
		t.Fatal("ArenaToStub(inst) returned nil")
	}
	defer GetDefaultArena().DeallocStub(stub)
	if hooked[base] != 1 {
		t.Fatalf("ToStub did not invoke ShadowTypeSlotsHook once for base: got %d", hooked[base])
	}

	// Subsequent instances must not re-invoke the hook.
	inst2 := NewInstanceOfType(base)
	stub2 := ArenaToStub(inst2)
	if stub2 == nil {
		t.Fatal("ArenaToStub(inst2) returned nil")
	}
	defer GetDefaultArena().DeallocStub(stub2)
	if hooked[base] != 1 {
		t.Fatalf("ShadowTypeSlotsHook invoked more than once for base: got %d", hooked[base])
	}
}
