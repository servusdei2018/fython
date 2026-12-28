//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/capi"
	"github.com/servusdei2018/fython/pkg/val"
)

func TestGoProxyNativePayloadRetentionZeroLeak(t *testing.T) {
	v := NewVM()
	_ = val.ArenaBorrowStub(val.NoneVal())
	arena := val.GetDefaultArena()
	h0, c0, r0 := arena.LiveCounts()

	cls := val.MustNewType("NativePayloadRetentionTest", []*val.PyType{val.ObjectType}, nil)
	cls.Basicsize = 32
	inst := val.NewCInstanceVal(cls)
	stub := val.ArenaToStub(inst)
	if stub == nil {
		v.Close()
		t.Fatal("ArenaToStub returned nil")
	}

	hid := v.allocGoValHandle(inst, "", "", nil)
	// Drop the original C reference. The Go handle must keep the native
	// payload stub alive while the handle is live.
	capi.Py_DecRef(stub)
	if rc := *(*int64)(stub); rc <= 0 {
		v.releaseGoHandle(hid)
		v.Close()
		t.Fatalf("native payload stub refcount = %d after C release, want > 0", rc)
	}

	// Releasing the Go handle drops the retained payload reference and
	// deallocates the stub.
	v.releaseGoHandle(hid)
	if h1, c1, r1 := arena.LiveCounts(); h1 != h0 || c1 != c0 || r1 != r0 {
		v.Close()
		t.Fatalf("arena leak after handle release: before=(%d,%d,%d) after=(%d,%d,%d)", h0, c0, r0, h1, c1, r1)
	}

	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}

func TestGoProxyMatMulZeroLeak(t *testing.T) {
	v := NewVM()
	cls := val.MustNewType("MatMulProxyTest", []*val.PyType{val.ObjectType}, nil)
	cls.Dict.Set(val.InternString("__matmul__"), val.NewBuiltinFuncVal("__matmul__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Int64Val(42)
	}))
	inst := val.NewInstanceOfType(cls)
	if err := v.SetGlobal("a", inst); err != nil {
		v.Close()
		t.Fatalf("SetGlobal: %v", err)
	}
	execPy(t, v, `res = a @ a`)
	h, ok := v.GetGlobal("res")
	if !ok {
		v.Close()
		t.Fatal("missing res")
	}
	got := h.ToGo()
	h.Release()
	if got != int64(42) {
		v.Close()
		t.Fatalf("a @ a = %#v, want 42", got)
	}
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}

func TestContextValueUnwrapZeroLeak(t *testing.T) {
	v := NewVM()
	gd := val.NewDictVal(4)
	gd.AsDict().Set(val.InternString("k"), val.Int64Val(7))
	cv := v.goValToCvm(gd, "", "")
	ref := v.makeCtxRefValue(cv)
	v.pendingDecref = append(v.pendingDecref, cv)
	v.drainPendingDecrefs()

	unwrapped := val.UnwrapContextValue(ref)
	if !unwrapped.IsDict() {
		v.Close()
		t.Fatalf("unwrapped context value = %v, want dict", unwrapped)
	}
	got, ok := unwrapped.AsDict().Get(val.InternString("k"))
	if !ok || !got.IsInt64() || got.AsInt64() != 7 {
		v.Close()
		t.Fatalf("unwrapped dict k = %v, %v; want 7", got, ok)
	}
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}

func TestGoProxyMemoryViewBytesZeroLeak(t *testing.T) {
	v := NewVM()
	mv := val.NewMemoryViewVal(val.NewBytesVal([]byte{1, 2, 3}))
	if err := v.SetGlobal("mv", mv); err != nil {
		v.Close()
		t.Fatalf("SetGlobal: %v", err)
	}
	execPy(t, v, `res = bytes(mv).hex()`)
	h, ok := v.GetGlobal("res")
	if !ok {
		v.Close()
		t.Fatal("missing res")
	}
	got := h.ToGo()
	h.Release()
	if got != "010203" {
		v.Close()
		t.Fatalf("bytes(mv).hex() = %#v, want 010203", got)
	}
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}

func TestCvmComplexToGoZeroLeak(t *testing.T) {
	v := NewVM()
	execPy(t, v, `z = 1j`)
	h, ok := v.GetGlobal("z")
	if !ok {
		v.Close()
		t.Fatal("missing z")
	}
	gv := v.cvmValToGoVal(h.val, nil)
	h.Release()
	if !gv.IsComplex() || gv.AsComplex().Real != 0 || gv.AsComplex().Imag != 1 {
		v.Close()
		t.Fatalf("cvm complex = %v, want 1j", gv)
	}
	v.Close()
	if got := v.LiveObjects(); got != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", got)
	}
	if got := v.LiveGoHandles(); got != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", got)
	}
}
