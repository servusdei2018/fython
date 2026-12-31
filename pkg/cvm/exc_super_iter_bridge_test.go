//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestRaisePreservesPendingExceptionAcrossStrTryExcept(t *testing.T) {
	v := NewVM()

	execPy(t, v, `
class StrWithHandler:
    def __str__(self):
        try:
            raise ValueError("inner")
        except ValueError:
            pass
        return "formatted"

def trigger(key):
    raise KeyError(key)

caught = False
got = "unset"
try:
    got = trigger(StrWithHandler())
except KeyError:
    caught = True

result_ok = caught and got == "unset"
`)

	res, ok := v.GetGlobal("result_ok")
	if !ok {
		v.Close()
		t.Fatal("missing global result_ok")
	}
	if b, _ := res.ToGo().(bool); !b {
		res.Release()
		v.Close()
		t.Fatal("expected KeyError to propagate without being cleared by __str__")
	}
	res.Release()

	v.Close()
	if lo, lh := v.LiveObjects(), v.LiveGoHandles(); lo != 0 || lh != 0 {
		t.Fatalf("leak after Close: LiveObjects=%d LiveGoHandles=%d", lo, lh)
	}
}

func TestSuperOnProxySubclassResolvesPythonMRO(t *testing.T) {
	v := NewVM()

	baseType := val.MustNewType("ProxyBase", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	baseType.Dict.Set(val.InternString("__new__"), val.NewBuiltinFuncVal("ProxyBase.__new__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			val.RaiseTypeError(ctx, "__new__ expects a type")
			return val.NoneVal()
		}
		return val.NewInstanceOfType(args[0].AsType())
	}))
	baseType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("ProxyBase.__init__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(kwnames) > 0 {
			val.RaiseTypeError(ctx, "got an unexpected keyword argument")
			return val.NoneVal()
		}
		if len(args) >= 2 {
			val.SetAttrCtx(ctx, args[0], val.InternString("_values"), args[1])
		}
		return val.NoneVal()
	}))

	if err := v.SetGlobal("ProxyBase", val.TypeVal(baseType)); err != nil {
		v.Close()
		t.Fatalf("SetGlobal failed: %v", err)
	}

	execPy(t, v, `
class Mixin:
    def view(self):
        return "mixin_view"

class Mid(Mixin, ProxyBase):
    def __init__(self, values, copy=False):
        self._copy = copy
        super().__init__(values)

class Sub(Mid):
    def __init__(self, values, copy=False):
        super().__init__(values, copy=copy)

    def view(self):
        return super().view()

obj = Sub(["a", "b"], copy=True)
view_zero = obj.view()
view_two = super(Sub, obj).view()
copy_flag = obj._copy
`)

	for _, tc := range []struct {
		name string
		want string
	}{
		{"view_zero", "mixin_view"},
		{"view_two", "mixin_view"},
	} {
		h, ok := v.GetGlobal(tc.name)
		if !ok {
			v.Close()
			t.Fatalf("missing global %s", tc.name)
		}
		got, _ := h.ToGo().(string)
		h.Release()
		if got != tc.want {
			v.Close()
			t.Fatalf("%s = %q, want %q", tc.name, got, tc.want)
		}
	}

	copyH, ok := v.GetGlobal("copy_flag")
	if !ok {
		v.Close()
		t.Fatal("missing global copy_flag")
	}
	if b, _ := copyH.ToGo().(bool); !b {
		copyH.Release()
		v.Close()
		t.Fatal("copy_flag = false, want true")
	}
	copyH.Release()

	execPy(t, v, `obj = None`)
	v.Close()
	if lo, lh := v.LiveObjects(), v.LiveGoHandles(); lo != 0 || lh != 0 {
		t.Fatalf("leak after Close: LiveObjects=%d LiveGoHandles=%d", lo, lh)
	}
}

func TestProxyIterPreservesGeneratorIterator(t *testing.T) {
	v := NewVM()

	baseType := val.MustNewType("IterBase", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	baseType.Dict.Set(val.InternString("__new__"), val.NewBuiltinFuncVal("IterBase.__new__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) < 1 || !args[0].IsType() {
			val.RaiseTypeError(ctx, "__new__ expects a type")
			return val.NoneVal()
		}
		return val.NewInstanceOfType(args[0].AsType())
	}))
	baseType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("IterBase.__init__", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) >= 2 {
			val.SetAttrCtx(ctx, args[0], val.InternString("_values"), args[1])
		}
		return val.NoneVal()
	}))

	if err := v.SetGlobal("IterBase", val.TypeVal(baseType)); err != nil {
		v.Close()
		t.Fatalf("SetGlobal failed: %v", err)
	}

	execPy(t, v, `
class GenSub(IterBase):
    def __init__(self, values):
        super().__init__(values)

    def __iter__(self):
        for item in self._values:
            yield item

obj = GenSub(["x", "y", "z"])
it = iter(obj)
first = next(it)
rest = list(it)
`)

	firstH, ok := v.GetGlobal("first")
	if !ok {
		v.Close()
		t.Fatal("missing global first")
	}
	if got, _ := firstH.ToGo().(string); got != "x" {
		firstH.Release()
		v.Close()
		t.Fatalf("first = %q, want %q", got, "x")
	}
	firstH.Release()

	restH, ok := v.GetGlobal("rest")
	if !ok {
		v.Close()
		t.Fatal("missing global rest")
	}
	restSlice, ok := restH.ToGo().([]any)
	restH.Release()
	if !ok || len(restSlice) != 2 || restSlice[0] != "y" || restSlice[1] != "z" {
		v.Close()
		t.Fatalf("rest = %#v, want [y z]", restSlice)
	}

	execPy(t, v, `it = None
obj = None`)
	v.Close()
	if lo, lh := v.LiveObjects(), v.LiveGoHandles(); lo != 0 || lh != 0 {
		t.Fatalf("leak after Close: LiveObjects=%d LiveGoHandles=%d", lo, lh)
	}
}
