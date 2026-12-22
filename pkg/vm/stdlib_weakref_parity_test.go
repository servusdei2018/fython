package vm_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/servusdei2018/fython/pkg/val"
)

func weakParityGetBool(t *testing.T, v interface {
	Globals() *val.PyDict
}, name string) bool {
	t.Helper()
	got, ok := v.Globals().Get(val.InternString(name))
	if !ok {
		t.Fatalf("missing global %q", name)
	}
	if !got.IsBool() {
		t.Fatalf("global %q is not bool, got %v", name, got)
	}
	return got.AsBool()
}

func captureStderrDuring(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	defer func() { os.Stderr = old }()
	fn()
	// Allow background cleanup output to arrive.
	time.Sleep(500 * time.Millisecond)
	_ = w.Close()
	os.Stderr = old
	buf := make([]byte, 65536)
	n, _ := r.Read(buf)
	_ = r.Close()
	return string(buf[:n])
}

func TestWeakRefDeadHashParity(t *testing.T) {
	src := `
import weakref, gc
class A: pass
o = A()
r = weakref.ref(o)
eq_live = (hash(r) == hash(o))
h = hash(r)
del o
gc.collect()
is_none = (r() is None)
try:
    hh = hash(r)
    cached_ok = (hh == h)
    cached_err = ""
except Exception as e:
    cached_ok = False
    cached_err = type(e).__name__ + ":" + str(e)
o2 = A()
r2 = weakref.ref(o2)
del o2
gc.collect()
try:
    hash(r2)
    never_ok = False
    never_msg = ""
except TypeError as e:
    never_ok = ("weak object has gone away" in str(e))
    never_msg = str(e)
except Exception as e:
    never_ok = False
    never_msg = type(e).__name__
class U:
    __hash__ = None
u = U()
ru = weakref.ref(u)
try:
    hash(ru)
    unhash_ok = False
except TypeError as e:
    unhash_ok = ("unhashable" in str(e))
del u
gc.collect()
`
	_, v := runIntrospectPy(t, src)
	defer v.Engine().ReleaseVM(v)
	if !weakParityGetBool(t, v, "eq_live") {
		t.Fatalf("hash(r) != hash(o) while live")
	}
	if !weakParityGetBool(t, v, "is_none") {
		t.Fatalf("dead ref() is not None")
	}
	if !weakParityGetBool(t, v, "cached_ok") {
		t.Fatalf("dead pre-hashed did not return cached hash")
	}
	if !weakParityGetBool(t, v, "never_ok") {
		t.Fatalf("dead never-hashed did not raise TypeError gone away")
	}
	if !weakParityGetBool(t, v, "unhash_ok") {
		t.Fatalf("unhashable referent did not raise")
	}
}

func TestWeakRefCanonical(t *testing.T) {
	src := `
import weakref
class A: pass
o = A()
r1 = weakref.ref(o)
r2 = weakref.ref(o)
is_same = (r1 is r2)
r3 = weakref.ref(o, lambda r: None)
distinct = (r3 is not r1)
del o
`
	_, v := runIntrospectPy(t, src)
	defer v.Engine().ReleaseVM(v)
	if !weakParityGetBool(t, v, "is_same") {
		t.Fatalf("ref(o) is not ref(o)")
	}
	if !weakParityGetBool(t, v, "distinct") {
		t.Fatalf("ref with callback should be distinct")
	}
}

func TestWeakrefAbility(t *testing.T) {
	src := `
import weakref, sys
ok = True
def expect_reject(v, label):
    global ok
    try:
        weakref.ref(v)
        ok = False
    except TypeError:
        pass
def expect_allow(v, label):
    global ok
    try:
        weakref.ref(v)
    except TypeError:
        ok = False
expect_reject(1, "int")
expect_reject(True, "bool")
expect_reject(1.0, "float")
expect_reject(1j, "complex")
expect_reject("s", "str")
expect_reject(b"b", "bytes")
expect_reject(bytearray(b"x"), "bytearray")
expect_reject((), "tuple")
expect_reject([], "list")
expect_reject({}, "dict")
expect_reject(object(), "object")
expect_reject(None, "none")
class S1:
    __slots__ = ()
class S2:
    __slots__ = ("__weakref__",)
class S3:
    __slots__ = ("x",)
try:
    weakref.ref(S1())
    ok = False
except TypeError:
    pass
try:
    weakref.ref(S2())
except TypeError:
    ok = False
try:
    weakref.ref(S3())
    ok = False
except TypeError:
    pass
expect_allow(set(), "set")
expect_allow(frozenset(), "frozenset")
expect_allow(int, "type")
def _f(): pass
expect_allow(_f, "func")
class A: pass
expect_allow(A().m if hasattr(A(), "m") else A(), "inst")
expect_allow(sys, "module")
try:
    weakref.ref(A(), 1, extra=2)
    ok = False
except TypeError:
    pass
try:
    weakref.proxy(A(), 1, extra=2)
    ok = False
except TypeError:
    pass
try:
    weakref.ref(A(), 1)
    ok = False
except TypeError:
    pass
`
	_, v := runIntrospectPy(t, src)
	defer v.Engine().ReleaseVM(v)
	if !weakParityGetBool(t, v, "ok") {
		t.Fatalf("weakrefability rules mismatch")
	}
}

func TestWeakSetGC(t *testing.T) {
	src := `
import weakref, gc
class A: pass
ws = weakref.WeakSet()
o = A()
ws.add(o)
len_one = (len(ws) == 1)
contains_one = (o in ws)
del o
gc.collect()
len_zero = (len(ws) == 0)
try:
    ws.add(1)
    reject_ok = False
except TypeError:
    reject_ok = True
`
	_, v := runIntrospectPy(t, src)
	defer v.Engine().ReleaseVM(v)
	for _, name := range []string{"len_one", "contains_one", "len_zero", "reject_ok"} {
		if !weakParityGetBool(t, v, name) {
			t.Fatalf("WeakSet GC check %q failed", name)
		}
	}
}

func TestWeakKeyValueAPIs(t *testing.T) {
	src := `
import weakref, gc
class A: pass
ok = True
wkd = weakref.WeakKeyDictionary()
k = A()
wkd[k] = "v"
if len(list(wkd.keys())) != 1: ok = False
if len(list(wkd.items())) != 1: ok = False
if len(dict(wkd.copy())) != 1: ok = False
if wkd.setdefault(k, "x") != "v": ok = False
if wkd.pop(k) != "v": ok = False
try:
    wkd.pop(k)
    ok = False
except KeyError:
    pass
k2 = A()
wkd[k2] = "v2"
kp, kv = wkd.popitem()
if kv != "v2": ok = False
if len(wkd) != 0: ok = False
wkd2 = weakref.WeakKeyDictionary()
ka = A()
wkd2[ka] = 1
if len(wkd2.keyrefs()) != 1: ok = False
wvd = weakref.WeakValueDictionary()
va = A()
wvd["k"] = va
if len(list(wvd.values())) != 1: ok = False
if len(list(wvd.items())) != 1: ok = False
if len(list(wvd.keys())) != 1: ok = False
vb = A()
if not isinstance(wvd.setdefault("k2", vb), A): ok = False
if len(wvd.valuerefs()) != 2: ok = False
if len(list(wvd.itervaluerefs())) != 2: ok = False
if not isinstance(wvd.pop("k"), A): ok = False
wr = wvd.valuerefs()
if len(wr) != 1: ok = False
if len(list(wvd.itervaluerefs())) != 1: ok = False
del vb
gc.collect()
if len(wvd) != 0: ok = False
try:
    wvd.pop("missing")
    ok = False
except KeyError:
    pass
wvd2 = weakref.WeakValueDictionary()
_va1 = A()
_va2 = A()
wvd2["a"] = _va1
wvd2["b"] = _va2
gc.collect()
if len(wvd2.copy()) != 2: ok = False
k3, _ = wvd2.popitem()
if k3 not in ("a", "b"): ok = False
_c = A()
wvd2.update({"c": _c})
if "c" not in list(wvd2.keys()): ok = False
`
	_, v := runIntrospectPy(t, src)
	defer v.Engine().ReleaseVM(v)
	if !weakParityGetBool(t, v, "ok") {
		t.Fatalf("WeakKey/ValueDictionary API mismatch")
	}
}

func TestWeakMethodParity(t *testing.T) {
	src := `
import weakref, gc
ok = True
class B:
    def m(self): return 42
b = B()
try:
    weakref.WeakMethod(lambda: 1)
    ok = False
except TypeError:
    pass
wm = weakref.WeakMethod(b.m)
if wm() is None: ok = False
if wm()() != 42: ok = False
if not (wm == weakref.WeakMethod(b.m)): ok = False
try:
    isinstance(hash(wm), int)
except Exception:
    ok = False
cb_log = []
def _cb(w): cb_log.append(1)
b2 = B()
wm2 = weakref.WeakMethod(b2.m, _cb)
del b2
gc.collect()
if wm2() is not None: ok = False
del b
gc.collect()
if wm() is not None: ok = False
b3 = B()
wm3 = weakref.WeakMethod(b3.m)
del b3
gc.collect()
try:
    hash(wm3)
    ok = False
except TypeError as e:
    if "weak object has gone away" not in str(e): ok = False
if not isinstance(wm, weakref.ReferenceType): ok = False
done = True
`
	_, v := runIntrospectPy(t, src)
	defer v.Engine().ReleaseVM(v)
	if !weakParityGetBool(t, v, "ok") {
		t.Fatalf("WeakMethod parity mismatch (python checks)")
	}
	if !weakParityGetBool(t, v, "done") {
		t.Fatalf("WeakMethod snippet did not complete")
	}
	// Wait for background WeakMethod callback (appends to cb_log) with thread-safe polling.
	got, ok := v.Globals().Get(val.InternString("cb_log"))
	if !ok || !got.IsList() {
		t.Fatalf("missing cb_log list")
	}
	for range 100 {
		if got.AsList().Len() >= 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got.AsList().Len() != 1 {
		t.Fatalf("WeakMethod callback did not fire once, len=%d", got.AsList().Len())
	}
}

func TestProxyForwarding(t *testing.T) {
	src := `
import weakref, gc
ok = True
class C:
    def __init__(self): self.x = 5
    def __add__(self, o): return self.x + o
    def __eq__(self, o): return isinstance(o, C) and self.x == o.x
    def __len__(self): return 3
    def __getitem__(self, i): return [10, 20, 30][i]
    def __iter__(self): return iter([1, 2])
    def __bool__(self): return True
    def __str__(self): return "Cstr"
    def __call__(self, *a): return ("called", a)
c = C()
p = weakref.proxy(c)
if (p + 1) != 6: ok = False
if not (p == c): ok = False
if not bool(p): ok = False
if len(p) != 3: ok = False
if p[1] != 20: ok = False
if list(p) != [1, 2]: ok = False
if str(p) != "Cstr": ok = False
if p.x != 5: ok = False
if p(7) != ("called", (7,)): ok = False
try:
    hash(p)
    ok = False
except TypeError:
    pass
o = C()
r = weakref.ref(o)
pp = weakref.proxy(o)
if weakref.getweakrefcount(o) != 2: ok = False
if len(weakref.getweakrefs(o)) != 2: ok = False
del c
gc.collect()
for expr in ["p + 1", "p == 1", "bool(p)", "len(p)", "p[0]", "list(p)", "str(p)", "p.x"]:
    try:
        eval(expr)
        ok = False
    except ReferenceError:
        pass
    except Exception:
        ok = False
del o
gc.collect()
`
	_, v := runIntrospectPy(t, src)
	defer v.Engine().ReleaseVM(v)
	if !weakParityGetBool(t, v, "ok") {
		t.Fatalf("proxy forwarding mismatch")
	}
}

func TestFinalizeParity(t *testing.T) {
	src := `
import weakref, gc
ok = True
log = []
class A: pass
o = A()
f = weakref.finalize(o, log.append, 9)
if not f.alive: ok = False
if not f.atexit: ok = False
pk = f.peek()
if pk is None or pk[0] is not o or pk[1].__self__ is not log or pk[2] != (9,) or pk[3] != {}: ok = False
d = f.detach()
if d is None or d[0] is not o or d[1].__self__ is not log or d[2] != (9,): ok = False
if f.alive: ok = False
if f() is not None: ok = False
o2 = A()
f2 = weakref.finalize(o2, log.append, 9)
if f2() is not None: ok = False
if log != [9]: ok = False
if f2.alive: ok = False
del o2
gc.collect()
if log != [9]: ok = False
f3 = weakref.finalize(A(), log.append, 1)
f3.atexit = False
if f3.atexit: ok = False
try:
    f3.alive = False
    ok = False
except AttributeError:
    pass
o4 = A()
f4 = weakref.finalize(o4, log.append, 1, 2, k=3)
pk4 = f4.peek()
if pk4[2] != (1, 2) or pk4[3] != {"k": 3}: ok = False
d4 = f4.detach()
if d4[2] != (1, 2) or d4[3] != {"k": 3}: ok = False
`
	_, v := runIntrospectPy(t, src)
	defer v.Engine().ReleaseVM(v)
	if !weakParityGetBool(t, v, "ok") {
		t.Fatalf("finalize parity mismatch")
	}
}

func TestWeakCallbackExceptions(t *testing.T) {
	customSrc := `
import weakref, gc, sys
log = []
def _hook(a): log.append(a.exc_type)
sys.unraisablehook = _hook
def _cb(r): 1/0
class A: pass
o1 = A()
o2 = A()
r1 = weakref.ref(o1, _cb)
r2 = weakref.ref(o2, lambda r: log.append("second"))
del o1, o2
gc.collect()
done = True
`
	var customLog val.Value
	stderrCustom := captureStderrDuring(t, func() {
		_, v := runIntrospectPy(t, customSrc)
		defer v.Engine().ReleaseVM(v)
		if !weakParityGetBool(t, v, "done") {
			t.Fatalf("custom path snippet did not complete")
		}
		// Wait for background append with polling on thread-safe Len.
		got, ok := v.Globals().Get(val.InternString("log"))
		if !ok {
			t.Fatalf("missing log global")
		}
		customLog = got
		for range 100 {
			if customLog.IsList() && customLog.AsList().Len() >= 1 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	if !weakParityLogContains(customLog, "second") {
		t.Fatalf("sibling callback did not fire")
	}
	if !strings.Contains(stderrCustom, "Exception ignored") {
		t.Fatalf("custom hook path did not emit stderr traceback, got %q", stderrCustom)
	}

	defaultSrc := `
import weakref, gc
class A: pass
def _cb(r): 1/0
o = A()
r = weakref.ref(o, _cb)
del o
gc.collect()
done = True
`
	stderrDefault := captureStderrDuring(t, func() {
		_, v := runIntrospectPy(t, defaultSrc)
		defer v.Engine().ReleaseVM(v)
		if !weakParityGetBool(t, v, "done") {
			t.Fatalf("default path snippet did not complete")
		}
		time.Sleep(500 * time.Millisecond)
	})
	if !strings.Contains(stderrDefault, "Exception ignored") {
		t.Fatalf("default path did not emit stderr traceback, got %q", stderrDefault)
	}
}

func weakParityLogContains(logVal val.Value, want string) bool {
	if !logVal.IsList() {
		return false
	}
	for _, it := range logVal.AsList().Items {
		if it.IsAnyString() && it.AsString() == want {
			return true
		}
	}
	return false
}

func TestWeakRefSubclassTypeNewParity(t *testing.T) {
	src := `
import weakref, gc
ok = True
class O:
    pass
o = O()
class R(weakref.ReferenceType):
    pass
r = R(o)
if not (type(r) is R and isinstance(r, R) and isinstance(r, weakref.ReferenceType)): ok = False
if not (weakref.ref is weakref.ReferenceType): ok = False
if not (r() is o): ok = False
r.x = 5
if not (r.x == 5 and r.__dict__['x'] == 5): ok = False
rnew = weakref.ReferenceType.__new__(R, o)
if not (type(rnew) is R and rnew() is o and rnew is not r): ok = False
class S1:
    __slots__ = ()
class S2:
    __slots__ = ("__weakref__",)
class S3:
    __slots__ = ("__dict__",)
try:
    weakref.ref(S1())
    ok = False
except TypeError:
    pass
try:
    weakref.ref(S2())
    weakref.ref(S3())
except TypeError:
    ok = False
def f():
    pass
c = f.__code__
w = weakref.ref(c)
if not (w() is c): ok = False
class RO(weakref.ref):
    pass
oo = O()
rr = RO(oo)
del oo
gc.collect()
if not (rr() is None): ok = False
done = True
`
	_, v := runIntrospectPy(t, src)
	defer v.Engine().ReleaseVM(v)
	if !weakParityGetBool(t, v, "ok") {
		t.Fatalf("weakref subclass/type-new parity mismatch")
	}
	if !weakParityGetBool(t, v, "done") {
		t.Fatalf("weakref subclass snippet did not complete")
	}
}
