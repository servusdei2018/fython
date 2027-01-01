package val

import (
	"testing"
)

func TestStrModDictMissingAndStrSubclassZeroLeak(t *testing.T) {
	arena := GetDefaultArena()
	_ = ArenaBorrowStub(NoneVal())
	h0, c0, r0 := arena.LiveCounts()

	ctx := &ExecContext{}

	missingDictType := MustNewType("MissingDict", []*PyType{DictType}, nil)
	missingFn := NewBuiltinFuncVal("MissingDict.__missing__", func(_ *ExecContext, _ Value, args []Value, _ []Value) Value {
		if len(args) != 2 {
			t.Fatalf("unexpected __missing__ args: %d", len(args))
		}
		return NewStringVal("missing:" + args[1].AsString())
	})
	missingDictType.Dict.Set(DunderMissing, missingFn)
	missingDictType.InvalidateVersion()

	d := NewDictVal(2)
	d.AsDict().Set(InternString("bar"), NewStringVal("ok"))
	d.ptr.Type = missingDictType

	got := ModCtx(ctx, NewStringVal("%(foo)s-%(bar)s"), d)
	if ctx.HasException() {
		t.Fatalf("unexpected exception in dict subclass %% formatting: %s", PyStr(ctx, ctx.ActiveException))
	}
	if !got.IsAnyString() || got.AsString() != "missing:foo-ok" {
		t.Fatalf("got %q, want %q", got.AsString(), "missing:foo-ok")
	}

	subStrType := MustNewType("SubStr", []*PyType{StrType}, nil)
	subStrType.Dict.Set(InternString("__str__"), NewBuiltinFuncVal("SubStr.__str__", func(_ *ExecContext, _ Value, _ []Value, _ []Value) Value {
		return NewStringVal("hello")
	}))
	subStrType.InvalidateVersion()
	subInst := NewInstanceVal(subStrType.RootShape)
	subInst.HeaderPtr().Type = subStrType

	gotSub := ModCtx(ctx, NewStringVal("%s"), subInst)
	if ctx.HasException() {
		t.Fatalf("unexpected exception in str subclass %% formatting: %s", PyStr(ctx, ctx.ActiveException))
	}
	if !gotSub.IsAnyString() || gotSub.AsString() != "hello" {
		t.Fatalf("got %q, want %q", gotSub.AsString(), "hello")
	}

	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
