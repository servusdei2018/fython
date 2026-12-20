package val

import "testing"

func TestTypeCallNewSubclassInit(t *testing.T) {
	base := MustNewType("BaseNew", []*PyType{ObjectType}, nil)
	sub := MustNewType("SubNew", []*PyType{base}, nil)

	called := ""
	base.Dict.Set(DunderNew, NewStaticMethodVal(NewBuiltinFuncVal("BaseNew.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		return NewInstanceOfType(sub)
	})))
	base.Dict.Set(DunderInit, NewBuiltinFuncVal("BaseNew.__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		called = "base"
		return NoneVal()
	}))
	sub.Dict.Set(DunderInit, NewBuiltinFuncVal("SubNew.__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		called = "sub"
		return NoneVal()
	}))
	base.SyncDunderSlots()
	sub.SyncDunderSlots()

	inst := TypeType.Slots.TpCall(nil, TypeVal(base), nil, nil)
	if inst.Type() != sub {
		t.Fatalf("expected instance type %s, got %s", sub.Name, inst.Type().Name)
	}
	if called != "sub" {
		t.Fatalf("expected subclass __init__ to run, got %q", called)
	}
}

func TestTypeCallNewNonInstanceSkipsInit(t *testing.T) {
	cls := MustNewType("NonInstNew", []*PyType{ObjectType}, nil)
	initCalled := false
	cls.Dict.Set(DunderNew, NewStaticMethodVal(NewBuiltinFuncVal("NonInstNew.__new__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		return Int64Val(123)
	})))
	cls.Dict.Set(DunderInit, NewBuiltinFuncVal("NonInstNew.__init__", func(ctx *ExecContext, callable Value, args []Value, kwnames []Value) Value {
		initCalled = true
		return NoneVal()
	}))
	cls.SyncDunderSlots()

	res := TypeType.Slots.TpCall(nil, TypeVal(cls), nil, nil)
	if !res.IsInt64() || res.AsInt64() != 123 {
		t.Fatalf("expected 123, got %v", res)
	}
	if initCalled {
		t.Fatalf("expected __init__ not to run for non-instance return from __new__")
	}
}
