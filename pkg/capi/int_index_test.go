package capi

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestPyLongAsLongIndexAndIntSubclassZeroLeak(t *testing.T) {
	ctx := &val.ExecContext{}
	prev, outer := enterGIL(ctx)
	defer leaveGIL(prev, outer)

	// 1. Plain object implementing __index__() returns its int value.
	idxType := val.MustNewType("IdxObj", []*val.PyType{val.ObjectType}, nil)
	idxType.Dict.Set(val.InternString("__index__"), val.NewBuiltinFuncVal("__index__", func(c *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Int64Val(77)
	}))
	idxInst := val.NewInstanceOfType(idxType)
	idxStub := val.ArenaToStub(idxInst)
	got := PyLong_AsLong(idxStub)
	_Py_DecRef(idxStub)
	if got != 77 || HasError() {
		t.Fatalf("PyLong_AsLong(__index__) = %d (err=%v), want 77", got, HasError())
	}

	// 2. int subclass carrying _value_ (IntEnum-shaped).
	subType := val.MustNewType("FakeIntEnum", []*val.PyType{val.IntType}, nil)
	subInst := val.NewInstanceOfType(subType)
	subInst.AsInstance().SetAttr(val.InternString("_value_"), val.Int64Val(42))
	subStub := val.ArenaToStub(subInst)
	got = PyLong_AsLong(subStub)
	_Py_DecRef(subStub)
	if got != 42 || HasError() {
		t.Fatalf("PyLong_AsLong(IntSubclass) = %d (err=%v), want 42", got, HasError())
	}

	// 3. Non-int object without __index__ still raises TypeError.
	plainType := val.MustNewType("PlainObj", []*val.PyType{val.ObjectType}, nil)
	plainInst := val.NewInstanceOfType(plainType)
	plainInst.AsInstance().SetAttr(val.InternString("_value_"), val.Int64Val(99))
	plainStub := val.ArenaToStub(plainInst)
	got = PyLong_AsLong(plainStub)
	_Py_DecRef(plainStub)
	if got != -1 || !HasError() {
		t.Fatalf("PyLong_AsLong(PlainObj) = %d (err=%v), want -1 with TypeError", got, HasError())
	}
	PyErr_Clear()
}
