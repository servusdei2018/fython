package capi

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestPyComplexImagAsDoubleRealFallbackZeroLeak(t *testing.T) {
	ctx := &val.ExecContext{}
	prev, outer := enterGIL(ctx)
	defer leaveGIL(prev, outer)

	arena := val.GetDefaultArena()
	// Pre-warm singletons and shadow types before measuring LiveCounts.
	_ = val.ArenaBorrowStub(val.NoneVal())
	PyErr_Clear()
	h0, c0, r0 := arena.LiveCounts()

	// 1. Built-in complex still returns its imaginary part.
	cStub := PyComplex_FromDoubles(3.5, -2.25)
	var out float64
	PyComplex_ImagAsDoublePtr(cStub, unsafe.Pointer(&out))
	_Py_DecRef(cStub)
	if out != -2.25 || HasError() {
		t.Fatalf("PyComplex_ImagAsDoublePtr(complex) = %g (err=%v), want -2.25 with no error", out, HasError())
	}

	// 2. Object whose type defines __float__ yields imag 0.0 with no error.
	floatType := val.MustNewType("FloatLikeObj", []*val.PyType{val.ObjectType}, nil)
	floatType.Dict.Set(val.InternString("__float__"), val.NewBuiltinFuncVal("__float__", func(c *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Float64Val(4.5)
	}))
	floatInst := val.NewInstanceOfType(floatType)
	floatStub := val.ArenaToStub(floatInst)
	out = -1.0
	PyComplex_ImagAsDoublePtr(floatStub, unsafe.Pointer(&out))
	_Py_DecRef(floatStub)
	if out != 0.0 || HasError() {
		t.Fatalf("PyComplex_ImagAsDoublePtr(__float__) = %g (err=%v), want 0.0 with no error", out, HasError())
	}

	// 3. Object whose type defines __index__ yields imag 0.0 with no error.
	idxType := val.MustNewType("IndexLikeObj", []*val.PyType{val.ObjectType}, nil)
	idxType.Dict.Set(val.InternString("__index__"), val.NewBuiltinFuncVal("__index__", func(c *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Int64Val(7)
	}))
	idxInst := val.NewInstanceOfType(idxType)
	idxStub := val.ArenaToStub(idxInst)
	out = -1.0
	PyComplex_ImagAsDoublePtr(idxStub, unsafe.Pointer(&out))
	_Py_DecRef(idxStub)
	if out != 0.0 || HasError() {
		t.Fatalf("PyComplex_ImagAsDoublePtr(__index__) = %g (err=%v), want 0.0 with no error", out, HasError())
	}

	// 4. str raises TypeError.
	strStub := val.ArenaToStub(val.NewStringVal("abc"))
	out = 123.0
	PyComplex_ImagAsDoublePtr(strStub, unsafe.Pointer(&out))
	_Py_DecRef(strStub)
	if !HasError() {
		t.Fatalf("PyComplex_ImagAsDoublePtr(str) set no error, want TypeError")
	}
	if exc := ErrOccurred(); !exc.IsInstance() || exc.Type() != val.TypeErrorType {
		t.Fatalf("PyComplex_ImagAsDoublePtr(str) error type = %v, want TypeError", exc.Type())
	}
	PyErr_Clear()

	// 5. None raises TypeError.
	noneStub := val.ArenaToStub(val.NoneVal())
	out = 123.0
	PyComplex_ImagAsDoublePtr(noneStub, unsafe.Pointer(&out))
	_Py_DecRef(noneStub)
	if !HasError() {
		t.Fatalf("PyComplex_ImagAsDoublePtr(None) set no error, want TypeError")
	}
	if exc := ErrOccurred(); !exc.IsInstance() || exc.Type() != val.TypeErrorType {
		t.Fatalf("PyComplex_ImagAsDoublePtr(None) error type = %v, want TypeError", exc.Type())
	}
	PyErr_Clear()

	h1, c1, r1 := arena.LiveCounts()
	if h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
