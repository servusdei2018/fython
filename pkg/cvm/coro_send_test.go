//go:build cvm && cgo

package cvm

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
)

func TestCvmCoroutineAwaiterSendStopIterationZeroLeak(t *testing.T) {
	src := `
async def produce():
    return 77
c = produce()
`
	code, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	v := NewVM()
	if h, err := v.Exec(code); err != nil {
		if h != nil {
			h.Release()
		}
		v.Close()
		t.Fatalf("Exec: %v", err)
	} else if h != nil {
		h.Release()
	}
	coroH, ok := v.GetGlobal("c")
	if !ok {
		v.Close()
		t.Fatal("missing global c")
	}
	coroVal := v.wrapCvmCoroutine(coroH.val)
	coroH.Release()
	var ctx val.ExecContext
	sendFn, ok := val.LookupAttrOptional(&ctx, coroVal, val.InternString("send"))
	if !ok || sendFn.IsNone() {
		v.Close()
		t.Fatal("coro missing send method")
	}
	if sendFn.IsBoundMethod() {
		bm := sendFn.AsBoundMethod()
		bm.Func.AsBuiltinFunc().Fn(&ctx, bm.Func, []val.Value{bm.Self, val.NoneVal()}, nil)
	} else {
		sendFn.AsBuiltinFunc().Fn(&ctx, sendFn, []val.Value{coroVal, val.NoneVal()}, nil)
	}
	if !ctx.HasException() || !val.IsInstance(ctx.ActiveException, val.StopIterationType) {
		v.Close()
		t.Fatalf("expected StopIteration, got exc=%v", ctx.ActiveException)
	}
	rv := val.GetAttrCtx(nil, ctx.ActiveException, val.InternString("value"))
	if !rv.IsInt64() || rv.AsInt64() != 77 {
		v.Close()
		t.Fatalf("StopIteration.value = %v, want 77", rv)
	}
	ctx.ClearException()
	v.Close()

	if lo := v.LiveObjects(); lo != 0 {
		t.Fatalf("LiveObjects() = %d, want 0", lo)
	}
	if lh := v.LiveGoHandles(); lh != 0 {
		t.Fatalf("LiveGoHandles() = %d, want 0", lh)
	}
}
