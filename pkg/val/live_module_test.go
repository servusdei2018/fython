package val

import "testing"

func TestLiveModuleGetAttrBeforeTypeDescriptorZeroLeak(t *testing.T) {
	arena := GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	mod := NewModuleVal("live_mod", "")
	mod.AsModule().LiveGetAttr = true
	mod.AsModule().Dict.Set(InternString("__getattr__"), NewBuiltinFuncVal("__getattr__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		if args[0].StringEquals("__str__") {
			return NewStringVal("live-str")
		}
		RaiseAttributeError(ctx, mod.Type(), args[0])
		return NoneVal()
	}))
	ctx := &ExecContext{}
	got := GetAttrCtx(ctx, mod, InternString("__str__"))
	if ctx.HasException() {
		t.Fatalf("live __getattr__ raised: %v", ctx.ActiveException)
	}
	if !got.IsAnyString() || got.AsString() != "live-str" {
		t.Fatalf("live __str__ = %v, want live-str", got)
	}
	// A missing live attribute must fall back to the module type descriptor.
	got = GetAttrCtx(ctx, mod, InternString("__repr__"))
	if ctx.HasException() {
		t.Fatalf("fallback __repr__ raised: %v", ctx.ActiveException)
	}
	if got.HeaderPtr() == nil || got.IsNone() {
		t.Fatalf("fallback __repr__ = %v, want module descriptor", got)
	}

	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
