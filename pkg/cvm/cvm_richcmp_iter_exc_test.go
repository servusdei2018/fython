//go:build cvm && cgo

package cvm

import (
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
)

func TestCvmMixedSmiRichCmpZeroLeak(t *testing.T) {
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
class IntLike:
    def __init__(self, v):
        self.v = v
    def __lt__(self, other):
        return self.v < int(other)
    def __gt__(self, other):
        return self.v > int(other)
    def __eq__(self, other):
        return self.v == int(other)
    def __int__(self):
        return self.v

r1 = int(max(1, IntLike(1)))
r2 = int(max(1, IntLike(5)))
r3 = int(min(1, IntLike(0)))
r4 = int(max(IntLike(0), 1))
assert r1 == 1 and r2 == 5 and r3 == 0 and r4 == 1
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
}

func TestCvmWrappedIteratorExceptionPropagationZeroLeak(t *testing.T) {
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
def gen_ok():
    yield 10
    yield 20

def gen_fail():
    yield 10
    raise ValueError("iter boom")

it_ok = gen_ok()
it_fail = gen_fail()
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

	_, ctx := v.ensureGoHost()
	ctx.ClearException()

	// Normal generator exhaustion must not set an exception.
	okHandle, found := v.GetGlobal("it_ok")
	if !found {
		t.Fatalf("it_ok not found")
	}
	goOk := v.cvmValToGoVal(okHandle.val, nil)
	okHandle.Release()
	if !goOk.IsIter() {
		t.Fatalf("expected Iter for it_ok, got %v", goOk.Kind())
	}
	var got []int64
	for {
		item, more := goOk.AsIter().NextCtx(ctx)
		if !more {
			break
		}
		got = append(got, item.AsInt64())
	}
	if ctx.HasException() {
		t.Fatalf("unexpected exception on normal exhaustion: %v", val.PyStr(ctx, ctx.ActiveException))
	}
	if len(got) != 2 || got[0] != 10 || got[1] != 20 {
		t.Fatalf("unexpected items from it_ok: %v", got)
	}

	// Generator raising ValueError must propagate to Go ctx instead of silently exhausting.
	failHandle, found := v.GetGlobal("it_fail")
	if !found {
		t.Fatalf("it_fail not found")
	}
	goFail := v.cvmValToGoVal(failHandle.val, nil)
	failHandle.Release()
	if !goFail.IsIter() {
		t.Fatalf("expected Iter for it_fail, got %v", goFail.Kind())
	}
	first, more := goFail.AsIter().NextCtx(ctx)
	if !more || !first.IsInt64() || first.AsInt64() != 10 || ctx.HasException() {
		t.Fatalf("unexpected first item: val=%v more=%v exc=%v", first, more, ctx.HasException())
	}
	_, more = goFail.AsIter().NextCtx(ctx)
	if more {
		t.Fatalf("expected more=false after exception")
	}
	if !ctx.HasException() {
		t.Fatalf("expected ValueError to propagate to Go ctx")
	}
	excStr := val.PyStr(ctx, ctx.ActiveException)
	if !strings.Contains(excStr, "iter boom") {
		t.Fatalf("expected 'iter boom' in exception, got %q", excStr)
	}
	ctx.ClearException()
}
