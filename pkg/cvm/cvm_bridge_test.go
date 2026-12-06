//go:build cvm && cgo

package cvm

import (
	"bytes"
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/val"
)

func execPy(t *testing.T, v *VM, src string) any {
	t.Helper()
	co, err := compiler.CompileSource([]byte(src))
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	h, err := v.Exec(co)
	if err != nil {
		t.Fatalf("exec failed: %v", err)
	}
	defer h.Release()
	return h.ToGo()
}

func TestGoBridgeProxyProtocolsAndLifecycle(t *testing.T) {
	v := NewVM()
	goVM, _ := v.ensureGoHost()

	// Import _collections from shadow Go host and expose deque type via proxy.
	collMod, err := goVM.ImportModule("_collections", 0, true, nil)
	if err != nil {
		t.Fatalf("ImportModule(_collections): %v", err)
	}
	v.RegisterGoValue("_coll", collMod, "_collections", "_collections")

	execPy(t, v, `
d = _coll.deque([10, 20, 30])
d.append(40)
d.appendleft(5)
n = len(d)
first = d[0]
last = d[-1]
items = [x for x in d]
truth = bool(d)
has20 = 20 in d
has99 = 99 in d
is_dq = isinstance(d, _coll.deque)
s_repr = repr(d)
d = None
`)

	checkGlobal := func(name string, want any) {
		t.Helper()
		h, ok := v.GetGlobal(name)
		if !ok {
			t.Fatalf("missing global %s", name)
		}
		defer h.Release()
		got := h.ToGo()
		if got != want {
			t.Fatalf("global %s = %#v (%T), want %#v (%T)", name, got, got, want, want)
		}
	}

	checkGlobal("n", int64(5))
	checkGlobal("first", int64(5))
	checkGlobal("last", int64(40))
	checkGlobal("truth", true)
	checkGlobal("has20", true)
	checkGlobal("has99", false)
	checkGlobal("is_dq", true)

	hItems, _ := v.GetGlobal("items")
	gotItems := hItems.ToGo().([]any)
	hItems.Release()
	if len(gotItems) != 5 || gotItems[0] != int64(5) || gotItems[4] != int64(40) {
		t.Fatalf("items = %#v", gotItems)
	}

	hRepr, _ := v.GetGlobal("s_repr")
	gotRepr := hRepr.ToGo().(string)
	hRepr.Release()
	if !strings.Contains(gotRepr, "deque") {
		t.Fatalf("repr = %q, expected deque", gotRepr)
	}

	v.Close()
	if v.LiveObjects() != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", v.LiveObjects())
	}
	if v.LiveGoHandles() != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", v.LiveGoHandles())
	}
}

func TestGoBridgeMutableContainerAliasing(t *testing.T) {
	v := NewVM()
	goVM, _ := v.ensureGoHost()

	heapqMod, err := goVM.ImportModule("_heapq", 0, true, nil)
	if err != nil {
		t.Fatalf("ImportModule(_heapq): %v", err)
	}
	v.RegisterGoValue("_heapq", heapqMod, "_heapq", "_heapq")

	execPy(t, v, `
h = [5, 1, 8, 3]
_heapq.heapify(h)
_heapq.heappush(h, 0)
a = _heapq.heappop(h)
b = _heapq.heappop(h)
rem = len(h)
`)

	for name, want := range map[string]int64{"a": 0, "b": 1, "rem": 3} {
		gh, ok := v.GetGlobal(name)
		if !ok {
			t.Fatalf("missing global %s", name)
		}
		got := gh.ToGo()
		gh.Release()
		if got != want {
			t.Fatalf("%s = %#v, want %d", name, got, want)
		}
	}

	v.Close()
	if v.LiveObjects() != 0 {
		t.Fatalf("LiveObjects = %d, want 0", v.LiveObjects())
	}
}

func TestGoBridgeReentrantCGoCGoAndExceptions(t *testing.T) {
	v := NewVM()

	// Go function that invokes a CVM callback with live outer stack values (C -> Go -> C -> Go).
	applyFn := val.NewBuiltinFuncVal("apply_twice", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 2 {
			val.RaiseTypeError(ctx, "expected 2 args")
			return val.NoneVal()
		}
		fn := args[0]
		x := args[1]
		r1 := ctx.Call(fn, []val.Value{x}, nil)
		if ctx.HasException() {
			return val.NoneVal()
		}
		r2 := ctx.Call(fn, []val.Value{r1}, nil)
		return r2
	})
	v.RegisterGoValue("apply_twice", applyFn, "testmod", "apply_twice")

	// Enable stats collector directly to verify telemetry recording.
	v.cgoStats = &cgoStatsCollector{}
	prevEnabled := cgoStatsEnabled
	cgoStatsEnabled = true
	defer func() { cgoStatsEnabled = prevEnabled }()

	execPy(t, v, `
def bump(n):
    return n + 3

def nested(n):
    # Outer operand stack has live values (100 + ...) across nested C -> Go -> C -> Go.
    return 100 + apply_twice(bump, n)

res = 10 + apply_twice(nested, 1)

def bad(n):
    if n > 0:
        raise ValueError("boom from C")
    return n

caught = ""
try:
    apply_twice(bad, 1)
except ValueError as e:
    caught = str(e)
`)

	hRes, _ := v.GetGlobal("res")
	gotRes := hRes.ToGo()
	hRes.Release()
	// nested(1) = 100 + (1 + 3 + 3) = 107; nested(107) = 100 + (107 + 3 + 3) = 213; 10 + 213 = 223
	if gotRes != int64(223) {
		t.Fatalf("res = %#v, want 223", gotRes)
	}

	hCaught, _ := v.GetGlobal("caught")
	gotCaught := hCaught.ToGo()
	hCaught.Release()
	if gotCaught != "boom from C" {
		t.Fatalf("caught = %#v, want %q", gotCaught, "boom from C")
	}

	var buf bytes.Buffer
	v.DumpCGOStats(&buf)
	if !strings.Contains(buf.String(), "apply_twice") {
		t.Fatalf("expected apply_twice in CGO stats, got:\n%s", buf.String())
	}

	v.cgoStats = nil
	v.Close()
	if v.LiveObjects() != 0 {
		t.Fatalf("LiveObjects = %d, want 0", v.LiveObjects())
	}
}
