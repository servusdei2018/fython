package vm_test

import "testing"

// TestMonitoringBisectInertPureGo covers inert sys.monitoring state and
// bisect key handling in the pure-Go runtime.
func TestMonitoringBisectInertPureGo(t *testing.T) {
	runSnippet(t, `
import sys, bisect
m = sys.monitoring
assert m.DEBUGGER_ID == 0 and m.COVERAGE_ID == 1 and m.PROFILER_ID == 2 and m.OPTIMIZER_ID == 5
assert type(m.DISABLE).__name__ == "object" and type(m.MISSING).__name__ == "object"
assert m.DISABLE is not m.MISSING
assert m.restart_events() is None
seen = []
def cb(*args):
    seen.append(1)
    return m.DISABLE
m.use_tool_id(0, "probe")
assert m.get_tool(0) == "probe"
assert m.register_callback(0, m.events.LINE, cb) is None
assert m.set_events(0, m.events.LINE | m.events.PY_START) is None
x = 1
y = x + 1
assert seen == []
assert m.get_events(0) == (m.events.LINE | m.events.PY_START)
m.clear_tool_id(0)
assert m.get_events(0) == 0
m.free_tool_id(0)
assert m.get_tool(0) is None
try:
    m.use_tool_id(6, "bad")
except ValueError as exc:
    assert "invalid tool 6" in str(exc)
else:
    assert False
data = [(1, "a"), (2, "b"), (4, "d")]
key = lambda item: item[0]
assert bisect.bisect_left(data, 3, key=key) == 2
assert bisect.bisect_right(data, 2, key=key) == 2
ins = [(1, "a"), (4, "d")]
bisect.insort_left(ins, (2, "b"), key=key)
bisect.insort_right(ins, (4, "e"), key=key)
assert ins == [(1, "a"), (2, "b"), (4, "d"), (4, "e")]
`)
}

// TestExceptionReduceAndDiagnosticsPureGo covers exception reduce, identity
// hashes, raw object.__getattribute__, and keyword diagnostics.
func TestExceptionReduceAndDiagnosticsPureGo(t *testing.T) {
	runSnippet(t, `
e = ValueError("x")
e.foo = 1
r = e.__reduce__()
assert r[0] is ValueError and r[1] == ("x",) and r[2] == {"foo": 1}

class H:
    pass
h = H()
hv = hash(h)
assert hv == object.__hash__(h) == hash(h)
assert {h: 5}[h] == 5
class CustomHash:
    def __hash__(self):
        return 123
assert hash(CustomHash()) == 123
class Unhashable:
    __hash__ = None
try:
    hash(Unhashable())
except TypeError:
    pass
else:
    assert False

class B:
    x = 5
    def __getattribute__(self, name):
        if name == "x":
            return "custom"
        return object.__getattribute__(self, name)
    def __getattr__(self, name):
        return "fallback"
b = B()
assert b.x == "custom"
assert b.missing == "fallback"
assert object.__getattribute__(b, "x") == 5
try:
    object.__getattribute__(b, "missing")
except AttributeError as exc:
    assert str(exc) == "'B' object has no attribute 'missing'", str(exc)
else:
    assert False

def kw(a, *, b):
    pass
try:
    kw(1)
except TypeError as exc:
    assert str(exc) == "kw() missing 1 required keyword-only argument: 'b'", str(exc)
else:
    assert False
try:
    kw(1, z=2)
except TypeError as exc:
    assert str(exc) == "kw() got an unexpected keyword argument 'z'", str(exc)
else:
    assert False
`)
}

// TestWeakrefDocstringAndMatchErrorsPureGo covers heap weakref descriptors,
// compile-time docstring cleaning, mappingproxy repr, and match-class errors.
func TestWeakrefDocstringAndMatchErrorsPureGo(t *testing.T) {
	runSnippet(t, `
import weakref, gc, types
class LW:
    pass
desc = LW.__dict__["__weakref__"]
assert desc is not None and hasattr(desc, "__get__") and hasattr(desc, "__set__")
lw = LW()
r = weakref.ref(lw)
assert r() is lw
del lw
gc.collect()
assert r() is None
class SlotLW:
    __slots__ = ("x", "__weakref__")
    def __init__(self):
        self.x = 1
s = SlotLW()
rs = weakref.ref(s)
assert rs() is s

def docfn():
    """First line.
        Second line.
            Third line.

        Fourth line.
    """
assert docfn.__doc__ == "First line.\nSecond line.\n    Third line.\n\nFourth line.\n", repr(docfn.__doc__)

assert repr(types.MappingProxyType({"a": 1})) == "mappingproxy({'a': 1})"

class P:
    __match_args__ = ("x", "y")
    def __init__(self, x, y):
        self.x = x
        self.y = y
try:
    match P(1, 2):
        case P(a, b, c):
            pass
except TypeError as exc:
    assert str(exc) == "P() accepts 2 positional sub-patterns (3 given)", str(exc)
else:
    assert False
`)
}

// TestUnicodeMemberDescriptorAndThreadPureGo covers Unicode NFKC
// identifiers/unions, member_descriptor methods, call-site line metadata, and
// thread run override.
func TestUnicodeMemberDescriptorAndThreadPureGo(t *testing.T) {
	runSnippet(t, `
import sys, unicodedata, typing, threading
assert unicodedata.normalize("NFKC", "ㅁ") == "ᄆ"
def uk(ㅁ):
    return ㅁ
assert uk(**{"ᄆ": 7}) == 7

class UA:
    pass
x = typing.Optional[UA]
y = typing.Optional[UA]
assert x == y and not (x != y) and hash(x) == hash(y)
assert typing.get_origin(x) is typing.Union
assert repr(UA | None) == "__main__.UA | None"

class SL:
    __slots__ = ("x",)
sl = SL()
d = SL.__dict__["x"]
assert type(d).__name__ == "member_descriptor"
d.__set__(sl, 9)
assert d.__get__(sl, SL) == 9
d.__delete__(sl)
try:
    d.__get__(sl, SL)
except AttributeError:
    pass
else:
    assert False

def curline():
    return sys._getframe(1).f_lineno
def lf():
    a = curline()
    b = curline()
    return a, b
a, b = lf()
assert b == a + 1 and a > 0

res = []
class T(threading.Thread):
    def run(self):
        res.append("override")
t = T(target=lambda: res.append("target"))
t.start()
t.join()
assert res == ["override"], res
`)
}
