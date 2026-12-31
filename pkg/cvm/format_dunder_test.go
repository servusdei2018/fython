//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestFormatDunderZeroLeak(t *testing.T) {
	v := NewVM()

	fmtType, err := val.NewType("FmtProxy", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType FmtProxy: %v", err)
	}
	fmtType.Dict.Set(val.InternString("__format__"), val.NewBuiltinFuncVal("__format__", func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		spec := ""
		if len(args) >= 2 {
			spec = args[1].AsString()
		}
		return val.NewStringVal("PROXY:" + spec)
	}))
	v.RegisterGoValue("fmt_proxy", val.NewInstanceOfType(fmtType), "testmod", "fmt_proxy")
	v.RegisterGoValue("fmt_proxy_type", val.TypeVal(fmtType), "testmod", "fmt_proxy_type")

	badType, err := val.NewType("BadFmtProxy", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType BadFmtProxy: %v", err)
	}
	badType.Dict.Set(val.InternString("__format__"), val.NewBuiltinFuncVal("__format__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.Int64Val(123)
	}))
	v.RegisterGoValue("bad_fmt_proxy", val.NewInstanceOfType(badType), "testmod", "bad_fmt_proxy")

	execPy(t, v, `
class HasFormat:
    def __init__(self, v):
        self.v = v

    def __format__(self, spec):
        return f"CUSTOM({self.v},{spec})"

x = HasFormat(3.14159)
assert f"{x:.4f}" == "CUSTOM(3.14159,.4f)"
assert format(x, ".4f") == "CUSTOM(3.14159,.4f)"
assert x.__format__(".4f") == "CUSTOM(3.14159,.4f)"
assert f"{x}" == "CUSTOM(3.14159,)"
assert f"{HasFormat(42):05d}" == "CUSTOM(42,05d)"

class StrSub(str):
    pass

class ReturnsStrSub:
    def __format__(self, spec):
        return StrSub("SUB:" + spec)

assert f"{ReturnsStrSub():x}" == "SUB:x"

class BadFormat:
    def __format__(self, spec):
        return 42

got_bad_err = False
try:
    f"{BadFormat():.2f}"
except TypeError as exc:
    got_bad_err = "__format__ must return str, not int" in str(exc)
assert got_bad_err

got_bad_empty = False
try:
    f"{BadFormat()}"
except TypeError as exc:
    got_bad_empty = "__format__ must return str, not int" in str(exc)
assert got_bad_empty

class PlainObj:
    def __str__(self):
        return "plain"

assert f"{PlainObj()}" == "plain"
assert format(PlainObj(), "") == "plain"

assert f"{fmt_proxy:.2f}" == "PROXY:.2f"
assert f"{fmt_proxy}" == "PROXY:"
assert format(fmt_proxy, "05d") == "PROXY:05d"
assert f"{fmt_proxy_type}" == str(fmt_proxy_type)

got_bad_proxy_err = False
try:
    f"{bad_fmt_proxy:.2f}"
except TypeError as exc:
    got_bad_proxy_err = "__format__ must return str, not int" in str(exc)
assert got_bad_proxy_err

class SubOfFmtProxy(type(fmt_proxy)):
    def __format__(self, spec):
        return "SUBPROXY:" + spec

assert f"{SubOfFmtProxy():.3f}" == "SUBPROXY:.3f"
`)

	v.Close()
	if lo := v.LiveObjects(); lo != 0 {
		t.Fatalf("LiveObjects() = %d, want 0", lo)
	}
	if lh := v.LiveGoHandles(); lh != 0 {
		t.Fatalf("LiveGoHandles() = %d, want 0", lh)
	}
}
