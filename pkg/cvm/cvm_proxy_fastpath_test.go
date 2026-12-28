//go:build cvm && cgo

package cvm

import (
	"testing"
	"unsafe"

	"github.com/servusdei2018/fython/pkg/val"
)

// TestGoProxyFastPathScalarAndProxyArgsZeroLeak exercises the scalar/Go-proxy
// argument and result fast paths in cvmInvokeGoProxyOp, including the slow
// fallback for mutable containers and stale handles, and verifies teardown
// leaves no live CVM objects or Go handles behind.
func TestGoProxyFastPathScalarAndProxyArgsZeroLeak(t *testing.T) {
	v := NewVM()

	proxyObj := val.NewBuiltinFuncVal("proxy_obj", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 1 {
			return val.NoneVal()
		}
		return args[0]
	})
	v.RegisterGoValue("proxy_obj", proxyObj, "testmod", "proxy_obj")

	echo := val.NewBuiltinFuncVal("echo", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) >= 2 {
			return args[1]
		}
		return val.NoneVal()
	})
	v.RegisterGoValue("echo", echo, "testmod", "echo")

	listLen := val.NewBuiltinFuncVal("list_len", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 1 || !args[0].IsList() {
			return val.Int64Val(-1)
		}
		return val.Int64Val(int64(len(args[0].AsList().Items)))
	})
	v.RegisterGoValue("list_len", listLen, "testmod", "list_len")

	// A stale Go-proxy handle must fall back to the generic conversion path.
	staleVal := val.NewBuiltinFuncVal("stale", func(ctx *val.ExecContext, _ val.Value, _ []val.Value, _ []val.Value) val.Value {
		return val.NoneVal()
	})
	v.RegisterGoValue("stale_proxy", staleVal, "testmod", "stale")
	v.handleMu.Lock()
	staleEnt, ok := v.valueProxyCache[unsafe.Pointer(staleVal.HeaderPtr())]
	v.handleMu.Unlock()
	if !ok {
		v.Close()
		t.Fatal("stale proxy was not cached")
	}
	v.releaseGoHandle(staleEnt.hid)

	execPy(t, v, `
a = echo(1, proxy_obj)
b = echo(True, "hello")
c = echo(2.5, b"bytes")
d = echo(None, a)
e = echo("abc", proxy_obj)
f = echo([1, 2, 3], 4)
fl = list_len([1, 2, 3])
g = echo(1, stale_proxy)
same_stale = g is stale_proxy
c_ok = (c == b"bytes")
a_ok = (a is proxy_obj)
d_ok = (d is proxy_obj)
e_ok = (e is proxy_obj)
`)

	checkGlobal := func(name string, want any) {
		t.Helper()
		h, ok := v.GetGlobal(name)
		if !ok {
			t.Fatalf("missing global %s", name)
		}
		defer h.Release()
		if got := h.ToGo(); got != want {
			t.Fatalf("global %s = %#v (%T), want %#v (%T)", name, got, got, want, want)
		}
	}
	checkGlobal("b", "hello")
	checkGlobal("f", int64(4))
	checkGlobal("fl", int64(3))
	checkGlobal("same_stale", true)
	checkGlobal("c_ok", true)
	checkGlobal("a_ok", true)
	checkGlobal("d_ok", true)
	checkGlobal("e_ok", true)

	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
