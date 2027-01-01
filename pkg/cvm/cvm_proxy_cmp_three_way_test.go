//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestProxyCmpThreeWayZeroLeak(t *testing.T) {
	v := NewVM()

	// Go proxy scalar with __lt__ / __gt__ / __eq__ against int/float/self.
	numType, err := val.NewType("ProxyScalar", []*val.PyType{val.ObjectType}, val.NewDictVal(8).AsDict())
	if err != nil {
		t.Fatalf("NewType ProxyScalar: %v", err)
	}
	numValKey := val.InternString("_v")
	extractNum := func(x val.Value) (int64, bool) {
		if x.IsInt64() {
			return x.AsInt64(), true
		}
		if x.Kind() == val.KindInstance {
			if fv, ok := x.AsInstance().GetAttr(numValKey); ok && fv.IsInt64() {
				return fv.AsInt64(), true
			}
		}
		return 0, false
	}
	numType.SetAttr(val.InternString("__lt__"), val.NewBuiltinFuncVal("__lt__", func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 2 {
			return val.NotImplementedVal()
		}
		a, okA := extractNum(args[0])
		b, okB := extractNum(args[1])
		if !okA || !okB {
			return val.NotImplementedVal()
		}
		return val.BoolVal(a < b)
	}))
	numType.SetAttr(val.InternString("__gt__"), val.NewBuiltinFuncVal("__gt__", func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 2 {
			return val.NotImplementedVal()
		}
		a, okA := extractNum(args[0])
		b, okB := extractNum(args[1])
		if !okA || !okB {
			return val.NotImplementedVal()
		}
		return val.BoolVal(a > b)
	}))
	numType.SetAttr(val.InternString("__eq__"), val.NewBuiltinFuncVal("__eq__", func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 2 {
			return val.NotImplementedVal()
		}
		a, okA := extractNum(args[0])
		b, okB := extractNum(args[1])
		if !okA || !okB {
			return val.NotImplementedVal()
		}
		return val.BoolVal(a == b)
	}))

	makeScalar := func(n int64) val.Value {
		inst := val.NewInstanceOfType(numType)
		inst.AsInstance().SetAttr(numValKey, val.Int64Val(n))
		return inst
	}
	v.RegisterGoValue("p5", makeScalar(5), "testmod", "p5")
	v.RegisterGoValue("p2", makeScalar(2), "testmod", "p2")

	// Unorderable Go proxy (no __lt__/__gt__).
	plainType, err := val.NewType("PlainProxy", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType PlainProxy: %v", err)
	}
	v.RegisterGoValue("plain_proxy", val.NewInstanceOfType(plainType), "testmod", "plain_proxy")

	// Go proxy whose __lt__ raises ValueError.
	errType, err := val.NewType("ErrCmpProxy", []*val.PyType{val.ObjectType}, val.NewDictVal(4).AsDict())
	if err != nil {
		t.Fatalf("NewType ErrCmpProxy: %v", err)
	}
	errType.SetAttr(val.InternString("__lt__"), val.NewBuiltinFuncVal("__lt__", func(ctx *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		ctx.Raise(val.NewException(val.ValueErrorType, "cmp boom"))
		return val.NoneVal()
	}))
	v.RegisterGoValue("err_proxy", val.NewInstanceOfType(errType), "testmod", "err_proxy")
	v.RegisterGoValue("PlainProxyBase", val.TypeVal(plainType), "testmod", "PlainProxyBase")
	v.RegisterGoValue("go_callable", val.NewBuiltinFuncVal("go_callable", func(_ *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		return val.BoolVal(val.IsCallable(args[0]))
	}), "testmod", "go_callable")

	execPy(t, v, `
# max/min between SMI and Go proxy in both argument orders
assert max(1, p5) == p5
assert max(p5, 1) == p5
assert max(10, p5) == 10
assert max(p5, 10) == 10
assert min(1, p5) == 1
assert min(p5, 1) == 1
assert min(10, p5) == p5
assert min(p5, 10) == p5
assert max(p2, p5) == p5
assert min(p2, p5) == p2

# Iterable max/min
assert max([1, p5, 3]) == p5
assert min([3, p2, 10]) == p2

# sorted() and list.sort() via seq_val_cmp
s = sorted([10, p5, 1, p2])
assert s == [1, p2, p5, 10]
lst = [10, p5, 1, p2]
lst.sort()
assert lst == [1, p2, p5, 10]

# Tuple and list richcmp via seq_val_cmp
assert (1, p5) < (1, 10)
assert (1, 10) > (1, p5)
assert [1, p2] < [1, p5]
assert [1, p5] > [1, 3]

# Unorderable proxy raises TypeError in max() and sorted()
got_type_err = False
try:
    max(1, plain_proxy)
except TypeError:
    got_type_err = True
assert got_type_err

got_sort_err = False
try:
    sorted([1, plain_proxy])
except TypeError:
    got_sort_err = True
assert got_sort_err

# Exception in proxy __lt__ propagates cleanly
got_val_err = False
try:
    max(1, err_proxy)
except ValueError:
    got_val_err = True
assert got_val_err

# Mirrored Go-proxy subclasses must not report callable() unless __call__ is defined
class NonCallableSub(PlainProxyBase):
    pass

class CallableSub(PlainProxyBase):
    def __call__(self, x):
        return x + 1

nc = NonCallableSub()
cs = CallableSub()
assert not callable(nc)
assert not go_callable(nc)
assert callable(cs)
assert go_callable(cs)
assert cs(41) == 42
`)

	v.Close()
	if lo := v.LiveObjects(); lo != 0 {
		t.Fatalf("LiveObjects() = %d, want 0", lo)
	}
	if lh := v.LiveGoHandles(); lh != 0 {
		t.Fatalf("LiveGoHandles() = %d, want 0", lh)
	}
}
