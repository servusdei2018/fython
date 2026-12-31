package val

import "testing"

func TestSliceGetAttrFallsBackToObject(t *testing.T) {
	ctx := &ExecContext{}
	s1 := NewSliceVal(Int64Val(1), Int64Val(3), NoneVal())
	s2 := NewSliceVal(Int64Val(1), Int64Val(3), NoneVal())
	s3 := NewSliceVal(Int64Val(1), Int64Val(4), NoneVal())

	cls := sliceGetAttr(ctx, s1, InternString("__class__"))
	if ctx.HasException() {
		t.Fatalf("slice.__class__ raised unexpected exception: %v", ctx.ActiveException)
	}
	if !cls.IsType() || cls.AsType() != SliceType {
		t.Fatalf("slice.__class__ = %v, want %v", cls, TypeVal(SliceType))
	}

	eqMethod := sliceGetAttr(ctx, s1, InternString("__eq__"))
	if ctx.HasException() {
		t.Fatalf("slice.__eq__ lookup raised unexpected exception: %v", ctx.ActiveException)
	}
	eqSelf := ctx.Invoke1(eqMethod, s1)
	if ctx.HasException() {
		t.Fatalf("slice.__eq__(s1) raised unexpected exception: %v", ctx.ActiveException)
	}
	if !eqSelf.IsBool() || !eqSelf.AsBool() {
		t.Fatalf("slice(1, 3).__eq__(self) = %v, want True", eqSelf)
	}
	eqOther := ctx.Invoke1(eqMethod, s2)
	if ctx.HasException() {
		t.Fatalf("slice.__eq__(s2) raised unexpected exception: %v", ctx.ActiveException)
	}
	if eqOther.Kind() != KindNotImplemented && (!eqOther.IsBool() || !eqOther.AsBool()) {
		t.Fatalf("slice(1, 3).__eq__(slice(1, 3)) = %v, want True or NotImplemented", eqOther)
	}
	_ = s3

	if got := sliceGetAttr(ctx, s1, InternString("start")); got.Kind() != KindInt64 || got.AsInt64() != 1 {
		t.Fatalf("slice.start = %v, want 1", got)
	}
	if got := sliceGetAttr(ctx, s1, InternString("stop")); got.Kind() != KindInt64 || got.AsInt64() != 3 {
		t.Fatalf("slice.stop = %v, want 3", got)
	}
	if got := sliceGetAttr(ctx, s1, InternString("step")); !got.IsNone() {
		t.Fatalf("slice.step = %v, want None", got)
	}

	_ = sliceGetAttr(ctx, s1, InternString("nonexistent_attr"))
	if !ctx.HasException() {
		t.Fatal("expected AttributeError for nonexistent_attr")
	}
	exc := ctx.ActiveException
	ctx.ClearException()
	if exc.Type() != AttributeErrorType {
		t.Fatalf("exception type = %v, want AttributeError", exc.Type())
	}
}
