//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/val"
)

func TestProxyCallableZeroLeak(t *testing.T) {
	_ = val.ArenaBorrowStub(val.NoneVal())
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	v := NewVM()

	// Non-callable Go dict proxy.
	v.RegisterGoValue("go_dict", val.NewDictVal(2), "testmod", "go_dict")

	// Callable Go builtin function proxy.
	step := 0
	fn := val.NewBuiltinFuncVal("go_counter", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		step++
		return val.Int64Val(int64(step))
	})
	v.RegisterGoValue("go_fn", fn, "testmod", "go_fn")

	// Custom Go type without __call__.
	plainType, err := val.NewType("PlainCallableProxy", []*val.PyType{val.ObjectType}, val.NewDictVal(2).AsDict())
	if err != nil {
		v.Close()
		t.Fatalf("NewType PlainCallableProxy: %v", err)
	}
	v.RegisterGoValue("plain_proxy", val.NewInstanceOfType(plainType), "testmod", "plain_proxy")

	// Custom Go type with __call__.
	callType, err := val.NewType("CallableProxy", []*val.PyType{val.ObjectType}, val.NewDictVal(2).AsDict())
	if err != nil {
		v.Close()
		t.Fatalf("NewType CallableProxy: %v", err)
	}
	proxyStep := 0
	callType.Dict.Set(val.InternString("__call__"), val.NewBuiltinFuncVal("__call__", func(_ *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		proxyStep++
		return val.Int64Val(int64(proxyStep))
	}))
	v.RegisterGoValue("call_proxy", val.NewInstanceOfType(callType), "testmod", "call_proxy")
	v.RegisterGoValue("call_type", val.TypeVal(callType), "testmod", "call_type")

	execPy(t, v, `
assert callable(go_fn) is True
assert callable(call_proxy) is True
assert callable(call_type) is True
assert callable(go_dict) is False
assert callable(plain_proxy) is False

assert list(iter(go_fn, 3)) == [1, 2]
assert list(iter(call_proxy, 3)) == [1, 2]

for non_callable in (go_dict, plain_proxy):
    raised = False
    try:
        iter(non_callable, 0)
    except TypeError:
        raised = True
    assert raised
`)

	v.Close()
	if lo := v.LiveObjects(); lo != 0 {
		t.Fatalf("LiveObjects() = %d, want 0", lo)
	}
	if lh := v.LiveGoHandles(); lh != 0 {
		t.Fatalf("LiveGoHandles() = %d, want 0", lh)
	}
	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		t.Fatalf("arena leak after Close: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}
}
