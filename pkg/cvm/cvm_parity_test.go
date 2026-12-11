//go:build cvm && cgo

package cvm_test

import (
	"testing"
)

// runParityCase executes src on both CPython 3.15 and the C23 VM and requires
// identical printed output.
func runParityCase(t *testing.T, src string) {
	t.Helper()
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

// TestPeP750TemplateStrings covers the native Template/Interpolation types and
// the BUILD_TEMPLATE stack layout (5n+1 values).
func TestPeP750TemplateStrings(t *testing.T) {
	runParityCase(t, `
name = "Ada"
t = t"Hello {name!r:>10}"
i = t.interpolations[0]
print(type(t).__name__, t.strings == ("Hello ", ""), i.value == "Ada", i.expression, i.conversion, i.format_spec, t.values == ("Ada",))
print(list(t) == ["Hello ", i], repr(i))
raw = rt"a\nb{name}"
print(raw.strings[0] == "a\\nb", raw.interpolations[0].value)
built = type(t)("X", i, "Y")
print(built.strings == ("X", "Y"))
empty = t""
print(empty.strings == ("",), empty.interpolations == ())
from string.templatelib import Template, Interpolation
print(isinstance(t, Template), isinstance(i, Interpolation))
`)
}

// TestExceptionGroupsAndExceptStar covers native exception-group types,
// split/subgroup and the CHECK_EXC_MATCH_STAR handler.
func TestExceptionGroupsAndExceptStar(t *testing.T) {
	runParityCase(t, `
eg = ExceptionGroup("g", [ValueError(1), TypeError(2)])
print(eg.message, len(eg.exceptions), isinstance(eg, Exception))
m, r = eg.split(ValueError)
print(len(m.exceptions), len(r.exceptions))
print(len(eg.subgroup(TypeError).exceptions))
bg = BaseExceptionGroup("b", [ValueError(1), KeyboardInterrupt()])
print(type(bg).__name__, len(bg.exceptions))
try:
    raise ExceptionGroup("boom", [ValueError(1)])
except* ValueError as e:
    print("ve", len(e.exceptions))
`)
}

// TestMatchClassPatterns covers MATCH_CLASS (argA count, two pushed values,
// builtin self-matching classes).
func TestMatchClassPatterns(t *testing.T) {
	runParityCase(t, `
def f(x):
    match x:
        case int(n) if n > 10:
            return "big"
        case int(n):
            return "int"
        case str(s):
            return "str"
        case [a, b]:
            return "seq"
        case {"k": v}:
            return "map"
        case _:
            return "other"
print(f(42), f(3), f("hi"), f([1, 2]), f({"k": 9}), f(None), f(2.5))
`)
}

// TestGenericSubclassing covers __orig_bases__, native __class_getitem__ on
// Generic/Protocol subclasses, and __mro_entries__ expansion.
func TestGenericSubclassing(t *testing.T) {
	runParityCase(t, `
from typing import Generic, TypeVar, NamedTuple
T = TypeVar("T")
class Base(Generic[T]):
    def hello(self):
        return "base"
class Sub(Base[str]):
    pass
print(Sub().hello(), Sub.__mro__[1].__name__, Sub.__bases__[0].__name__)
class P(NamedTuple, Generic[T]):
    x: int
print(P(1).x)
class L(list[int]):
    pass
print(issubclass(L, list), L.__bases__[0].__name__)
print(list[int].__mro_entries__((list[int],))[0].__name__)
`)
}

// TestUnionOperations covers PEP 604 flattening/dedupe across native and Go
// types, GenericAlias __or__/__ror__, and typing.get_origin/get_args.
func TestUnionOperations(t *testing.T) {
	runParityCase(t, `
import typing, types
u = int | bool | str
print(typing.get_args(u) == (int, bool, str), typing.get_origin(u) is not None)
from collections.abc import Callable
c = Callable[[int], int]
print((c | None).__args__[0] is c, (None | c).__args__[1] is c)
from typing import TypeVar
T = TypeVar("T")
print((T | int).__args__ == (T, int))
print(int | int is int, (int | str).__args__ == (int, str))
`)
}

// TestDictViewSetOps covers set-like operations on dict views.
func TestDictViewSetOps(t *testing.T) {
	runParityCase(t, `
d1 = {"a": 1, "b": 2}
d2 = {"b": 3, "c": 4}
print(sorted(d1.keys() | d2.keys()))
print(sorted(d1.keys() & d2.keys()))
print(sorted(d1.keys() - d2.keys()))
print(sorted(d1.keys() ^ d2.keys()))
print(sorted(d1.keys() | {"z"}))
`)
}

// TestFunctionAnnotations covers __annotate__ storage from MAKE_FUNCTION and
// __annotations__ materialization.
func TestFunctionAnnotations(t *testing.T) {
	runParityCase(t, `
import functools
def f(x: int, y: str = "a") -> bool:
    return True
print(f.__annotations__ == {"x": int, "y": str, "return": bool}, repr(f).startswith("<function f"))
@functools.singledispatch
def g(x):
    return "base"
@g.register
def _(x: int):
    return "int"
print(g(1), g("a"))
`)
}

// TestCellAndExceptionAttributes covers cell_contents assignment, exception
// __dict__/__context__/__cause__ handling and traceback attributes.
func TestCellAndExceptionAttributes(t *testing.T) {
	runParityCase(t, `
import dataclasses
@dataclasses.dataclass(slots=True)
class A:
    x: int = 1
print(A().x)
e = ValueError("x")
e.__context__ = RuntimeError("y")
e.__suppress_context__ = True
e.custom = 42
print(str(e.__context__), e.__suppress_context__, e.custom)
try:
    raise ValueError("boom")
except ValueError as ex:
    tb = ex.__traceback__
    print(tb.tb_frame.f_code.co_name, tb.tb_lineno > 0, tb.tb_lasti >= 0)
    print(type(tb.tb_frame.f_code.co_positions()).__name__ != "")
`)
}

// TestDescriptorsAndNames covers property __name__/__objclass__, bound-method
// __func__/__self__, list-subclass descriptor unwrapping and module fallbacks.
func TestDescriptorsAndNames(t *testing.T) {
	runParityCase(t, `
import inspect
class A:
    @property
    def x(self):
        return 1
print(A.__dict__["x"].__name__)
print(type(inspect.getattr_static(A, "x")).__name__)
class M:
    def m(self):
        return "m"
bm = M().m
print(bm.__func__.__name__, type(bm.__self__).__name__)
class SL(list):
    __slots__ = ()
s = SL()
s.append(1)
print(s == [1])
import sys
print(getattr(sys, "__delattr__") is not None)
`)
}

// TestCopyAndReduce covers object.__reduce_ex__ and dict.popitem.
func TestCopyAndReduce(t *testing.T) {
	runParityCase(t, `
import copy
class A:
    def __init__(self):
        self.x = 1
a = A()
b = copy.copy(a)
print(b.x, a.__reduce_ex__(4)[0].__name__)
d = {"a": 1, "b": 2}
k, v = d.popitem()
print(k, v, d == {"a": 1})
try:
    {}.popitem()
except KeyError:
    print("KeyError")
`)
}

// TestDatetimeAstimezone covers datetime.astimezone.
func TestDatetimeAstimezone(t *testing.T) {
	runParityCase(t, `
import datetime
d = datetime.datetime(2024, 6, 15, 12, 30, tzinfo=datetime.timezone.utc)
r = d.astimezone(datetime.timezone(datetime.timedelta(hours=5, minutes=30)))
print(r.isoformat())
print(d.astimezone(datetime.timezone.utc).timestamp() == d.timestamp())
`)
}

// TestModuleAndImportSemantics covers __main__ registration in sys.modules,
// importlib.import_module routing and sys.stdlib_module_names.
func TestModuleAndImportSemantics(t *testing.T) {
	runParityCase(t, `
import sys, importlib
print("__main__" in sys.modules, sys.modules["__main__"].__name__)
m = importlib.import_module("json")
print(m.__name__, hasattr(m, "dumps"))
print("json" in sys.stdlib_module_names, "__fython__" in sys.stdlib_module_names)
`)
}

// TestFspathAndGoInterop covers __fspath__-aware conversion of native path
// objects at the Go boundary and Go type identity preservation.
func TestFspathAndGoInterop(t *testing.T) {
	runParityCase(t, `
import os
from pathlib import Path
p = Path("/tmp")
print(os.fspath(p), os.path.abspath(p) == "/tmp", os.path.exists(p), os.path.isdir(p))
print(os.path.join(p, "x"), len(os.listdir(p)) > 0)
from typing import Generic, TypeVar
T = TypeVar("T")
print(Generic[T].__origin__ is Generic)
`)
}

// runParityCaseNoLeak is runParityCase plus post-Close leak assertions.
func runParityCaseNoLeak(t *testing.T, src string) {
	t.Helper()
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
	if n := v.LiveObjects(); n != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", n)
	}
	if n := v.LiveGoHandles(); n != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", n)
	}
}

// TestSignatureCodeMetadataParity covers CPython-exact code metadata
// through the real inspect.py running on CVM objects: canonical
// co_varnames order, co_argcount including posonly, annotation name
// mapping, lambda keyword-only defaults, and manual Signature objects.
func TestSignatureCodeMetadataParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import inspect
import functools

def f(a, /, b=1, *args, c: int = 2, **kw) -> str:
    x = 3
    return str(x)

print(str(inspect.signature(f)))
print(f.__code__.co_argcount, f.__code__.co_posonlyargcount, f.__code__.co_kwonlyargcount)
print(repr(f.__code__.co_varnames[:5]), f.__code__.co_nlocals)
print(f.__annotations__['c'] is int, f.__annotations__['return'] is str)

def h2(a, b: str, c: float):
    pass

print(h2.__annotations__ == {'b': str, 'c': float}, str(inspect.signature(h2)))

def plain(a, b=1):
    return a + b

print(str(inspect.signature(plain)), plain.__annotate__ is None)

lam = lambda a, b=2, *args, c=3, **kw: a
print(str(inspect.signature(lam)), repr(lam.__defaults__), repr(lam.__kwdefaults__))
print(lam.__code__.co_argcount, lam.__code__.co_kwonlyargcount)

def g(a, b, c=3):
    pass

print(str(inspect.signature(functools.partial(g, 1))))
print(str(inspect.signature(functools.partial(g, 1, c=9))))

manual = inspect.Signature([inspect.Parameter("a", inspect.Parameter.POSITIONAL_OR_KEYWORD)])
print(str(manual), list(manual.parameters))
`)
}

// TestMappingProxyAndIteratorParity covers the native mappingproxy
// (wrapping an OrderedDict) and iterator __next__ attribute access.
func TestMappingProxyAndIteratorParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import types
from collections import OrderedDict

mp = types.MappingProxyType(OrderedDict([("a", 1), ("b", 2)]))
print(repr(dict(mp)), len(mp), mp["a"], repr(list(mp)), mp.get("b"), "a" in mp)
print(mp == {"a": 1, "b": 2}, {"a": 1, "b": 2} == mp, mp != {"a": 1})
print(repr(sorted(mp.keys())), repr(sorted(mp.values())), repr([tuple(p) for p in sorted(mp.items())]))
print(type(mp).__name__)

it = iter(["x", "y"])
print(it.__next__(), it.__next__())
try:
    it.__next__()
except StopIteration:
    print("stop ok")
`)
}

// TestSourceInspectionParity covers getsourcelines/getsource/getblock
// on decorated functions and nested classes through inspect.py.
func TestSourceInspectionParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import inspect
import os

src_path = "/tmp/fython_cvm_parity_src.py"
src_text = (
    "import functools\n"
    "\n"
    "\n"
    "def deco(fn):\n"
    "    @functools.wraps(fn)\n"
    "    def inner(*a, **k):\n"
    "        return fn(*a, **k)\n"
    "    return inner\n"
    "\n"
    "\n"
    "@deco\n"
    "def decorated(x):\n"
    "    y = x + 1\n"
    "\n"
    "    return y\n"
    "\n"
    "\n"
    "class Outer:\n"
    "    class Inner:\n"
    "        def method(self, v):\n"
    "            return v * 2\n"
)
with open(src_path, "w") as fh:
    fh.write(src_text)
import sys
sys.path.insert(0, "/tmp")
import fython_cvm_parity_src as mod

d_lines, d_lnum = inspect.getsourcelines(mod.decorated)
print(d_lnum, repr(d_lines))
i_lines, i_lnum = inspect.getsourcelines(mod.Outer.Inner)
print(i_lnum, repr(i_lines))
print(repr(inspect.getblock(["@deco\n", "def f():\n", "    x = 1\n", "    return x\n", "z = 3\n"])))
os.unlink(src_path)
`)
}

// TestStep15CodecErrors covers decode/encode error-handler parity
// (ignore/replace/backslashreplace/surrogateescape/xmlcharrefreplace),
// unicode_escape round-trips, and lazy unknown-handler LookupError.
func TestStep15CodecErrors(t *testing.T) {
	runParityCase(t, `
data = "héllo→".encode("utf-8")
print(data.decode("ascii", "ignore"), data.decode("ascii", "replace"))
print(b"\xc3\xb4".decode("ascii", "backslashreplace"))
print(b"a\xffb".decode("utf-8", "backslashreplace"))
print("héllo→".encode("ascii", "ignore").decode(), "héllo→".encode("ascii", "replace").decode())
print("héllo→".encode("ascii", "backslashreplace").decode())
print("héllo→".encode("latin-1", "xmlcharrefreplace").decode("latin-1"))
print("héllo→\n".encode("unicode_escape").decode())
print(rb"h\xe9llo\n".decode("unicode_escape"))
print("x".encode("utf-8", "bogus").decode(), b"x".decode("utf-8", "bogus"))
try:
    "é".encode("ascii", "bogus")
except LookupError:
    print("lookup lazy encode")
try:
    b"\xe9".decode("ascii", "bogus")
except LookupError:
    print("lookup lazy decode")
b = b"\xff\xfeabc"
print(b.decode("utf-8", "surrogateescape").encode("utf-8", "surrogateescape") == b)
print(str(b"h\xe9", "ascii", "ignore"))
try:
    "é".encode("ascii")
except UnicodeEncodeError:
    print("encode strict")
try:
    b"\xe9".decode("ascii")
except UnicodeDecodeError:
    print("decode strict")
print(b"\x01\x02\x03\x04\x05".hex(":", 2), b"\x01\x02\x03\x04\x05".hex(":", -2))
print(b"  ab  ".strip().decode(), b"xxabxx".strip(b"x").decode(), b"abc".removeprefix(b"ab").decode(), b"abc".removesuffix(b"bc").decode())
`)
}

// TestStep15DefaultdictIdentity covers native defaultdict container
// identity and Counter counting through the Python _count_elements path.
func TestStep15DefaultdictIdentity(t *testing.T) {
	runParityCase(t, `
from collections import defaultdict, Counter
d = defaultdict(list)
d["a"].append(1)
d["a"].append(2)
print(",".join(k + "=" + ",".join(map(str, v)) for k, v in sorted(d.items())), d["a"] is d["a"])
lst = [9]
d["b"] = lst
print(d["b"] is lst)
print(type(d).__name__, isinstance(d, dict))
c = Counter(["a", "b", "a"])
print(",".join(k + "=" + str(v) for k, v in sorted(c.items())), c.total())
c.update(["x", "x"])
print(",".join(k + "=" + str(v) for k, v in sorted(c.items())))
print(",".join(k + "=" + str(v) for k, v in sorted(Counter({"a": 2}).items())), ",".join(k + "=" + str(v) for k, v in sorted(Counter(a=4, b=2).items())))
`)
}

// TestStep15SubclassConstruction covers list/str subclass construction
// with iterables and super().__getitem__/__add__/__mul__/__mod__ delegation.
func TestStep15SubclassConstruction(t *testing.T) {
	runParityCase(t, `
class TL(list):
    def __getitem__(self, i):
        return super().__getitem__(i)
t = TL([10, 20, 30])
print(t[1], list(t[0:2]), list.__getitem__(t, 2))
class MS(str):
    def __getitem__(self, i):
        return super().__getitem__(i)
    def __add__(self, o):
        return super().__add__(o)
    def __mul__(self, n):
        return super().__mul__(n)
    def __mod__(self, a):
        return super().__mod__(a)
m = MS("a")
print(m[0], m.__add__("b"), m.__mul__(3), MS("%s=%d") % ("x", 3))
print(MS("a") == MS("a"), MS("a") == "a", [MS("a")] == [MS("a")])
class T(tuple):
    def __getitem__(self, i):
        return super().__getitem__(i)
print(T((1, 2))[0], type(T((1, 2))[0:1]).__name__, list(T((1, 2))[0:1]))
print(str(max(MS("a"), MS("b"))), [str(x) for x in sorted([MS("b"), MS("a")])])
import functools
@functools.total_ordering
class V:
    def __init__(self, x):
        self.x = x
    def __lt__(self, o):
        return self.x < o.x
    def __eq__(self, o):
        return isinstance(o, V) and self.x == o.x
    __hash__ = object.__hash__
print(max(V(1), V(2)).x, min(V(1), V(2)).x, [v.x for v in sorted([V(2), V(1)])])
class W:
    def __invert__(self):
        return 42
print(~W())
`)
}

// TestStep15DictHashEqDispatch covers Python-level __hash__/__eq__ for
// plain-class dict keys (pathlib.Path) and set membership.
func TestStep15DictHashEqDispatch(t *testing.T) {
	runParityCase(t, `
from pathlib import Path
a = Path("/tmp/x/tests")
b = Path("/tmp/x") / "tests"
d = {a: 1}
print(d.pop(b, "MISS"))
s = {a, Path("/tmp/y")}
print(b in s, a in s, len(s))
class K:
    def __init__(self, v):
        self.v = v
    def __hash__(self):
        return hash(self.v)
    def __eq__(self, o):
        return isinstance(o, K) and self.v == o.v
    def __repr__(self):
        return "K(%r)" % (self.v,)
kd = {K(1): "one"}
print(kd.get(K(1)), K(1) in kd, len({K(1), K(1), K(2)}))
print(hash(K(5)) == hash(5))
`)
}

// TestStep15SeqEqDispatch covers Python-level __eq__ dispatch inside
// container comparisons: tuple/list equality (including nested),
// membership, index/count/remove, and dict value equality.
func TestStep15SeqEqDispatch(t *testing.T) {
	runParityCase(t, `
class K:
    def __init__(self, v):
        self.v = v
    def __hash__(self):
        return hash(self.v)
    def __eq__(self, o):
        return isinstance(o, K) and self.v == o.v
a, b = K(1), K(1)
print((a,) == (b,), (a,) != (b,), [a] == [b], ((a,),) == ((b,),))
print(a in [b], a in (b,), a not in (b,))
print([a, K(2)].index(b), [a, b].count(a), (a, b).count(b))
lst = [a]
lst.remove(b)
print(lst)
print({1: a} == {1: b}, {1: a} != {1: b})
print(a in {1: b}.values())
print((a,) < (b,), (a,) <= (b,), [a] <= [b])
print(("x",) == ("x",), ["x"] == ["x"], {"k": 1} == {"k": 1})
`)
}

// TestStep15NestedEqDispatch covers nested safe-call dunder dispatch:
// an __eq__ that itself compares containers of instances with custom
// __eq__/__hash__ must work through dict/set lookups too.
func TestStep15NestedEqDispatch(t *testing.T) {
	runParityCase(t, `
class LB:
    __slots__ = ("version", "inclusive")
    def __init__(self, v, i):
        self.version = v
        self.inclusive = i
    def __eq__(self, o):
        return isinstance(o, LB) and self.version == o.version and self.inclusive == o.inclusive
    def __hash__(self):
        return hash((self.version, self.inclusive))
class VR:
    __slots__ = ("bounds", "admit")
    def __init__(self, b):
        self.bounds = b
        self.admit = frozenset()
    def __eq__(self, o):
        return isinstance(o, VR) and self.bounds == o.bounds and self.admit == o.admit
    def __hash__(self):
        return hash((self.bounds, self.admit))
a = VR(((LB(1, False), None),))
b = VR(((LB(1, False), None),))
print(a == b, hash(a) == hash(b), a in {b}, {b: 1}.get(a))
print(hash((a,)) == hash((b,)), {(a,): 1}.get((b,)))
`)
}

// TestStep15SumReversedFullmatch covers generic sum() operand handling
// (list/tuple concatenation, str/bytes rejection messages), reversed()
// over list subclasses and __reversed__ types, and regex fullmatch
// alternation retry across top-level alternatives.
func TestStep15SumReversedFullmatch(t *testing.T) {
	runParityCase(t, `
print(sum(([1], [2]), []))
print(list(sum([(1,), (2,)], ())))
class T(list):
    pass
print(list(reversed(T([1, 2, 3]))))
class R:
    def __reversed__(self):
        return iter([9, 8])
print(list(reversed(R())))
import re
for pat, s in [("a|ab", "ab"), ("[a-z]+", "abc"), ("a|b", "b"),
               ("[a-z]|[a-z][a-z]*[a-z]", "abc"), ("x*", ""), ("a+", "aaa")]:
    p = re.compile(pat)
    print(pat, s, p.fullmatch(s) is not None)
for expr in ["sum(['a', 'b'], '')", "sum([b'a'], b'')"]:
    try:
        eval(expr)
        print(expr, "-> no error")
    except TypeError as e:
        print(expr, "->", type(e).__name__, e.args[0])
try:
    sum([1, "a"])
    print("generic -> no error")
except TypeError as e:
    print("generic ->", type(e).__name__)
`)
}

// TestStep15DatetimePickleAndBytesOps covers datetime/date/time/timedelta
// pickle and deepcopy round trips (packed-state reconstruction), bytes
// split family operations, bytearray mutators, and bytes.fromhex.
func TestStep15DatetimePickleAndBytesOps(t *testing.T) {
	runParityCase(t, `
import copy, pickle
from datetime import datetime, date, time, timedelta, timezone
vals = [datetime(2025, 1, 25, 11, 30, 10, 164985, tzinfo=timezone.utc),
        date(2024, 2, 29), time(23, 59, 58, 123, tzinfo=timezone.utc),
        timedelta(days=3, seconds=61, microseconds=7),
        timezone.utc, timezone(timedelta(hours=-5), "EST")]
for v in vals:
    c = copy.deepcopy(v)
    p = pickle.loads(pickle.dumps(v))
    print(type(v).__name__, c == v, str(c) == str(v), p == v, str(p) == str(v))
print([x.decode() for x in b"a,b,c".split(b",")])
print([x.decode() for x in b"a b  c".split()])
print([x.decode() for x in b"a,b,c".rsplit(b",", 1)])
print("-".join(x.decode() for x in b"a,b,c".partition(b",")))
print([x.decode() for x in b"a\nb\r\nc\rd".splitlines()])
print([len(x) for x in b"a\nb\n".splitlines(True)])
print(bytes.fromhex("00ff7f").hex(), bytes.fromhex("00 ff 7f").hex())
b = bytearray(b"ab")
b.append(99)
b.extend(b"xy")
b.extend([33])
b.insert(0, 65)
print(bytes(b).decode(), b.pop())
b.remove(65)
b.reverse()
print(bytes(b).decode())
b += b"zz"
b *= 2
print(bytes(b).decode())
b.clear()
print(len(b))
`)
}

// TestStep15ExceptionHelpers covers exception context hygiene (no leak
// across handled exceptions), with_traceback, add_note/__notes__,
// code.replace, and slice attributes.
func TestStep15ExceptionHelpers(t *testing.T) {
	runParityCase(t, `
def f():
    try:
        raise AttributeError("m")
    except AttributeError:
        raise ValueError("unsupported")
for _ in range(2):
    try:
        f()
    except ValueError:
        pass
try:
    raise KeyError("y")
except KeyError as e:
    print("ctx:", e.__context__)
e = ValueError("x")
print(e.with_traceback(None) is e, e.__traceback__)
e.add_note("note1")
print(e.__notes__)
class MyExc(Exception):
    pass
m = MyExc("y")
print(m.with_traceback(None) is m)
m.add_note("n2")
print(m.__notes__)
def g():
    return 1
c = g.__code__.replace(co_name="renamed")
print(c.co_name, c.co_qualname, g.__code__.co_name)
s = slice(1, 9, 2)
print(s.start, s.stop, s.step, list(s.indices(10)))
print(list(slice(None).indices(5)), list(slice(None, None, -1).indices(5)))
try:
    raise ValueError("z")
except ValueError as e2:
    print("ctx2:", e2.__context__)
`)
}

// TestStep15Complex covers the native complex type: construction (incl.
// string form), repr, arithmetic, real/imag, conjugate, abs, bool, eq.
func TestStep15Complex(t *testing.T) {
	runParityCase(t, `
z = complex(1, 2)
print(str(z), repr(z), z.real == 1.0, z.imag == 2.0, str(z.conjugate()))
print(str(z + 1), str(z * 2), str(2 * z), str(z - 1), str(z / 2))
print(str(-z), str(+z), abs(z))
print(z == complex(1, 2), z == 1, complex(1, 0) == 1.0)
print(bool(complex(0, 0)), bool(z), bool(complex(0, 1)))
print(str(complex("1+2j")), str(complex("2j")), str(complex("1-2j")), str(complex(3)), str(complex()))
print(str(complex(real=3, imag=4)))
w = 1j
print(str(w), w.real == 0.0, w.imag == 1.0, str(w * w))
print(str((1 + 2j) * (3 + 4j)), str((1 + 2j) / (3 + 4j)))
`)
}

// TestStep15SysEncodingAndNamespace covers cold pure-C sys encoding
// helpers and the native SimpleNamespace type (incl. subclass kwargs).
func TestStep15SysEncodingAndNamespace(t *testing.T) {
	runParityCase(t, `
import sys
print(sys.getdefaultencoding(), sys.getfilesystemencoding(), sys._is_gil_enabled())
import types
ns = types.SimpleNamespace(x=1, y=2)
print(",".join(k + "=" + str(v) for k, v in sorted(vars(ns).items())), ns == types.SimpleNamespace(x=1, y=2))
class M(types.SimpleNamespace):
    module: str
    attr: str
mm = M(module="foo", attr="bar")
print(",".join(k + "=" + str(v) for k, v in sorted(vars(mm).items())), mm.module, mm.attr)
print(isinstance(ns, types.SimpleNamespace))
`)
}
