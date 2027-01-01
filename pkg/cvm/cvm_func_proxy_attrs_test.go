//go:build cvm && cgo

package cvm

import (
	"runtime"
	"runtime/debug"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
)

func TestCvmFuncProxyAttrsAndCallZeroLeak(t *testing.T) {
	v := NewVM()
	defer func() {
		v.Close()
		if live := v.LiveObjects(); live != 0 {
			t.Fatalf("leaked CVM objects: live=%d", live)
		}
		if handles := v.LiveGoHandles(); handles != 0 {
			t.Fatalf("leaked Go handles: handles=%d", handles)
		}
	}()

	src := `
def scorer(a, b):
    return a + b

scorer._rf_tag = {"optimal_score": 100}
scorer._rf_temp = "gone"
`
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	h, err := v.Exec(co)
	if h != nil {
		h.Release()
	}
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}

	fnCvm, ok := v.GetGlobal("scorer")
	if !ok {
		t.Fatalf("scorer not found in globals")
	}
	defer fnCvm.Release()

	goFn := v.cvmValToGoVal(fnCvm.val, nil)
	if !val.IsCallable(goFn) {
		t.Fatalf("expected IsCallable(goFn) == true, got false (kind=%v type=%v)", goFn.Kind(), goFn.Type())
	}

	_, ctx := v.ensureGoHost()
	ctx.ClearException()

	// 1. Read custom attribute set in CVM.
	tagVal := val.GetAttrCtx(ctx, goFn, val.InternString("_rf_tag"))
	if ctx.HasException() {
		t.Fatalf("GetAttr(_rf_tag) raised: %v", ctx.ActiveException)
	}
	if !tagVal.IsDict() {
		t.Fatalf("expected dict for _rf_tag, got %v", tagVal.Kind())
	}
	scoreVal, hasScore := tagVal.AsDict().Get(val.InternString("optimal_score"))
	if !hasScore || scoreVal.AsInt64() != 100 {
		t.Fatalf("unexpected _rf_tag['optimal_score']: has=%v val=%v", hasScore, scoreVal)
	}

	// 2. Missing attribute raises AttributeError without leaking.
	_ = val.GetAttrCtx(ctx, goFn, val.InternString("_nonexistent_attr"))
	if !ctx.HasException() || !val.IsInstance(ctx.ActiveException, val.AttributeErrorType) {
		t.Fatalf("expected AttributeError for missing attr, got %v", ctx.ActiveException)
	}
	ctx.ClearException()

	// 3. Set and delete attributes on the proxy, delegating to CVM_OBJ_FUNC.
	val.SetAttrCtx(ctx, goFn, val.InternString("_rf_added"), val.NewStringVal("ok"))
	if ctx.HasException() {
		t.Fatalf("SetAttr(_rf_added) raised: %v", ctx.ActiveException)
	}
	val.DelAttrCtx(ctx, goFn, val.InternString("_rf_temp"))
	if ctx.HasException() {
		t.Fatalf("DelAttr(_rf_temp) raised: %v", ctx.ActiveException)
	}

	// 4. Call through TpCall.
	callRes := ctx.Call(goFn, []val.Value{val.Int64Val(19), val.Int64Val(23)}, nil)
	if ctx.HasException() {
		t.Fatalf("TpCall raised: %v", ctx.ActiveException)
	}
	if callRes.AsInt64() != 42 {
		t.Fatalf("scorer(19, 23) = %v, want 42", callRes)
	}

	// 5. Unwrap back to CVM and verify identity + attribute mutations.
	roundTrip := v.goValToCvm(goFn, "", "")
	if roundTrip != fnCvm.val {
		v.wrapOwnedHandle(roundTrip).Release()
		t.Fatalf("goValToCvm(goFn) did not unwrap to original CvmValue")
	}
	v.wrapOwnedHandle(roundTrip).Release()

	verifySrc := `
assert scorer._rf_added == "ok", f"expected 'ok', got {scorer._rf_added!r}"
assert not hasattr(scorer, "_rf_temp"), "_rf_temp should have been deleted"
`
	vco, err := compiler.CompileString(verifySrc)
	if err != nil {
		t.Fatalf("CompileString verify failed: %v", err)
	}
	vh, err := v.Exec(vco)
	if vh != nil {
		vh.Release()
	}
	if err != nil {
		t.Fatalf("verify Exec failed: %v", err)
	}
}

func TestCvmFuncProxyAggressiveGCStress(t *testing.T) {
	prevGOGC := debug.SetGCPercent(10)
	defer debug.SetGCPercent(prevGOGC)

	v := NewVM()
	defer func() {
		v.Close()
		if live := v.LiveObjects(); live != 0 {
			t.Fatalf("leaked CVM objects: live=%d", live)
		}
		if handles := v.LiveGoHandles(); handles != 0 {
			t.Fatalf("leaked Go handles: handles=%d", handles)
		}
	}()

	src := `
def make_adder(k):
    def add(x):
        return x + k
    add.tag = k
    return add
`
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	h, err := v.Exec(co)
	if h != nil {
		h.Release()
	}
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}

	makerCvm, ok := v.GetGlobal("make_adder")
	if !ok {
		t.Fatalf("make_adder not found in globals")
	}
	defer makerCvm.Release()
	makerGo := v.wrapCvmCallableForGo(makerCvm.val)
	_, ctx := v.ensureGoHost()
	ctx.ClearException()

	for i := 0; i < 200; i++ {
		// Create short-lived proxies and force GC cycles to stress heap reuse.
		fn := ctx.Call(makerGo, []val.Value{val.Int64Val(int64(i))}, nil)
		if ctx.HasException() {
			t.Fatalf("iter %d: make_adder raised: %v", i, ctx.ActiveException)
		}
		if i%5 == 0 {
			runtime.GC()
		}

		tag := val.GetAttrCtx(ctx, fn, val.InternString("tag"))
		if ctx.HasException() {
			t.Fatalf("iter %d: GetAttr(tag) raised: %v", i, ctx.ActiveException)
		}
		if tag.AsInt64() != int64(i) {
			t.Fatalf("iter %d: tag = %v, want %d", i, tag, i)
		}

		val.SetAttrCtx(ctx, fn, val.InternString("extra"), val.Int64Val(int64(i*2)))
		if ctx.HasException() {
			t.Fatalf("iter %d: SetAttr(extra) raised: %v", i, ctx.ActiveException)
		}
		extra := val.GetAttrCtx(ctx, fn, val.InternString("extra"))
		if ctx.HasException() || extra.AsInt64() != int64(i*2) {
			t.Fatalf("iter %d: GetAttr(extra) = %v (exc=%v)", i, extra, ctx.ActiveException)
		}

		res := ctx.Call(fn, []val.Value{val.Int64Val(10)}, nil)
		if ctx.HasException() {
			t.Fatalf("iter %d: Call raised: %v", i, ctx.ActiveException)
		}
		if res.AsInt64() != int64(i+10) {
			t.Fatalf("iter %d: fn(10) = %v, want %d", i, res, i+10)
		}

		cv := v.goValToCvm(fn, "", "")
		hRound := v.wrapOwnedHandle(cv)
		goBack := v.cvmValToGoVal(cv, nil)
		hRound.Release()
		backRes := ctx.Call(goBack, []val.Value{val.Int64Val(10)}, nil)
		if ctx.HasException() || backRes.AsInt64() != int64(i+10) {
			t.Fatalf("iter %d: round-trip Call = %v (exc=%v), want %d", i, backRes, ctx.ActiveException, i+10)
		}
	}
}
