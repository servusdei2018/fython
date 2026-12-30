//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestProxyBuiltinAbsZeroLeak(t *testing.T) {
	v := NewVM()

	// Go proxy without __abs__ raises TypeError.
	plainType, err := val.NewType("PlainProxy", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType PlainProxy: %v", err)
	}
	v.RegisterGoValue("plain_proxy", val.NewInstanceOfType(plainType), "testmod", "plain_proxy")

	// Go proxy with __abs__.
	absType, err := val.NewType("AbsProxy", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType AbsProxy: %v", err)
	}
	absType.Dict.Set(val.InternString("__abs__"), val.NewBuiltinFuncVal("__abs__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.Float64Val(42.5)
	}))
	v.RegisterGoValue("abs_proxy", val.NewInstanceOfType(absType), "testmod", "abs_proxy")

	// Go proxy whose __abs__ property raises a non-AttributeError on lookup.
	errType, err := val.NewType("ErrProxy", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType ErrProxy: %v", err)
	}
	errGetter := val.NewBuiltinFuncVal("err_abs_get", func(ctx *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		ctx.Raise(val.NewException(val.RuntimeErrorType, "abs getattr boom"))
		return val.NoneVal()
	})
	errType.Dict.Set(val.InternString("__abs__"), val.NewPropertyVal(errGetter, val.NoneVal(), val.NoneVal()))
	v.RegisterGoValue("err_proxy", val.NewInstanceOfType(errType), "testmod", "err_proxy")

	execPy(t, v, `
import decimal
import operator

d = decimal.Decimal("-3.5")
assert abs(d) == decimal.Decimal("3.5")
assert abs(d) == operator.abs(d)
assert abs(abs_proxy) == 42.5

got_plain_err = False
try:
    abs(plain_proxy)
except TypeError:
    got_plain_err = True
assert got_plain_err

got_runtime_err = False
try:
    abs(err_proxy)
except RuntimeError:
    got_runtime_err = True
assert got_runtime_err

class SubAbs:
    def __abs__(self):
        return 99

assert abs(SubAbs()) == 99

class ProxySubOverride(type(abs_proxy)):
    def __abs__(self):
        return 123

assert abs(ProxySubOverride()) == 123
`)

	v.Close()
	if lo := v.LiveObjects(); lo != 0 {
		t.Fatalf("LiveObjects() = %d, want 0", lo)
	}
	if lh := v.LiveGoHandles(); lh != 0 {
		t.Fatalf("LiveGoHandles() = %d, want 0", lh)
	}
}
