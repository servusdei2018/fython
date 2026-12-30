//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestProxyInvertZeroLeak(t *testing.T) {
	v := NewVM()

	// Go proxy without __invert__ raises TypeError.
	plainType, err := val.NewType("PlainInvertProxy", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType PlainInvertProxy: %v", err)
	}
	v.RegisterGoValue("plain_proxy", val.NewInstanceOfType(plainType), "testmod", "plain_proxy")

	// Go proxy with __invert__.
	invType, err := val.NewType("InvertProxy", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType InvertProxy: %v", err)
	}
	invType.Dict.Set(val.InternString("__invert__"), val.NewBuiltinFuncVal("__invert__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.Int64Val(-42)
	}))
	v.RegisterGoValue("inv_proxy", val.NewInstanceOfType(invType), "testmod", "inv_proxy")

	// Go proxy whose __invert__ raises a non-AttributeError on lookup.
	errType, err := val.NewType("ErrInvertProxy", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType ErrInvertProxy: %v", err)
	}
	errGetter := val.NewBuiltinFuncVal("err_invert_get", func(ctx *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		ctx.Raise(val.NewException(val.RuntimeErrorType, "invert getattr boom"))
		return val.NoneVal()
	})
	errType.Dict.Set(val.InternString("__invert__"), val.NewPropertyVal(errGetter, val.NoneVal(), val.NoneVal()))
	v.RegisterGoValue("err_proxy", val.NewInstanceOfType(errType), "testmod", "err_proxy")

	execPy(t, v, `
assert ~inv_proxy == -42

got_plain_err = False
try:
    _ = ~plain_proxy
except TypeError:
    got_plain_err = True
assert got_plain_err

got_runtime_err = False
try:
    _ = ~err_proxy
except RuntimeError:
    got_runtime_err = True
assert got_runtime_err

class CustomInvert:
    def __invert__(self):
        return 77

assert ~CustomInvert() == 77

class ProxyInvertSub(type(inv_proxy)):
    def __invert__(self):
        return 99

assert ~ProxyInvertSub() == 99
`)

	v.Close()
	if lo := v.LiveObjects(); lo != 0 {
		t.Fatalf("LiveObjects() = %d, want 0", lo)
	}
	if lh := v.LiveGoHandles(); lh != 0 {
		t.Fatalf("LiveGoHandles() = %d, want 0", lh)
	}
}
