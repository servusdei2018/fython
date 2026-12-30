package val

import (
	"testing"
)

func TestFloatSubclassShapeNonNil(t *testing.T) {
	arena := GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	tp := MustNewType("FloatSubclassShapeSample", []*PyType{FloatType}, nil)
	stub := ArenaAllocFloatSubclassStub(tp, 3.25)
	if stub == nil {
		t.Fatal("ArenaAllocFloatSubclassStub returned nil")
	}
	defer func() {
		*(*int64)(stub) = 0
		arena.DeallocStub(stub)
		h1, c1, r1 := arena.LiveCounts()
		if h1 != h0 || c1 != c0 || r1 != r0 {
			t.Fatalf("arena leak: got (%d,%d,%d), want (%d,%d,%d)", h1, c1, r1, h0, c0, r0)
		}
	}()

	v := arena.FromStub(stub)
	if !v.IsInstance() {
		t.Fatalf("FromStub kind = %v, want instance", v.Kind())
	}
	inst := v.AsInstance()
	if inst.Shape == nil {
		t.Fatal("inst.Shape is nil, want non-nil DefaultRootShape()")
	}
	if inst.Shape != DefaultRootShape() {
		t.Fatalf("inst.Shape = %p, want DefaultRootShape() %p", inst.Shape, DefaultRootShape())
	}

	ctx := &ExecContext{}
	// GetAttr on a missing attribute should not panic (raises AttributeError or returns None).
	_ = GetAttrCtx(ctx, v, NewStringVal("no_such_attr"))
	if ctx.HasException() {
		if ctx.ActiveException.Type() != AttributeErrorType {
			t.Fatalf("unexpected exception: %v", ctx.ActiveException)
		}
		ctx.ClearException()
	}
}
