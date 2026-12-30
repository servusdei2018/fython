package capi

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestTypeCheckDunderDescriptorBindingZeroLeak(t *testing.T) {
	_ = foundationOpenShim(t)
	ctx := &val.ExecContext{}
	release := AcquireGIL(ctx)
	defer release()
	ClearError()
	foundationWarmup()

	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	var seenClsName string
	icFn := val.NewBuiltinFuncVal("ic", func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 2 {
			t.Fatalf("classmethod __instancecheck__ got %d args, want 2", len(args))
		}
		if args[0].IsType() {
			seenClsName = args[0].AsType().Name
		}
		return val.BoolVal(args[1].IsInt64() && args[1].AsInt64() == 42)
	})
	scFn := val.NewBuiltinFuncVal("sc", func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 2 {
			t.Fatalf("classmethod __subclasscheck__ got %d args, want 2", len(args))
		}
		if args[0].IsType() {
			seenClsName = args[0].AsType().Name
		}
		return val.BoolVal(args[1].IsType() && args[1].AsType() == val.IntType)
	})

	meta, err := val.NewType("TestTagMeta", []*val.PyType{val.TypeType}, nil)
	if err != nil {
		t.Fatalf("NewType meta: %v", err)
	}
	meta.Dict.Set(val.InternString("__instancecheck__"), val.NewClassMethodVal(icFn))
	meta.Dict.Set(val.InternString("__subclasscheck__"), val.NewClassMethodVal(scFn))

	abc, err := val.NewType("TestTagABC", []*val.PyType{val.ObjectType}, nil)
	if err != nil {
		t.Fatalf("NewType abc: %v", err)
	}
	abc.Header.Type = meta

	abcStub := val.ArenaShadowType(abc)
	fortyTwoStub := val.ArenaToStub(val.Int64Val(42))
	sevenStub := val.ArenaToStub(val.Int64Val(7))
	intStub := val.ArenaShadowType(val.IntType)
	strStub := val.ArenaShadowType(val.StrType)

	if got := PyObject_IsInstance(fortyTwoStub, abcStub); got != 1 {
		t.Fatalf("PyObject_IsInstance(42, TestTagABC) = %d, want 1", got)
	}
	if seenClsName != "TestTagMeta" {
		t.Fatalf("classmethod __instancecheck__ cls = %q, want %q", seenClsName, "TestTagMeta")
	}
	if got := PyObject_IsInstance(sevenStub, abcStub); got != 0 {
		t.Fatalf("PyObject_IsInstance(7, TestTagABC) = %d, want 0", got)
	}
	seenClsName = ""
	if got := PyObject_IsSubclass(intStub, abcStub); got != 1 {
		t.Fatalf("PyObject_IsSubclass(int, TestTagABC) = %d, want 1", got)
	}
	if seenClsName != "TestTagMeta" {
		t.Fatalf("classmethod __subclasscheck__ cls = %q, want %q", seenClsName, "TestTagMeta")
	}
	if got := PyObject_IsSubclass(strStub, abcStub); got != 0 {
		t.Fatalf("PyObject_IsSubclass(str, TestTagABC) = %d, want 0", got)
	}

	_Py_DecRef(fortyTwoStub)
	_Py_DecRef(sevenStub)
	ClearError()

	if h, c, r := arena.LiveCounts(); h != h0 || c != c0 || r != r0 {
		t.Fatalf("arena.LiveCounts() leaked: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h, c, r)
	}
}
