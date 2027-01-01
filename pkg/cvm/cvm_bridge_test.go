//go:build cvm && cgo

package cvm

import (
	"bytes"
	"fmt"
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

func TestGoBridgeProxyExceptionSyncAndReentrancy(t *testing.T) {
	v := NewVM()
	identity := val.NewBuiltinFuncVal("proxy_identity", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 1 {
			val.RaiseTypeError(ctx, "proxy_identity() takes exactly one argument")
			return val.NoneVal()
		}
		return args[0]
	})
	v.RegisterGoValue("proxy_identity", identity, "testmod", "proxy_identity")

	applyFn := val.NewBuiltinFuncVal("apply_once", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 1 {
			val.RaiseTypeError(ctx, "apply_once() takes exactly one argument")
			return val.NoneVal()
		}
		return ctx.Call(args[0], nil, nil)
	})
	v.RegisterGoValue("apply_once", applyFn, "testmod", "apply_once")

	oldHook := val.ExceptionSyncHook
	syncCalls := 0
	val.ExceptionSyncHook = func(exc val.Value) {
		syncCalls++
		if oldHook != nil {
			oldHook(exc)
		}
	}
	defer func() { val.ExceptionSyncHook = oldHook }()

	execPy(t, v, `result = proxy_identity(42)`)
	if syncCalls != 0 {
		t.Fatalf("successful proxy call synchronized %d empty exception states", syncCalls)
	}
	h, ok := v.GetGlobal("result")
	if !ok {
		t.Fatal("missing proxy result")
	}
	if got := h.ToGo(); got != int64(42) {
		h.Release()
		t.Fatalf("proxy result = %#v, want 42", got)
	}
	h.Release()

	execPy(t, v, `
def nested_failure():
    raise ValueError("nested boom")
caught = ""
try:
    apply_once(nested_failure)
except ValueError as e:
    caught = str(e)
`)
	h, ok = v.GetGlobal("caught")
	if !ok {
		t.Fatal("missing nested exception result")
	}
	if got := h.ToGo(); got != "nested boom" {
		h.Release()
		t.Fatalf("nested exception = %#v, want nested boom", got)
	}
	h.Release()

	v.Close()
	if v.LiveObjects() != 0 || v.LiveGoHandles() != 0 {
		t.Fatalf("live counts after close = (%d, %d), want zero", v.LiveObjects(), v.LiveGoHandles())
	}
}

func TestGoBridgeStringCachePinsAndEviction(t *testing.T) {
	v := NewVM()
	var seen []val.Value
	record := val.NewBuiltinFuncVal("record", func(ctx *val.ExecContext, _ val.Value, args []val.Value, _ []val.Value) val.Value {
		if len(args) != 1 {
			val.RaiseTypeError(ctx, "record() takes exactly one argument")
			return val.NoneVal()
		}
		seen = append(seen, args[0])
		return val.Int64Val(int64(len(seen)))
	})
	v.RegisterGoValue("record", record, "testmod", "record")

	execPy(t, v, `
text = "the exact same heap string passed repeatedly"
for _ in range(16):
    record(text)
ascii_text = "abcdefghijklmnopqrstuvwxyz"
nonascii_text = "éééééééééééééééé"
record(ascii_text)
record(ascii_text)
record(nonascii_text)
record(nonascii_text)
for i in range(12):
    record("dynamic heap string %02d" % i)
record(ascii_text)
record("abc")
record("")
`)

	if len(seen) != 35 {
		t.Fatalf("record calls = %d, want 35", len(seen))
	}
	const repeatedText = "the exact same heap string passed repeatedly"
	for i := range 16 {
		if seen[i] != seen[0] {
			t.Fatalf("repeated call %d returned a different value", i)
		}
		if got := seen[i].AsString(); got != repeatedText {
			t.Fatalf("repeated call %d = %q, want %q", i, got, repeatedText)
		}
	}
	if seen[16] != seen[17] {
		t.Fatalf("ASCII heap string cache miss on repeated call")
	}
	if got := seen[16].AsString(); got != "abcdefghijklmnopqrstuvwxyz" || !seen[16].AsStringObj().IsASCII() {
		t.Fatalf("ASCII heap string = %q ascii=%v", got, seen[16].AsStringObj().IsASCII())
	}
	if seen[18] != seen[19] {
		t.Fatalf("non-ASCII heap string cache miss on repeated call")
	}
	if got := seen[18].AsString(); got != "éééééééééééééééé" || seen[18].AsStringObj().IsASCII() {
		t.Fatalf("non-ASCII heap string = %q ascii=%v", got, seen[18].AsStringObj().IsASCII())
	}
	for i := range 12 {
		want := fmt.Sprintf("dynamic heap string %02d", i)
		if got := seen[20+i].AsString(); got != want {
			t.Fatalf("evicted heap string %d = %q, want %q", i, got, want)
		}
		if !seen[20+i].AsStringObj().IsASCII() {
			t.Fatalf("dynamic heap string %d lost ASCII state", i)
		}
	}
	// The earlier ASCII string was evicted by the 12 dynamic insertions;
	// a fresh call must decode again to a new Go string value while
	// preserving the already-retained old values.
	if seen[32] == seen[16] {
		t.Fatalf("expected evicted ASCII string to miss cache")
	}
	if got := seen[32].AsString(); got != "abcdefghijklmnopqrstuvwxyz" || !seen[32].AsStringObj().IsASCII() {
		t.Fatalf("post-eviction ASCII heap string = %q ascii=%v", got, seen[32].AsStringObj().IsASCII())
	}
	if got := seen[33].AsString(); got != "abc" {
		t.Fatalf("inline sstr = %q, want abc", got)
	}
	if got := seen[34].AsString(); got != "" {
		t.Fatalf("empty string = %q, want empty", got)
	}

	v.Close()
	for i, e := range v.strCache {
		if e.cVal != 0 || e.goVal != (val.Value{}) {
			t.Fatalf("strCache[%d] not cleared on Close", i)
		}
	}
	if v.strCacheNext != 0 {
		t.Fatalf("strCacheNext = %d after Close, want 0", v.strCacheNext)
	}
	if n := v.LiveObjects(); n != 0 {
		t.Fatalf("LiveObjects = %d, want 0", n)
	}
	if n := v.LiveGoHandles(); n != 0 {
		t.Fatalf("LiveGoHandles = %d, want 0", n)
	}
}

// TestHostImportLiveViewClassIdentityNoLeak guards the CVM <-> Go class
// identity bridge: a native extension's PyImport_Import resolves to a live
// view of the CVM module (so monkeypatching is observed), CVM classes surface
// as Go mirror types whose MRO mirrors the CVM hierarchy (so the extension's
// isinstance/issubclass checks accept CVM objects), and mirror types
// round-trip back to their CVM class. Close must not leak objects or handles.
func TestHostImportLiveViewClassIdentityNoLeak(t *testing.T) {
	v := NewVM()
	v.markExtOwned("probe_pkg.hazmat.bindings._ext")
	execPy(t, v, `
import sys, types
mod = types.ModuleType("probe_pkg.exceptions")
mod.__dict__["__name__"] = "probe_pkg.exceptions"
class Base(Exception):
    pass
Base.__module__ = "probe_pkg.exceptions"
class Sub(Base):
    pass
Sub.__module__ = "probe_pkg.exceptions"
mod.Base = Base
mod.Sub = Sub
def dynamic():
    return 1234
mod.dynamic = dynamic
sys.modules["probe_pkg.exceptions"] = mod
`)

	gv, ok := v.hostImportModuleForGo("probe_pkg.exceptions")
	if !ok || !gv.IsModule() {
		t.Fatalf("hostImportModuleForGo returned %v, ok=%v", gv, ok)
	}
	_, ctx := v.ensureGoHost()

	base := val.GetAttrCtx(ctx, gv, val.InternString("Base"))
	if !base.IsType() {
		t.Fatalf("Base is not a Go type: kind=%v", base.Kind())
	}
	sub := val.GetAttrCtx(ctx, gv, val.InternString("Sub"))
	if !sub.IsType() {
		t.Fatalf("Sub is not a Go type: kind=%v", sub.Kind())
	}
	if !val.IsSubclass(sub.AsType(), base.AsType()) {
		t.Fatal("mirror type MRO lost the CVM base: Sub is not a subclass of Base")
	}
	// The mirror type round-trips back to its CVM class.
	if _, ok := v.cvmClassPtrForMirrorGoType(base.AsType()); !ok {
		t.Fatal("mirror type has no CVM class backreference")
	}
	// Live view: a monkeypatched attribute is observed through the view.
	if got := val.GetAttrCtx(ctx, gv, val.InternString("dynamic")); !got.IsBuiltinFunc() && (got.Type() == nil || got.Type().Slots.TpCall == nil) {
		t.Fatalf("dynamic is not callable: kind=%v", got.Kind())
	}
	if _, ok := v.cvmClassPtrForMirrorGoType(base.AsType()); !ok {
		t.Fatal("mirror type backreference lost after repeated access")
	}

	v.Close()
	if n := v.LiveObjects(); n != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", n)
	}
	if n := v.LiveGoHandles(); n != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", n)
	}
}
