//go:build cvm && cgo

package cvm_test

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/cvm"
	"github.com/servusdei2018/fython/pkg/vm"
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
	if n := v.JitLiveArenas(); n != 0 {
		t.Fatalf("JitLiveArenas after Close = %d, want 0", n)
	}
}

// TestModuleMakeSpecBorrowedRefs covers lazy __spec__ construction: the
// machinery module and the target module's __file__/__path__ values are
// borrowed from dicts during construction and must stay alive afterwards.
func TestModuleMakeSpecBorrowedRefs(t *testing.T) {
	runParityCaseNoLeak(t, `
import importlib.machinery
import sys
import types
m = types.ModuleType("fakemod")
m.__file__ = "/tmp/fakemod.py"
m.__path__ = []
try:
    _ = m.__spec__
except AttributeError:
    pass
print(sys.modules["importlib.machinery"].SourceFileLoader.__name__)
print(m.__file__, m.__path__)
print("ok")
`)
}

// TestDottedImportTeardown covers VM destroy after a dotted import: the
// child module is owned by both sys.modules and the parent package dict,
// and teardown must settle to zero live objects.
func TestDottedImportTeardown(t *testing.T) {
	runParityCaseNoLeak(t, `
import importlib.machinery
import json.decoder
print(importlib.machinery.SourceFileLoader.__name__)
print(json.decoder.JSONDecoder.__name__)
print("ok")
`)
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

// TestStep15BExceptionOwnership covers exception-context ownership across
// frame exits without per-call snapshots: return-from-except, nested calls
// inside except blocks, generator yield/yield-from inside except (detach
// on suspend, reattach on resume at a possibly different depth), close of
// a generator suspended in except, and repeated frame-slot reuse after
// unwinding.
func TestStep15BExceptionOwnership(t *testing.T) {
	runParityCase(t, `
def ret_in_except():
    try:
        raise ValueError("in")
    except ValueError:
        return "ret"
print(ret_in_except())
try:
    raise KeyError("after")
except KeyError as e:
    print("ctx:", e.__context__)
def inner():
    try:
        raise TypeError("t")
    except TypeError:
        raise RuntimeError("r")
try:
    raise ValueError("outer")
except ValueError:
    try:
        inner()
    except RuntimeError as e:
        print(type(e).__name__, type(e.__context__).__name__ if e.__context__ else None)
    try:
        raise
    except ValueError:
        print("bare ValueError")
def gen():
    try:
        raise ValueError("g")
    except ValueError:
        yield 1
        try:
            raise
        except ValueError:
            yield 2
        yield 3
g = gen()
print(next(g))
def plain():
    try:
        raise KeyError("p")
    except KeyError:
        return "plain-ok"
print(plain())
print(next(g))
print(next(g))
try:
    next(g)
except StopIteration:
    print("done")
def sub():
    try:
        raise ValueError("s")
    except ValueError:
        yield 10
        yield 11
def outer():
    try:
        raise KeyError("o")
    except KeyError:
        yield from sub()
        yield 12
o = outer()
print(next(o))
o.close()
print("closed")
def boom(n):
    try:
        raise ValueError(str(n))
    except ValueError:
        if n == 0:
            raise RuntimeError("deep")
        return boom(n - 1)
for i in range(3):
    try:
        boom(2)
    except RuntimeError as e:
        print("caught", e.__context__ is not None)
try:
    raise IndexError("z")
except IndexError as e:
    print("final ctx", e.__context__)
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

// TestStep16ProxyExceptions covers Go-host proxy exception types
// (struct.error): except matching in both directions, raising the proxy
// class and instances, and generator throw with a proxy exception.
func TestStep16ProxyExceptions(t *testing.T) {
	runParityCaseNoLeak(t, `
import struct
try:
    struct.pack("b", 1000)
    print("no-raise")
except struct.error:
    print("caught-struct")
try:
    try:
        struct.pack("b", 1000)
    except Exception as e:
        print("isinstance-struct", isinstance(e, struct.error), isinstance(e, Exception))
except BaseException:
    print("outer")
try:
    raise struct.error
except struct.error:
    print("raise-class-caught")
def gen():
    try:
        yield 1
    except struct.error:
        yield 2
g = gen()
next(g)
print("gen-throw", g.throw(struct.error("x")))
print("issubclass", issubclass(struct.error, BaseException))
`)
}

// TestStep16IsinstanceClassSpoof covers the slow-path __class__ fallback
// in isinstance for proxy-style objects.
func TestStep16IsinstanceClassSpoof(t *testing.T) {
	runParityCaseNoLeak(t, `
class Spoof:
    @property
    def __class__(self):
        return int
s = Spoof()
print(isinstance(s, int), isinstance(s, str), isinstance(s, Spoof))
print(isinstance(42, int), isinstance("x", str))
`)
}

// TestStep16FrameLocals covers locals()/vars()/dir() materialization in
// function, method, class-body, and module scopes.
func TestStep16FrameLocals(t *testing.T) {
	runParityCaseNoLeak(t, `
def f(self, x=1):
    y = 2
    a = sorted(locals().keys())
    b = sorted(vars().keys())
    print(a)
    print(b)
f(object())
class C:
    a = 1
    here = sorted(locals().keys())
print("a" in C.here, "here" in C.here)
mod_locals = locals()
print("f" in mod_locals, "C" in mod_locals)
def g():
    z = 9
    print("z" in dir(), "g" in dir())
g()
`)
}

// TestStep16DictMissingBound covers __missing__ dispatch through bound
// dict.__getitem__ (subscript, direct call, map) and defaultdict.
func TestStep16DictMissingBound(t *testing.T) {
	runParityCaseNoLeak(t, `
class D(dict):
    def __missing__(self, k):
        v = k * 10
        self[k] = v
        return v
d = D()
print(d[3], d.__getitem__(4), list(map(d.__getitem__, [5, 6])), d.get(99, -1))
from collections import defaultdict
dd = defaultdict(int)
print(dd.__getitem__("x"), dd["y"])
`)
}

// TestStep16IntFloatConversion covers int(float) overflow semantics:
// inf/nan errors and exact big-float conversion.
func TestStep16IntFloatConversion(t *testing.T) {
	runParityCaseNoLeak(t, `
for expr in ("float('inf')", "float('-inf')", "float('nan')"):
    try:
        int(eval(expr))
        print(expr, "no-raise")
    except BaseException as e:
        print(expr, type(e).__name__)
print(int(1e30))
print(int(-1e30))
print(int(3.99), int(-3.99))
`)
}

// TestStep16FormatMap covers str.format_map against dicts and
// defaultdicts (missing-key __missing__ participation).
func TestStep16FormatMap(t *testing.T) {
	runParityCaseNoLeak(t, `
print("{a} and {b[x]}".format_map({"a": 1, "b": {"x": 2}}))
import types as _types
print("{b.x}".format_map({"b": _types.SimpleNamespace(x=3)}))
try:
    "{missing}".format_map({})
except KeyError:
    print("key-error")
from collections import defaultdict
print("{k}".format_map(defaultdict(lambda: "DEF")))
print("{{literal}}".format_map({}))
`)
}

// TestStep16UnaryNotDunderBool covers `not` dispatching __bool__/__len__
// (including exceptions raised by __bool__).
func TestStep16UnaryNotDunderBool(t *testing.T) {
	runParityCaseNoLeak(t, `
class F:
    def __bool__(self):
        return False
class Z:
    def __len__(self):
        return 0
class Boom:
    def __bool__(self):
        raise ValueError("boom")
print(not F(), not Z(), not not F())
try:
    not Boom()
    print("no-raise")
except ValueError:
    print("boom-caught")
`)
}

// TestStep17GenReturnChannel covers the zero-StopIteration return
// channel: yield-from delegation values, direct send()/next()
// StopIteration.value, throw-into-subgenerator returns, and coroutine
// await results.
func TestStep17GenReturnChannel(t *testing.T) {
	runParityCaseNoLeak(t, `
def sub():
    yield 1
    yield 2
    return 99
def outer():
    r = yield from sub()
    yield r
    return r + 1
o = outer()
print(next(o), next(o), next(o))
try:
    next(o)
except StopIteration:
    print("stop")
g = sub()
print(next(g))
try:
    g.send(5)
    print(next(g))
except StopIteration:
    print("send-stop")
def sub2():
    try:
        yield 10
    except ValueError:
        return 55
    return 66
def outer2():
    r = yield from sub2()
    yield r
code = None
o2 = outer2()
print(next(o2))
print("throw-yield", o2.throw(ValueError))
try:
    next(o2)
except StopIteration as e:
    print("throw-stop", e.value)
async def coro():
    return 123
c = coro()
try:
    c.send(None)
except StopIteration as e:
    print("coro-stop", e.value)
import asyncio
async def main():
    print("awaited", await coro())
asyncio.run(main())
`)
}

// TestStep17QuickenedBuiltins covers the CALL_LEN / CALL_ISINSTANCE
// quickened handlers and the type(x) fast limb: plain-container lens,
// ASCII/non-ASCII strings, exact-type isinstance, ABCMeta dispatch
// falling back cold, and shadowed builtin globals dequickening.
func TestStep17QuickenedBuiltins(t *testing.T) {
	runParityCaseNoLeak(t, `
print(len([1, 2, 3]), len((1, 2)), len({"a": 1}), len({1, 2}), len(b"abc"), len("héllo"), len("abcd"))
print(len("héllo") == 5, len("") == 0)
for _ in range(3):
    print(len([0] * 4), isinstance(1, int), isinstance("s", str), isinstance(1, str))
class Sub(int):
    pass
print(isinstance(Sub(1), int), isinstance(Sub(1), Sub))
print(type(1) is int, type("s") is str, type([1]) is list, type(None) is type(None))
try:
    type()
except TypeError:
    print("type0")
from abc import ABC, abstractmethod
class Shape(ABC):
    @abstractmethod
    def area(self):
        pass
class Square(Shape):
    def area(self):
        return 1
print(isinstance(Square(), Shape), isinstance(1, Shape))
print(isinstance(1, (str, int)), isinstance(1.5, (str, int)))
real_len = len
try:
    print(len({"x": 1}))
finally:
    len = lambda v: 999
print(len([1, 2]))
len = real_len
print(len([1, 2]))
`)
}

// TestStep16BoundMethodAttrs covers attribute forwarding from bound
// methods to the underlying function.
func TestStep16BoundMethodAttrs(t *testing.T) {
	runParityCaseNoLeak(t, `
class Svc:
    def method(self):
        return 7
Svc.method.custom = 99
s = Svc()
print(s.method.custom, s.method.__name__, s.method())
def f():
    return 1
f.jinja_pass_arg = "CTX"
class Holder:
    pass
h = Holder()
h.cb = f
print(h.cb.jinja_pass_arg, h.cb())
`)
}

// TestStep16WeakrefKeys covers weakref hash/equality delegation to the
// referent (dict/tuple key stability across distinct weakref objects).
func TestStep16WeakrefKeys(t *testing.T) {
	runParityCaseNoLeak(t, `
import weakref
class Obj:
    pass
o = Obj()
w1 = weakref.ref(o)
w2 = weakref.ref(o)
print(w1 == w2, hash(w1) == hash(w2) == hash(o))
print({(w1, "a"): 1}[(w2, "a")])
print((w1, "a") == (w2, "a"))
class EqObj:
    def __hash__(self):
        return 42
    def __eq__(self, other):
        return isinstance(other, EqObj)
e = EqObj()
print({(weakref.ref(e), "x"): 7}[(weakref.ref(e), "x")])
`)
}

// TestStep16TextIOSeek covers TextIOWrapper seek/tell/truncate/seekable
// delegation to the binary buffer, including Python subclasses.
func TestStep16TextIOSeek(t *testing.T) {
	runParityCaseNoLeak(t, `
import io, tempfile
f = io.TextIOWrapper(io.BytesIO(), encoding="utf-8", write_through=True)
f.write("hello")
print(f.tell(), f.seekable())
f.seek(0)
print(f.read())
f.truncate(2)
f.seek(0)
print(repr(f.read()))
class MyText(io.TextIOWrapper):
    pass
g = MyText(io.BytesIO(), encoding="utf-8", write_through=True)
g.write("data")
g.seek(0)
print(g.read())
raw = tempfile.TemporaryFile(buffering=0)
enc = io.TextIOWrapper(raw, encoding="utf-8", errors="replace", newline="", write_through=True)
enc.write("payload")
enc.seek(0)
print(enc.read())
print(len(enc.readlines()))
`)
}

// TestStep16ModuleSpec covers __spec__/__loader__ population on
// pure-Python modules loaded from disk.
func TestStep16ModuleSpec(t *testing.T) {
	runParityCaseNoLeak(t, `
import os, sys
path = "/tmp/fython_cvm_spec_src.py"
with open(path, "w") as fh:
    fh.write("VALUE = 42\n")
sys.path.insert(0, "/tmp")
import fython_cvm_spec_src as mod
print(mod.VALUE)
print(mod.__spec__ is not None, mod.__spec__.name == "fython_cvm_spec_src")
print(mod.__spec__.origin == path)
print(mod.__loader__ is not None, len(mod.__loader__.get_data(path)) > 0)
print(mod.__spec__.submodule_search_locations)
os.unlink(path)
`)
}

// TestStep16SysModulesNone covers the halted-import error when
// sys.modules[name] is None.
func TestStep16SysModulesNone(t *testing.T) {
	runParityCaseNoLeak(t, `
import sys
sys.modules["definitely_missing_mod_xyz"] = None
try:
    import definitely_missing_mod_xyz
    print("no-raise")
except ModuleNotFoundError:
    print("halted")
del sys.modules["definitely_missing_mod_xyz"]
`)
}

// TestStep16UnicodeIdentifiers covers str.isidentifier and the sre \w
// category on astral and Mongolian/letterlike codepoints.
func TestStep16UnicodeIdentifiers(t *testing.T) {
	runParityCaseNoLeak(t, `
import re
cases = ["foo", "föö", "き", "_", "1a", "a-", "🐍a", "a🐍", "·", "a·", "ª", "℘", "℮", "᠅", "᠆", "‛", "a‛", "\u1885", "\u1886", "a\u1885"]
for s in cases:
    print(repr(s), s.isidentifier(), re.match(r"[^\W\d]\w*", s) is not None)
print(bool(re.match(r"\w", "🐍")), bool(re.match(r"\w", "·")), bool(re.match(r"\w", "℘")))
`)
}

// TestStep16MiscColdPaths covers math.isclose intercept,
// object.__getattribute__ raw semantics, struct_time slicing, and the
// native code type exposed as types.CodeType.
func TestStep16MiscColdPaths(t *testing.T) {
	runParityCaseNoLeak(t, `
import math, time, types
print(math.isclose(1.0, 1.0), math.isclose(1.0, 1.1), math.isclose(0.0, 0.0, abs_tol=0.1))
class A:
    def __getattribute__(self, name):
        if name == "x":
            return object.__getattribute__(self, "_x")
        return object.__getattribute__(self, name)
a = A()
object.__setattr__(a, "_x", 42)
object.__setattr__(a, "y", 7)
print(a.x, a.y)
lt = time.localtime()
print(len(lt[:6]), lt[0] == lt[:6][0], tuple(lt)[:1] == lt[:1])
def f():
    pass
print(type(f.__code__) is types.CodeType, isinstance(f.__code__, types.CodeType))
print(isinstance(42, types.CodeType), isinstance(f, types.FunctionType))
`)
}

// TestStep21QuickenedBuiltins covers getattr/hasattr hit, miss, property,
// data-descriptor and custom-__getattr__ semantics, shadowing, and the
// str/int cold limbs in cvm_op_call_cold.
func TestStep21QuickenedBuiltins(t *testing.T) {
	runParityCaseNoLeak(t, `
class P:
    def __init__(self):
        self.alpha = 1
        self.beta = 2
    @property
    def prop(self):
        return 42
    def meth(self):
        return 7
class DataDesc:
    def __get__(self, obj, t=None):
        return 99
    def __set__(self, obj, v):
        pass
class Q:
    d = DataDesc()
    plain = 5
    def __init__(self):
        self.d = 1
class Custom:
    def __getattribute__(self, name):
        if name == "alpha":
            return 111
        return object.__getattribute__(self, name)
    def __getattr__(self, name):
        return 222
    def __init__(self):
        self.alpha = 1
class GA:
    def __getattr__(self, name):
        return "ga:" + name
p = P(); q = Q(); c = Custom(); g = GA()
for _ in range(3):
    print(getattr(p, "alpha"), getattr(p, "prop"), getattr(p, "meth")(), hasattr(p, "alpha"), hasattr(p, "nope"), getattr(p, "nope", -1))
    print(getattr(q, "d"), q.plain, hasattr(q, "d"))
    print(getattr(c, "alpha"), getattr(c, "zzz"), hasattr(c, "zzz"))
    print(getattr(g, "anything"), hasattr(g, "anything"))
real_getattr = getattr
print(getattr(p, "alpha"))
getattr = lambda o, n, d=None: "shadow:" + n
print(getattr(p, "alpha"))
getattr = real_getattr
print(getattr(p, "alpha"))
print(getattr("abc", "upper")(), hasattr("abc", "upper"))
print(hasattr(1, "nope"), getattr(None, "x", "d"))
class S:
    __slots__ = ("x",)
    def __init__(self):
        self.x = 3
s = S()
print(getattr(s, "x"), hasattr(s, "y"), getattr(s, "y", 9))
print(str(123), str(-456))
x = "hello"
print(str(x) is x, int("123"), int("-9223372036854775808"), int("  +1_000\t"), int(7))
print(int("9223372036854775807"))
for bad in ["", " ", "+", "12a"]:
    try:
        int(bad)
        print(bad, "no-error")
    except ValueError:
        print("ValueError")
class SS(str):
    pass
class II(int):
    pass
print(type(str(SS("x"))) is str, int(II(5)), type(int(II(5))) is int)
`)
}

// TestStep22GeneratorFinalize covers suspended-generator finalization on
// refcount drop: loop break, nested yield-from, exception unwinding past
// the loop (outer exception must survive a raising finally), and
// contextmanager early exit.
func TestStep22GeneratorFinalize(t *testing.T) {
	runParityCaseNoLeak(t, `
out = []
def gen():
    try:
        yield 1
        yield 2
    finally:
        out.append("FIN")
for x in gen():
    break
print(out)

def inner():
    try:
        yield 1
        yield 2
    finally:
        out.append("INNER")
def outer():
    try:
        yield from inner()
    finally:
        out.append("OUTER")
for x in outer():
    break
print(out)

out2 = []
def gen2():
    try:
        yield 1
        yield 2
    finally:
        out2.append("FIN2")
try:
    for x in gen2():
        raise ValueError("boom")
except ValueError as e:
    print("caught", e.args[0], out2)

def gen3():
    try:
        yield 1
    finally:
        raise RuntimeError("from finally")
try:
    for x in gen3():
        raise KeyError("outer")
except KeyError as e:
    print("caught key", e.args[0])

from contextlib import contextmanager
out3 = []
@contextmanager
def cm():
    try:
        yield 1
    finally:
        out3.append("CMFIN")
c = cm()
c.__enter__()
del c
print(out3)

@contextmanager
def cm2():
    try:
        yield 1
    finally:
        out3.append("CM2FIN")
with cm2():
    pass
print(out3)
`)
}

// TestStep22LargeTuple covers tuple lengths past the old 16-bit ceiling:
// construction from range, indexing at the boundary, negative index,
// equality, and slicing.
func TestStep22LargeTuple(t *testing.T) {
	runParityCaseNoLeak(t, `
t = tuple(range(70000))
print(len(t), t[0], t[65535], t[65536], t[-1])
print(t == tuple(range(70000)), t != tuple(range(69999)))
sl = t[65535:65538]
print(len(t[60000:70000]), sl[0], sl[1], sl[2], type(sl) is tuple)
print(len(t + t), (t + t)[70000], len(t * 2))
print(t[0], t[1], t[-2], t[-1], type(t[:2]) is tuple)
big = tuple(range(65535))
print(len(big), big[-1])
`)
}

// TestStep21SreFastPaths covers the ASCII charset bitmap, memchr literal
// prefix scan, and cp<128 unicode-category bit tests against CPython,
// including non-ASCII fallback and bytes subjects.
func TestStep21SreFastPaths(t *testing.T) {
	runParityCaseNoLeak(t, `
import re
print(re.search(r"result = \(x \* \d+\)", "xx result = (x * 42) yy").group(0))
print(re.compile(r"result").search("xxresult result", 5).start())
print(re.compile(r"result").search("xxresult", 0, 5))
print(re.findall(r"\b\w+\b", "héllo wörld_1"))
print(re.findall(r"[a-z]+", "ABCdef123ghi"))
print([ord(c) for c in re.findall(r"\s", "a\x1cb c\t")])
print(re.findall(r"\d+", "a١٢3b45"))
print(re.search(r"RESULT", "xx result", re.I).group(0))
print(re.search(r"result", "xx RESULT", re.I).group(0))
print(list(re.search(rb"\xff\xfeabc", b"\x00\xff\xfeabc").group(0)))
print([list(x) for x in re.findall(rb"\w+", b"cafe_1 na\xc3\xafve")])
print(re.compile(r"func_\d+").search("x" * 100 + "func_99y", 10).group(0))
print(re.compile(r"func_\d+").search("x" * 100 + "func_99y", 0, 50))
print(re.findall(r"[^\w\s]", "héllo, wörld!"))
print(re.fullmatch(r"[a-z_][a-z0-9_]*", "ok_name1") is not None)
print(re.match(r"\w+", "café").group(0))
`)
}

// TestStep23DirectFycLoader covers warm .fyc v14 cache hits through the
// direct C decoder: a cache file compiled from different source than the
// .py on disk (but with a matching header) must win, proving the import
// consumed the cache; corrupt, stale, and empty cache files must fall
// back to compiling the .py source. The module exercises nested code
// objects, closures, tuples, frozensets, bytes, floats, and exception
// tables so the direct decode is checked against real compiler output.
func TestStep23DirectFycLoader(t *testing.T) {
	pySrc := "RESULT = 'from-py'\n"
	altSrc := `
def _calc(x=6):
    total = x * 7
    def _inner(y):
        return total + y
    return _inner(0)

_pair = (1, "two", 3.5, b"raw")
_frozen = frozenset({10, 20})
RESULT = 'from-fyc'
RESULT2 = _calc()
RESULT3 = (_pair[1], 20 in _frozen, len(_pair[2].__repr__()) > 0)
try:
    raise ValueError("boom")
except ValueError:
    RESULT4 = "caught"
_long = "a-long-constant-string-value-beyond-inline-capacity"
`
	writeModule := func(t *testing.T, fycContents []byte, mtimeDelta int64) string {
		t.Helper()
		dir := t.TempDir()
		pyPath := filepath.Join(dir, "fycmod.py")
		if err := os.WriteFile(pyPath, []byte(pySrc), 0o644); err != nil {
			t.Fatalf("write py: %v", err)
		}
		info, err := os.Stat(pyPath)
		if err != nil {
			t.Fatalf("stat py: %v", err)
		}
		cacheDir := filepath.Join(dir, "__pycache__")
		if err := os.MkdirAll(cacheDir, 0o755); err != nil {
			t.Fatalf("mkdir cache: %v", err)
		}
		if fycContents != nil {
			if err := os.WriteFile(filepath.Join(cacheDir, "fycmod.fyc"), fycContents, 0o644); err != nil {
				t.Fatalf("write fyc: %v", err)
			}
			return dir
		}
		co, err := compiler.CompileSource([]byte(altSrc))
		if err != nil {
			t.Fatalf("compile alt source: %v", err)
		}
		fycPath := filepath.Join(cacheDir, "fycmod.fyc")
		srcHash := vm.ComputeSourceHash([]byte(pySrc))
		if err := vm.SaveFyc(fycPath, co, uint64(info.Size()), info.ModTime().UnixNano()+mtimeDelta, srcHash); err != nil {
			t.Fatalf("SaveFyc: %v", err)
		}
		return dir
	}
	runImport := func(t *testing.T, dir, want string) {
		t.Helper()
		driver := fmt.Sprintf("import sys\nsys.path.insert(0, %q)\nimport fycmod\nprint(fycmod.RESULT, fycmod.RESULT2, fycmod.RESULT3, fycmod.RESULT4, len(fycmod._long))\n", dir)
		got, v := runCVMWithPrint(t, driver)
		v.Close()
		if got != want {
			t.Fatalf("import result mismatch:\n got: %q\nwant: %q", got, want)
		}
		if n := v.LiveObjects(); n != 0 {
			t.Fatalf("LiveObjects after Close = %d, want 0", n)
		}
		if n := v.LiveGoHandles(); n != 0 {
			t.Fatalf("LiveGoHandles after Close = %d, want 0", n)
		}
	}

	// Warm valid cache: header matches the .py, code comes from altSrc.
	// The driver also reads RESULT2/3/4, which only exist in altSrc, so a
	// fallback to compiling the .py would fail loudly here.
	dir := writeModule(t, nil, 0)
	runImport(t, dir, "from-fyc 42 ['two', True, True] caught 51")

	// Execute the same compiler output through the Go lowering path
	// (VM.Exec) and require identical globals to the direct-load import.
	altCo, err := compiler.CompileSource([]byte(altSrc))
	if err != nil {
		t.Fatalf("compile alt source for Exec: %v", err)
	}
	ev := cvm.NewVM()
	eh, err := ev.Exec(altCo)
	if err != nil {
		ev.Close()
		t.Fatalf("Exec lowered code: %v", err)
	}
	eh.Release()
	checkGlobal := func(name string, want any) {
		t.Helper()
		h, ok := ev.GetGlobal(name)
		if !ok {
			t.Fatalf("Exec global %q missing", name)
		}
		defer h.Release()
		if got := h.ToGo(); fmt.Sprintf("%v", got) != fmt.Sprintf("%v", want) {
			t.Fatalf("Exec global %s = %v, want %v", name, got, want)
		}
	}
	checkGlobal("RESULT", "from-fyc")
	checkGlobal("RESULT2", int64(42))
	checkGlobal("RESULT4", "caught")
	ev.Close()
	if n := ev.LiveObjects(); n != 0 {
		t.Fatalf("Exec LiveObjects after Close = %d, want 0", n)
	}

	// Corrupt cache bytes: fall back to compiling the .py source. The
	// fallback module has no RESULT2, so import a reduced driver.
	dir = writeModule(t, nil, 0)
	if err := os.WriteFile(filepath.Join(dir, "__pycache__", "fycmod.fyc"), []byte("not a fyc file at all, just junk bytes........"), 0o644); err != nil {
		t.Fatalf("corrupt fyc: %v", err)
	}
	driver := fmt.Sprintf("import sys\nsys.path.insert(0, %q)\nimport fycmod\nprint(fycmod.RESULT)\n", dir)
	got, v := runCVMWithPrint(t, driver)
	v.Close()
	if got != "from-py" {
		t.Fatalf("corrupt-cache fallback = %q, want %q", got, "from-py")
	}
	if n := v.LiveObjects(); n != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", n)
	}

	// Stale header (mtime mismatch): cache must be rejected.
	dir = writeModule(t, nil, 1)
	got, v = runCVMWithPrint(t, fmt.Sprintf("import sys\nsys.path.insert(0, %q)\nimport fycmod\nprint(fycmod.RESULT)\n", dir))
	v.Close()
	if got != "from-py" {
		t.Fatalf("stale-cache fallback = %q, want %q", got, "from-py")
	}

	// Zero-byte cache file: clean fallback, no crash.
	dir = writeModule(t, []byte{}, 0)
	got, v = runCVMWithPrint(t, fmt.Sprintf("import sys\nsys.path.insert(0, %q)\nimport fycmod\nprint(fycmod.RESULT)\n", dir))
	v.Close()
	if got != "from-py" {
		t.Fatalf("empty-cache fallback = %q, want %q", got, "from-py")
	}
}

// TestStep24DequeNative covers the native C collections.deque: ring
// buffer semantics, maxlen, subclassing, pickle/copy identity, and the
// collections/_collections identity intercept.
func TestStep24DequeNative(t *testing.T) {
	runParityCaseNoLeak(t, `
import collections, _collections, copy, pickle
from collections import deque
print(deque is _collections.deque)
d = deque([1, 2, 3], maxlen=3)
d.append(4); d.appendleft(0)
print(list(d), d.pop(), d.popleft(), list(d))
d.extendleft([7, 8])
print(list(d))
d.rotate(-1)
print(list(d), repr(d))
print(d.count(8), d.index(8), 8 in d)
d.remove(8); d.insert(1, 99); d.reverse()
print(list(d), d[0], d[-1])
print(list(reversed(d)))
print(deque([1, 2]) == deque([1, 2]), deque([1]) == [1])
print(list(deque([1, 2]) * 2), list(2 * deque([1])))
print(list(deque([1, 2], maxlen=3) + deque([3])))
class DQ(deque):
    pass
dq = DQ([1, 2], maxlen=4)
print(type(dq).__name__, isinstance(dq, deque), repr(dq))
print(type(dq.copy()).__name__, type(copy.copy(dq)).__name__)
d2 = pickle.loads(pickle.dumps(dq))
print(type(d2).__name__, list(d2), d2.maxlen)
try:
    deque().pop()
except IndexError as e:
    print(type(e).__name__, str(e))
try:
    iter(deque([1, 2])).__next__()
    d3 = deque([1, 2])
    for x in d3:
        d3.append(9)
except RuntimeError as e:
    print(type(e).__name__, str(e))
print(bool(deque()), bool(deque([0])))
print(deque([1, 2]).__reduce__()[1] == (), deque([1], maxlen=2).__reduce__()[1] == ((), 2))
`)
}

// TestStep24StringIOBytesIO covers native io.StringIO/io.BytesIO
// semantics incl. subclassing and getbuffer exports.
func TestStep24StringIOBytesIO(t *testing.T) {
	runParityCaseNoLeak(t, `
import io
s = io.StringIO("ab\ncd")
print(s.read(2), s.tell())
s.seek(0)
print(s.readline().strip(), s.getvalue())
class S(io.StringIO):
    pass
ss = S("hi")
ss.write("!")
ss.extra = 7
print(ss.extra, type(ss).__name__, isinstance(ss, io.TextIOBase))
b = io.BytesIO(b"hello")
print(b.read(2).decode(), b.tell())
b.seek(0)
mv = b.getbuffer()
mv[0] = 72
print(b.getvalue().decode())
try:
    b.write(b"!")
except BufferError as e:
    print(type(e).__name__, str(e))
mv.release()
b.seek(0)
b.write(b"J")
print(b.getvalue().decode())
print(type(b).__name__, b.closed, b.seekable())
try:
    mv2 = b.getbuffer()
    mv2.release()
    bytes(mv2)
except ValueError as e:
    print(type(e).__name__, str(e))
`)
}

// TestStep24CaptureIOBuffer covers the TextIOWrapper subclass buffer
// attribute surviving repeated method-frame access (ATTR_MISS PIC must
// not cache misses for proxy-backed instances).
func TestStep24CaptureIOBuffer(t *testing.T) {
	runParityCaseNoLeak(t, `
import io
class Cap(io.TextIOWrapper):
    def __init__(self):
        super().__init__(io.BytesIO(), encoding="utf-8", write_through=True)
    def getvalue(self):
        return self.buffer.getvalue().decode("UTF-8")
c = Cap()
for i in range(3):
    c.write(str(i))
    print(c.getvalue(), c.buffer.getvalue().decode())
buf = io.BytesIO()
t = io.TextIOWrapper(buf, encoding="utf-8", write_through=True)
t.write("xy")
print(t.buffer is buf, buf.getvalue().decode())
`)
}

// TestStep24NextStopValue covers direct next() StopIteration.value.
func TestStep24NextStopValue(t *testing.T) {
	runParityCaseNoLeak(t, `
def gen():
    yield 1
    return 42
g = gen()
print(next(g))
try:
    next(g)
except StopIteration as e:
    print(e.value, list(e.args))
try:
    next(g)
except StopIteration as e:
    print(e.value, list(e.args))
def gen2():
    x = yield
    return x
g2 = gen2()
next(g2)
try:
    g2.send(7)
except StopIteration as e:
    print(e.value)
print(next(gen(), "fallback") if False else next(iter([]), "fallback"))
`)
}

// TestStep24NaNIdentityTuple covers identity-before-equality for
// container elements while bare NaN equality stays False.
func TestStep24NaNIdentityTuple(t *testing.T) {
	runParityCaseNoLeak(t, `
n = float("nan")
print(n == n)
print((n,) == (n,), [n] == [n], (n,) != (n,))
print((float("nan"),) == (float("nan"),))
print(((n,),) == ((n,),))
print(n in (n,), (n, 1) < (n, 2))
`)
}

// TestStep24MockSideEffect covers MagicMock call dispatch: the
// side_effect property setter must run through object.__setattr__
// descriptor dispatch, and callable() probing via __call__ attribute
// presence must classify plain functions as callable.
func TestStep24MockSideEffect(t *testing.T) {
	runParityCaseNoLeak(t, `
from unittest.mock import MagicMock, patch
m = MagicMock(side_effect=lambda a: a * 2)
print(m(21), m.side_effect(3))
class R:
    def _resolve(self, a, b):
        return (a, b)
r = R()
with patch.object(R, "_resolve", side_effect=r._resolve) as spy:
    print(list(r._resolve("leaf", "root")))
    spy.assert_any_call("leaf", "root")
    print("spy ok", len(spy.mock_calls))
print(callable(m), callable(lambda: 1))
`)
}

// TestStep25BorrowedClosure covers the exact-arg borrowed-closure fast
// call (cells_owned=3): closure cell mutation across recursion, late
// binding after frame exit, and a temporary callee whose only strong
// reference is the caller's stack slot (rc==1 pin hazard).
func TestStep25BorrowedClosure(t *testing.T) {
	runParityCaseNoLeak(t, `
def make():
    box = [0]
    def rec(n):
        if n == 0:
            return box[0]
        box[0] += 1
        return rec(n - 1)
    return rec
f = make()
print(f(50))
print(f(3))
def make3():
    n = [0]
    def rec(k):
        if k == 0:
            return n[0]
        n[0] += 1
        return rec(k - 1)
    return rec
print(make3()(7))
legs = []
def outer():
    state = {"count": 0, "total": 0}
    def step(k):
        if k == 0:
            return state["total"]
        state["count"] += 1
        state["total"] += k
        legs.append(step)
        return step(k - 1)
    return step
g = outer()
print(g(4), [x.__name__ for x in legs])
`)
}

// TestStep25DictSetCycles covers dict/set cycle collection observable
// from Python: cycles through mutable containers are still collected,
// leaf containers compare/hash normally.
func TestStep25DictSetCycles(t *testing.T) {
	runParityCaseNoLeak(t, `
import gc
d1 = {}
d2 = {}
d1[0] = d2
d2[0] = d1
print(d1[0] is d2, d2[0] is d1)
del d1, d2
print("collected:", gc.collect() >= 0)
leaf = {"a": 1, "b": (1, 2)}
print(leaf == {"a": 1, "b": (1, 2)}, hash(frozenset(leaf.items())) is not None)
s = {1, "x", (2, 3)}
print(sorted(str(x) for x in s))
fs = frozenset([1, 2])
print(fs == frozenset([2, 1]), hash(fs) == hash(frozenset([1, 2])))
box = []
t = (box,)
box.append(t)
s2 = {t} if False else None
d3 = {"t": t}
print(d3["t"][0] is box, box[0] is t)
del box, t, d3
print("collected2:", gc.collect() >= 0)
`)
}

// TestStep25NumericAttrs covers int/float real/imag/numerator/denominator
// properties and conjugate/is_integer/as_integer_ratio methods.
func TestStep25NumericAttrs(t *testing.T) {
	runParityCaseNoLeak(t, `
print(repr((5).real), repr((5).imag), repr((5).numerator), repr((5).denominator))
print(repr((-5).numerator), repr((5).conjugate()), (5).is_integer(), str((5).as_integer_ratio()))
print(repr((1.5).real), repr((1.5).imag), repr((1.5).conjugate()), (1.5).is_integer(), (2.0).is_integer())
print(str((0.5).as_integer_ratio()), str((1.5).as_integer_ratio()), str((-0.25).as_integer_ratio()))
print(str((0.0).as_integer_ratio()), str((0.1).as_integer_ratio()))
print((2.0**70).as_integer_ratio() == (2**70, 1))
print((10**30).real == 10**30, str((10**30).as_integer_ratio()))
print(repr(True.real), repr(True.numerator), repr(True.denominator))
for bad in (float("nan"), float("inf")):
    try:
        bad.as_integer_ratio()
        print("no raise")
    except (ValueError, OverflowError) as e:
        print(type(e).__name__)
`)
}

// TestStep25CyclicRepr covers container repr cycle handling and broken
// __repr__ exception propagation.
func TestStep25CyclicRepr(t *testing.T) {
	runParityCaseNoLeak(t, `
l = []
l.append(l)
print(repr(l))
d = {}
d["self"] = d
print(repr(d))
t = ([],)
t[0].append(t)
print(repr(t))
class Broken:
    def __repr__(self):
        1/0
for fn in (lambda: repr(Broken()), lambda: str(Broken()), lambda: f"{Broken()!r}", lambda: repr([Broken()])):
    try:
        fn()
        print("no raise")
    except ZeroDivisionError:
        print("raised")
`)
}

// TestStep25FuncReprAndDir covers function repr qualname/address shape,
// dir() completeness for functions/strings, and builtin type __doc__.
func TestStep25FuncReprAndDir(t *testing.T) {
	runParityCaseNoLeak(t, `
def foo(a, b=2):
    """docs."""
    pass
r = repr(foo)
print(r.startswith("<function foo at 0x"), r.endswith(">"))
print(repr(foo.__code__)[:1])
ds = dir(foo)
print("__code__" in ds, "__defaults__" in ds, "__type_params__" in ds, "__class__" in ds, "__sizeof__" in ds)
print(repr(foo.__type_params__))
ss = dir("Hello")
print(len(ss), "casefold" in ss, "title" in ss, "__class__" in ss)
print(int.__doc__[:22])
print(float.__doc__)
print(str.__doc__[:12])
`)
}

// TestStep25Frames covers sys._getframe chains, inspect.isframe/stack,
// and strftime-free frame locals materialization.
func TestStep25Frames(t *testing.T) {
	runParityCaseNoLeak(t, `
import sys, inspect
def level1():
    return level2()
def level2():
    f = sys._getframe(1)
    print("caller:", f.f_code.co_name, inspect.isframe(f))
    print("back:", f.f_back.f_code.co_name if f.f_back else None)
    st = inspect.stack()
    print("stack names:", [fr.function for fr in st])
    print("fb_lasti is int:", isinstance(sys._getframe(0).f_lasti, int))
level1()
class Thing:
    pass
print(str(inspect.signature(Thing)))
class WithInit:
    def __init__(self, x: int) -> None:
        pass
print(str(inspect.signature(WithInit)))
`)
}

// TestStep25TypeAndModuleRepr covers type repr module/qualname prefixes,
// nested/locals classes, ModuleType construction, and module repr/dir.
func TestStep25TypeAndModuleRepr(t *testing.T) {
	runParityCaseNoLeak(t, `
class Outer:
    class Inner:
        pass
print(repr(Outer.Inner))
print(Outer.Inner.__qualname__, Outer.Inner.__module__)
def f():
    class Local:
        pass
    print(repr(Local))
    print(Local.__qualname__)
f()
from types import ModuleType
m = ModuleType("my_module")
print(repr(m))
print(sorted(m.__dict__.keys()))
print(m.__name__, m.__doc__, m.__loader__, m.__package__, m.__spec__)
m.x = 1
print(dir(m))
print(callable(int.__repr__), int.__repr__ is int.__dict__["__repr__"])
`)
}

// TestStep25TupleSubclassEqHash covers container equality/hash for
// tuple-subclass (NamedTuple) instances via list/dict/set paths.
func TestStep25TupleSubclassEqHash(t *testing.T) {
	runParityCaseNoLeak(t, `
from collections import namedtuple
from typing import NamedTuple
class Seg(NamedTuple):
    text: str
    n: int = 0
a = Seg("x", 1)
b = Seg("x", 1)
print(a == b, [a] == [b], (a,) == (b,))
print(hash(a) == hash(b), hash(a) == hash(("x", 1)))
print({a: 9}.get(b), b in {a})
print(a == ("x", 1))
P = namedtuple("P", ["x", "y"])
print(P(1, 2) == P(1, 2), [P(1, 2)] == [P(1, 2)], hash(P(1, 2)) == hash((1, 2)))
`)
}

// TestStep25AttrgetterFilterfalse covers cross-host attrgetter calls from
// Go-host itertools.filterfalse (base_val unwrap guard in bridge).
func TestStep25AttrgetterFilterfalse(t *testing.T) {
	runParityCaseNoLeak(t, `
import itertools
from operator import attrgetter, itemgetter
class S:
    def __init__(self, c):
        self.control = c
segs = [S(True), S(False), S(True)]
print([s.control for s in itertools.filterfalse(attrgetter("control"), segs)])
print([s.control for s in filter(attrgetter("control"), segs)])
print([x[0] for x in itertools.filterfalse(itemgetter(0), [(1, 2), (0, 3)])])
print(attrgetter("control")(S(False)))
`)
}

// TestStep25PickleBuiltins covers pickle-by-name for builtin functions
// (builtins.callable, operator.eq) via __module__/__reduce_ex__.
func TestStep25PickleBuiltins(t *testing.T) {
	runParityCaseNoLeak(t, `
import pickle, operator
print(callable.__module__, callable.__qualname__)
print(pickle.loads(pickle.dumps(callable)) is callable)
print(operator.eq.__module__)
print(pickle.loads(pickle.dumps(operator.eq)) is operator.eq)
def myfunc():
    pass
print(pickle.loads(pickle.dumps(myfunc)) is myfunc)
`)
}

// TestStep25SentinelIter covers two-argument iter() sentinel semantics
// including StopIteration-from-callable exhaustion.
func TestStep25SentinelIter(t *testing.T) {
	runParityCaseNoLeak(t, `
lines = [10, 20, 30]
print(list(iter(iter(lines).__next__, 20)))
def raiser():
    raise StopIteration
print(list(iter(raiser, 3)))
vals = iter(iter([1, 2, 3]).__next__, 99)
print(list(vals))
try:
    iter(5, 6)
    print("no raise")
except TypeError as e:
    print("TypeError:", e.args[0])
`)
}

// TestStep25StrMethodsAndFloatRepr covers the added str methods and
// shortest-round-trip float repr.
func TestStep25StrMethodsAndFloatRepr(t *testing.T) {
	runParityCaseNoLeak(t, `
print("hello world".title(), "HELLO WORLD".title(), "abc1def".title())
print("Hello World".istitle(), "hello".istitle(), "HELLO".istitle(), "".istitle(), "123".istitle())
print("AbC".swapcase(), "HELLO".casefold())
print("hi there".isprintable(), "hi\nthere".isprintable(), "".isprintable())
print(repr(74.4), repr(0.1), repr(1e16), repr(1e-5), repr(-0.0), repr(1.5), repr(100.0), repr(2.5e-10))
print("%s %r" % (74.4, 74.4))
`)
}

// TestStep25Strftime covers date/time/datetime strftime directives.
func TestStep25Strftime(t *testing.T) {
	runParityCaseNoLeak(t, `
from datetime import date, time, datetime, timezone, timedelta
print(date(2020, 1, 2).strftime("%H:%M:%S"))
print(time(3, 4, 5).strftime("%Y-%m-%d"))
print(datetime(2020, 1, 2, 3, 4, 5).strftime("%c|%x|%X|%Z|%z"))
print(datetime(2020, 6, 15).strftime("%U %W %V %G %u %j %w"))
print(datetime(2019, 12, 29).strftime("%U %W %V %G"))
print(datetime(2021, 1, 1).strftime("%U %W %V %G"))
print(datetime(2020, 1, 2, 3, 4, 5, 123456).strftime("%f %e|%k|%l|%P|%Q"))
print(datetime(2020, 1, 2, 15, 4, 5).strftime("%I %p %P"))
print(datetime(2020, 1, 2, 3, 4, 5, tzinfo=timezone.utc).strftime("%z %Z"))
print(datetime(2020, 1, 2, 3, 4, 5, tzinfo=timezone(timedelta(hours=-5, minutes=-30))).strftime("%z %Z"))
print(date(999, 1, 2).strftime("%Y-%m-%d"))
print(time(0, 0, 0).strftime("%I %p %H"), time(12, 0, 0).strftime("%I %p"))
`)
}

// TestStep25SysExit covers sys.exit raising SystemExit with .code.
func TestStep25SysExit(t *testing.T) {
	runParityCaseNoLeak(t, `
import sys
for a in [(), (3,), (1, 2), ("x",)]:
    try:
        raise SystemExit(*a)
    except SystemExit as e:
        print(repr(e.code))
try:
    sys.exit(4)
except SystemExit as e:
    print("sys.exit:", e.code)
try:
    sys.exit()
except SystemExit as e:
    print("sys.exit none:", e.code)
`)
}

// TestStep25ProxyIsinstanceCycle covers isinstance against a Go-host
// proxy type with a cyclic container argument (no unbounded conversion).
func TestStep25ProxyIsinstanceCycle(t *testing.T) {
	runParityCaseNoLeak(t, `
from array import array
l = []
l.append(l)
print(isinstance(l, array))
print(isinstance(l, (dict, array)))
print(isinstance(l, (list, array)))
print(isinstance([], array), isinstance(5, array))
print(isinstance(l, list))
`)
}

// TestStep26NameMangling covers CPython private-name mangling on the CVM:
// Namespace-style __getattribute__ recursion, nested/underscore classes,
// keyword-argument non-mangling, and comprehension/walrus bindings.
func TestStep26NameMangling(t *testing.T) {
	runParityCaseNoLeak(t, `
class Namespace:
    def __init__(self, **kw):
        object.__setattr__(self, "__attrs", dict(kw))
    def __getattribute__(self, name):
        if name in ("__attrs", "__dict__", "__class__"):
            return object.__getattribute__(self, name)
        try:
            return object.__getattribute__(self, "__attrs")[name]
        except KeyError:
            raise AttributeError(name)
    def __setattr__(self, name, value):
        if name == "__attrs":
            object.__setattr__(self, name, value)
        else:
            object.__getattribute__(self, "__attrs")[name] = value
ns = Namespace(a=1)
ns.b = 2
print(ns.a, ns.b)
class C:
    __cv = 10
    def __m(self, __p=3):
        return __p
    def call(self):
        return self.__m()
    def kw(self):
        def f(__p=9):
            return __p
        out = []
        for lab, fn in [("a", lambda: f(__p=4)), ("b", lambda: f(_C__p=4)), ("c", lambda: f(1))]:
            try:
                out.append(fn())
            except TypeError:
                out.append("TypeError")
        return out
    def comp(self):
        xs = [__q for __q in range(3)]
        ys = [(__w := i) for i in range(3)]
        return xs, ys, __w
c = C()
print(c.call(), c.kw(), c._C__cv)
xs, ys, w = c.comp()
print(xs, ys, w)
print(sorted(k for k in vars(C) if "C__" in k))
print(C.__dict__["_C__m"].__name__, C.__dict__["_C__m"].__qualname__)
print(list(C.__dict__["_C__m"].__code__.co_varnames))
class Outer:
    class __Inner:
        def m(self):
            self.__y = 2
            return self.__y
        def has(self):
            return sorted(vars(self))
i = Outer._Outer__Inner()
print(i.m(), i.has(), type(i).__name__)
class _Foo:
    def m(self):
        self.__z = 1
        return self.__z
f = _Foo()
print(f.m(), sorted(vars(f)))
class ___:
    def m(self):
        self.__z = 7
        return self.__z
u = ___()
print(u.m(), sorted(vars(u)))
`)
}

// TestStep26EvalAndEscapes covers strict eval EOF, leading-indent errors,
// truncated source escapes, and truncated unicode_escape decoding.
func TestStep26EvalAndEscapes(t *testing.T) {
	runParityCaseNoLeak(t, `
def probe(label, fn):
    try:
        print(label, "OK", fn())
    except Exception as e:
        print(label, type(e).__name__)
probe("trailing", lambda: compile("False )", "", "eval"))
probe("trailing2", lambda: compile("mit)", "", "eval"))
probe("leadspace", lambda: compile(" 1+1", "", "eval"))
probe("leadnl", lambda: eval("\n1+1"))
probe("trailnl", lambda: eval("1+1\n\n"))
probe("lit-trunc-x", lambda: compile(r'"\x"', "", "eval"))
probe("lit-trunc-u", lambda: compile(r'"\u12"', "", "eval"))
probe("lit-illegal-U", lambda: compile(r'"\U00110000"', "", "eval"))
probe("bytes-trunc-x", lambda: compile(r'b"\x"', "", "eval"))
probe("codec-trunc-x", lambda: b"\\x".decode("unicode_escape"))
probe("codec-trunc-u", lambda: b"\\u12".decode("unicode_escape"))
probe("codec-illegal-U", lambda: b"\\U00110000".decode("unicode_escape"))
probe("codec-ok", lambda: b"\\x41\\u00e9".decode("unicode_escape"))
import ast
probe("ast-trailing", lambda: ast.parse("1+1 2", mode="eval"))
probe("ast-leadspace", lambda: ast.parse(" 1+1", mode="eval"))
`)
}

// TestStep26WithTraceback verifies __exit__ receives the real traceback.
func TestStep26WithTraceback(t *testing.T) {
	runParityCaseNoLeak(t, `
seen = []
class CM:
    def __enter__(self):
        return self
    def __exit__(self, et, ev, tb):
        seen.append((et.__name__ if et else None, tb is not None, type(tb).__name__ if tb else None, tb.tb_lineno if tb else None, tb.tb_frame.f_code.co_name if tb else None, ev.args[0] if ev else None))
        return False
try:
    with CM():
        raise ValueError("boom")
except ValueError:
    pass
entry = seen[0]
print(entry[0], entry[1], entry[2], entry[3], entry[4], entry[5])
import types
class CM2:
    def __enter__(self):
        return self
    def __exit__(self, et, ev, tb):
        print(isinstance(tb, types.TracebackType))
        return True
with CM2():
    raise RuntimeError("x")
`)
}

// TestStep26FdopenAndEncoding covers os.fdopen, text encoding/error
// enforcement, TemporaryFile encoding, and closefd semantics.
func TestStep26FdopenAndEncoding(t *testing.T) {
	runParityCaseNoLeak(t, `
import os, io, tempfile
d = tempfile.mkdtemp()
p = os.path.join(d, "x.txt")
def probe(label, fn):
    try:
        print(label, "OK", fn())
    except Exception as e:
        print(label, type(e).__name__)
def w_ascii():
    with open(p, "w", encoding="ascii") as fh:
        fh.write("café")
probe("ascii-write", w_ascii)
probe("bin-enc", lambda: open(p, "wb", encoding="utf-8"))
probe("bin-errs", lambda: open(p, "wb", errors="strict"))
probe("bogus-enc", lambda: open(p, "w", encoding="bogus-xyz"))
def latin():
    with open(p, "w", encoding="latin-1") as fh:
        fh.write("café")
    return repr(open(p, encoding="latin-1").read())
probe("latin1", latin)
def repl():
    with open(p, "w", encoding="ascii", errors="replace") as fh:
        fh.write("café")
    return repr(open(p, encoding="ascii").read())
probe("replace", repl)
probe("bogus-handler", lambda: open(p, "w", encoding="ascii", errors="bogus-handler").write("é"))
fd = os.open(p, os.O_RDWR | os.O_CREAT | os.O_TRUNC)
fh = os.fdopen(fd, "w+", encoding="utf-8")
fh.write("héllo")
fh.seek(0)
print("fdopen-text:", repr(fh.read()))
fh.close()
p2 = os.path.join(d, "y.txt")
fd = os.open(p2, os.O_RDWR | os.O_CREAT | os.O_TRUNC)
fh = os.fdopen(fd, "r+", encoding="utf-8", closefd=False)
fh.write("HI")
fh.close()
print("closefd=False fd open:", os.fstat(fd) is not None)
fh2 = os.fdopen(os.dup(fd), "r")
fh2.seek(0)
print("closefd=False content:", repr(fh2.read(2)))
fh2.close()
os.close(fd)
fd = os.open(p, os.O_RDWR)
fh = os.fdopen(fd, "r+b")
print("fdopen-binary:", list(fh.read(2)))
fh.close()
probe("fdopen-bad-mode", lambda: os.fdopen(0, mode="q"))
probe("fdopen-unbuffered", lambda: os.fdopen(0, "r", buffering=0))
def tf():
    t = tempfile.TemporaryFile(mode="w+", encoding="ascii")
    try:
        t.write("é")
    finally:
        t.close()
probe("tempfile-ascii", tf)
def io_pos():
    h = io.open(p, "w", -1, "ascii")
    try:
        h.write("é")
    finally:
        h.close()
probe("io-positional", io_pos)
`)
}

// TestStep26MarshalCodeAndArray covers marshal code-object round-trips
// through the bridge and array repr quoting.
func TestStep26MarshalCodeAndArray(t *testing.T) {
	runParityCaseNoLeak(t, `
import marshal
from array import array
print(repr(array("i", [1, 2])))
print(repr(array("d", [])))
src = "def f(a, b=2):\n    return a + b\n"
co = compile(src, "", "exec")
data = marshal.dumps(co)
print(type(data).__name__, len(data) > 0)
co2 = marshal.loads(data)
print(marshal.loads(data) is not None)
ns = {}
exec(co2, ns)
print(ns["f"](40))
src2 = "def outer():\n    def inner(x):\n        return x * 3\n    return inner\n"
ns2 = {}
exec(marshal.loads(marshal.dumps(compile(src2, "", "exec"))), ns2)
print(ns2["outer"]()(14))
`)
}

// TestStep26ZipSequentialAndImport covers sequential zip archives in one
// process and zipimport load_module readback.
func TestStep26ZipSequentialAndImport(t *testing.T) {
	runParityCaseNoLeak(t, `
import zipfile, zipimport, os, tempfile
d = tempfile.mkdtemp()
for trial in range(3):
    path = os.path.join(d, "a%d.zip" % trial)
    with zipfile.ZipFile(path, "w") as z:
        z.writestr("mod.py", "VALUE = %d\n" % trial)
    print("write", trial, os.path.exists(path))
zi = zipimport.zipimporter(os.path.join(d, "a1.zip"))
code = zi.get_code("mod")
ns = {}
exec(code, ns)
print("get_code VALUE:", ns["VALUE"])
if hasattr(zi, "load_module"):
    mod = zi.load_module("mod")
else:
    import sys
    sys.path.insert(0, os.path.join(d, "a1.zip"))
    import mod
print("load_module VALUE:", mod.VALUE)
with zipfile.ZipFile(os.path.join(d, "a2.zip")) as z:
    print("zipread:", z.read("mod.py").decode())
p2 = os.path.join(d, "b.zip")
with open(p2, "wb") as raw:
    with zipfile.ZipFile(raw, "w") as z:
        z.writestr("t.txt", "hello")
with zipfile.ZipFile(p2) as z:
    print("raw zipread:", z.read("t.txt").decode())
`)
}

// TestStep28JsonFastPaths covers the flat JSON encoder (exact-type fast
// path with generic fallback for subclasses, non-string keys, custom
// default, sort_keys and indent) and the in-place number decoder
// (small-int and short-decimal fast paths, strtod fallback).
func TestStep28JsonFastPaths(t *testing.T) {
	runParityCaseNoLeak(t, `
import json
print(json.dumps({"a": 1, "b": [1, 2.5, True, None, "x"]}))
print(json.dumps({"x": {"y": {"z": [True, False]}}}))
print(json.dumps({1: "a", 2.5: "b", True: "c", None: "d"}))
print(json.dumps((1, (2, 3), "t")))
print(json.dumps({"k": "h\xe9llo\x01\x7f"}, ensure_ascii=True))
print(json.dumps({"k": "h\xe9llo\x01\x7f"}, ensure_ascii=False))
print(json.dumps([0.1, 1e22, -0.0, 3.14]))
try:
    json.dumps(float("nan"), allow_nan=False)
except ValueError as e:
    print("nan-denied:", type(e).__name__)
try:
    json.dumps([float("inf")], allow_nan=False)
except ValueError as e:
    print("inf-denied:", type(e).__name__)
print(json.dumps([float("nan"), float("inf"), float("-inf")], allow_nan=True))
c = []
c.append(c)
try:
    json.dumps(c)
except ValueError as e:
    print("circular:", type(e).__name__)
print(json.dumps({"b": 1, "a": 2}, sort_keys=True))
print(json.dumps({"a": [1, 2]}, indent=2))
big = {}
for i in range(40):
    big["k%d" % i] = i
print(json.dumps(big))
class S(str):
    pass
class I(int):
    pass
print(json.dumps({"a": S("sub"), "b": I(7)}))
print(json.dumps({S("k"): I(3)}))
class Obj:
    pass
try:
    json.dumps(Obj())
except TypeError as e:
    print("obj:", type(e).__name__)
print(json.dumps({"o": Obj()}, default=lambda o: {"custom": 1}))
print(json.dumps({"n": 10**30, "m": -(10**25)}))
import struct
for s in ["0", "-0", "42", "13.99", "0.0", "-0.0", "1e3", "0.1", "2.675",
          "1e22", "1e23", "1e-22", "5e-324", "1e-310", "0e999", "1e999",
          "12345678901234567890", "9223372036854775807", "9223372036854775808",
          "0.12345678901234567890123456789", "100.0", "3.141592653589793"]:
    v = json.loads(s)
    if isinstance(v, float):
        print(s, "float", struct.pack("<d", v).hex())
    else:
        print(s, "int", v)
print(json.dumps(json.loads('{"a": [1, 2.5, null, true, "x"]}', parse_int=str), sort_keys=True))
print(json.dumps(json.loads('[1.5, 2]', parse_float=lambda x: ("F", x))))
`)
}

// TestStep29JitQueens exercises the native-compiled closure recursion shape:
// nested solve() over captured lists with a range loop, called often enough
// to cross the compilation threshold.
func TestStep29JitQueens(t *testing.T) {
	runParityCaseNoLeak(t, `
def solve_nqueens(n):
    count = 0
    cols = [False] * n
    diag1 = [False] * (2 * n)
    diag2 = [False] * (2 * n)
    def solve(row):
        nonlocal count
        if row == n:
            count += 1
            return
        for col in range(n):
            d1 = row + col
            d2 = row - col + n
            if not cols[col] and not diag1[d1] and not diag2[d2]:
                cols[col] = True
                diag1[d1] = True
                diag2[d2] = True
                solve(row + 1)
                cols[col] = False
                diag1[d1] = False
                diag2[d2] = False
    solve(0)
    return count

total = 0
for _ in range(30):
    total += solve_nqueens(8)
print(total)
`)
}

// TestStep29JitDeoptFloat forces a guard-miss deopt mid-recursion: the base
// case returns a float, so the first native ADD guard fails and execution
// resumes in the interpreter.
func TestStep29JitDeoptFloat(t *testing.T) {
	runParityCaseNoLeak(t, `
def make():
    state = [0]
    def rec(n):
        state[0] += 1
        if n == 0:
            return 0.5
        return rec(n - 1) + n
    return rec

rec = make()
total = 0.0
for _ in range(80):
    total += rec(120)
print(int(total * 2))
`)
}

// TestStep29JitOverflow forces SMI overflow deopts: doubling growth crosses
// the small-int range partway down, then continues as bigint.
func TestStep29JitOverflow(t *testing.T) {
	runParityCaseNoLeak(t, `
def make():
    def rec(n, acc):
        if n == 0:
            return acc
        return rec(n - 1, acc + acc)
    return rec

rec = make()
total = 0
for _ in range(40):
    total += rec(70, 1)
print(total)
`)
}

// TestStep29JitRecursionLimit checks RecursionError unwinding shape (type
// name only; depth ceilings differ between implementations).
func TestStep29JitRecursionLimit(t *testing.T) {
	runParityCaseNoLeak(t, `
def make():
    def rec(n):
        if n == 0:
            return 0
        return rec(n - 1) + 1
    return rec

rec = make()
for _ in range(80):
    try:
        rec(300)
    except RecursionError:
        pass
try:
    rec(5000)
    print("no-error")
except RecursionError as e:
    print(type(e).__name__)
print(rec(10))
`)
}

// TestStep29JitCellRebind rebinds the recursive callee cell mid-recursion;
// the next nested call must raise TypeError exactly as interpreted.
func TestStep29JitCellRebind(t *testing.T) {
	runParityCaseNoLeak(t, `
def make():
    def rec(n):
        nonlocal rec
        if n == 3:
            rec = None
            return 0
        return rec(n - 1) + 1
    return rec

rec = make()
try:
    for _ in range(80):
        rec(6)
except TypeError as e:
    print(type(e).__name__)
`)
}

// TestStep29JitCellVisibility checks closure cell mutation visibility across
// recursive native frames.
func TestStep29JitCellVisibility(t *testing.T) {
	runParityCaseNoLeak(t, `
def make():
    total = [0]
    def rec(n):
        if n == 0:
            total[0] += 1
            return total[0]
        r = rec(n - 1)
        total[0] += n
        return r + total[0]
    return rec

rec = make()
acc = 0
for _ in range(50):
    acc += rec(60) % 1000
print(acc)
`)
}

// TestStep29JitNoJitParity reruns the deopt-heavy shapes with compilation
// disabled; results must match CPython (and hence the enabled runs) exactly.
func TestStep29JitNoJitParity(t *testing.T) {
	t.Setenv("FYTHON_CVM_NO_JIT", "1")
	runParityCaseNoLeak(t, `
def make():
    state = [0]
    def rec(n):
        state[0] += 1
        if n == 0:
            return 0.5
        return rec(n - 1) + n
    return rec

rec = make()
total = 0.0
for _ in range(80):
    total += rec(120)
print(int(total * 2))
`)
}

// TestStep30ZipPackageSpec covers zip-origin module identity: find_spec
// must return a zipimport.zipimporter loader with proper
// submodule_search_locations, resources.files() must traverse the
// archive, and _get_files must expose the archive TOC.
func TestStep30ZipPackageSpec(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "pkg.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	zw := zip.NewWriter(f)
	entries := map[string]string{
		"t_pack/__init__.py":             "",
		"t_pack/templates/test.html":     "BAR\n",
		"t_pack/templates/foo/test.html": "FOO\n",
	}
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip entry: %v", err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("zip file close: %v", err)
	}
	src := fmt.Sprintf(`
import sys, zipimport, importlib, importlib.util, importlib.resources
sys.path.insert(0, %q)
importlib.import_module("t_pack")
spec = importlib.util.find_spec("t_pack")
print("loader is zipimporter:", isinstance(spec.loader, zipimport.zipimporter))
print("archive basename:", spec.loader.archive.replace("\\", "/").rsplit("/", 1)[-1])
print("locs endswith t_pack:", spec.submodule_search_locations[0].endswith("t_pack"))
print("get_data:", spec.loader.get_data(spec.submodule_search_locations[0] + "/templates/test.html").decode().strip())
print("toc has templates:", "t_pack/templates/test.html" in spec.loader._get_files())
root = importlib.resources.files("t_pack")
print("resource read:", root.joinpath("templates/foo/test.html").read_text(encoding="utf-8").strip())
names = sorted(p.name for p in root.iterdir())
print("resource children:", names)
`, zipPath)
	runParityCaseNoLeak(t, src)
}

// TestStep30WeakrefLifecycle covers native weakref death semantics:
// referents die after del + gc.collect() (including cycles), callbacks
// fire exactly once, proxies release sys.modules entries, and dict-key
// hash/eq delegation holds.
func TestStep30WeakrefLifecycle(t *testing.T) {
	runParityCaseNoLeak(t, `
import gc, sys, types, weakref
fired = []
class Plain:
    pass
o = Plain()
r = weakref.ref(o, lambda ref: fired.append("plain"))
print("alive:", r() is o)
del o
gc.collect()
print("cleared:", r() is None, "fired:", fired)
class Cyc:
    pass
def make_cycle():
    c = Cyc()
    c.self = c
    return weakref.ref(c, lambda ref: fired.append("cycle"))
rc = make_cycle()
gc.collect()
print("cycle cleared:", rc() is None, "fired:", fired)
class MyMod(types.ModuleType):
    pass
m = MyMod("wmod")
print("mod name:", m.__name__, "seeded:", sorted(m.__dict__.keys()) == sorted(["__name__", "__doc__", "__package__", "__loader__", "__spec__"]))
sys.modules["wmod"] = weakref.proxy(m, lambda ref: sys.modules.pop("wmod", None))
del m
gc.collect()
print("sys.modules cleaned:", "wmod" not in sys.modules)
w1 = weakref.ref(Cyc())
e = Cyc()
w1 = weakref.ref(e)
w2 = weakref.ref(e)
print("eq/hash:", w1 == w2, hash(w1) == hash(w2) == hash(e), {(w1, "k"): 9}[(w2, "k")])
`)
}

// TestStep30TextIOWrapperReader covers a RawIOBase subclass wrapping a
// binary file handle, read through io.TextIOWrapper (rich _Reader shape),
// including name forwarding and close propagation.
func TestStep30TextIOWrapperReader(t *testing.T) {
	runParityCaseNoLeak(t, `
import io, os, tempfile
class MyReader(io.RawIOBase):
    def __init__(self, handle):
        self.handle = handle
        self._closed = False
    @property
    def closed(self):
        return self._closed
    def readable(self):
        return True
    def read(self, size=-1):
        return self.handle.read(size)
    def readinto(self, b):
        return self.handle.readinto(b)
    @property
    def name(self):
        return self.handle.name
    def close(self):
        self._closed = True
        self.handle.close()
        super().close()
fd, filename = tempfile.mkstemp()
with os.fdopen(fd, "wb") as f:
    f.write(b"Hello, World!")
try:
    reader = MyReader(io.open(filename, "rb"))
    tw = io.TextIOWrapper(reader, encoding="utf-8")
    print("read:", tw.read())
    print("name forwards:", tw.name == filename)
    tw.close()
    print("reader closed:", reader.closed)
finally:
    os.remove(filename)
`)
}

// TestStep30DivmodSlots covers divmod dispatch to __divmod__/__rdivmod__
// and float operands.
func TestStep30DivmodSlots(t *testing.T) {
	runParityCaseNoLeak(t, `
from fractions import Fraction
q, r = divmod(Fraction(7, 2), 1)
print(q, str(r))
a, b = divmod(7.5, 2)
print(str(a), str(b))
a, b = divmod(-7.5, 2)
print(str(a), str(b))
a, b = divmod(7, 2.0)
print(str(a), str(b))
class D:
    def __divmod__(self, other):
        return ("divmod", other)
class R:
    def __rdivmod__(self, other):
        return ("rdivmod", other)
res = divmod(D(), 3)
print(res[0], res[1])
res = divmod(3, R())
print(res[0], res[1])
try:
    divmod(1.0, 0.0)
except ZeroDivisionError:
    print("zero div ok")
`)
}

// TestStep30ZipLongestCustomIterable covers itertools.zip_longest over a
// Python-level iterable instance crossing to the Go implementation.
func TestStep30ZipLongestCustomIterable(t *testing.T) {
	runParityCaseNoLeak(t, `
from itertools import zip_longest
class Lines:
    def __init__(self, items):
        self.items = items
    def __iter__(self):
        return iter(self.items)
    def __getitem__(self, i):
        if isinstance(i, slice):
            return Lines(self.items[i])
        return self.items[i]
lines = Lines([1, 2, 3])
words = Lines([10, 20])
for row in zip_longest(lines, words):
    print(row[0], row[1])
for row in zip_longest(words, words[1:]):
    print(row[0], row[1])
for row in zip_longest([1], [], fillvalue="x"):
    print(row[0], row[1])
`)
}

// TestNewStaticmethodWrappingParity verifies implicit staticmethod wrapping
// for plain function __new__ entries during class creation (and non-wrapping
// of post-creation setattr) plus http.client / ssl / types.MappingProxyType.
func TestNewStaticmethodWrappingParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import http, http.client, ssl, types

class C:
    def __new__(cls, v):
        inst = super().__new__(cls)
        inst.v = v
        return inst

print(isinstance(C.__dict__["__new__"], staticmethod))
print(hasattr(C.__dict__["__new__"], "__func__"))
print(hasattr(C.__dict__["__new__"], "__wrapped__"))
print(C(7).v)

def raw_new(cls, v):
    return v

class D:
    pass

D.__new__ = raw_new
print(isinstance(D.__dict__["__new__"], staticmethod))
print(http.HTTPStatus.__members__["OK"].phrase)
print(hasattr(ssl._SSLMethod, "PROTOCOL_TLS"))
mp = types.MappingProxyType({"k": http.HTTPStatus.OK})
print(type(mp["k"]).__name__, mp["k"].phrase)
`)
}

// TestFuncDelattrParity verifies function attribute deletion semantics
// matching CPython 3.15.2 for user attrs and builtin slots.
func TestFuncDelattrParity(t *testing.T) {
	runParityCaseNoLeak(t, `
def f(a=1, *, b=2):
    """doc"""
    return a + b

f.custom = 99
print(f.custom)
del f.custom
print(hasattr(f, "custom"))

for attr in ["__code__", "__globals__", "__closure__", "__name__", "__qualname__", "__dict__", "missing"]:
    try:
        delattr(f, attr)
        print(attr, "ok")
    except Exception as e:
        print(attr, type(e).__name__)

del f.__defaults__
del f.__kwdefaults__
del f.__doc__
del f.__module__
print(f.__defaults__, f.__kwdefaults__, f.__doc__, f.__module__)
`)
}

// TestThreadingLocalBarrierOsAccessParity verifies native threading.local
// mutable attribute identity, threading.Barrier, and os.access.
func TestThreadingLocalBarrierOsAccessParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import os, tempfile, threading

loc = threading.local()
loc.stack = [1]
loc.stack.append(2)
print(loc.stack)
del loc.stack
print(hasattr(loc, "stack"))

b = threading.Barrier(1)
print(b.parties, b.n_waiting, b.broken, b.wait())
b.abort()
print(b.broken)
try:
    b.wait()
except threading.BrokenBarrierError:
    print("broken-ok")
b.reset()
print(b.broken, b.wait())

fd, path = tempfile.mkstemp()
try:
    os.close(fd)
    print(os.access(path, os.F_OK), os.access(path, os.R_OK), os.access(path + ".nope", os.F_OK))
finally:
    os.remove(path)
`)
}

// TestFrameClearAndGenericAliasParity verifies frame.clear(), frame trace
// attributes, and GenericAlias attribute forwarding to __origin__.
func TestFrameClearAndGenericAliasParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import traceback, types

try:
    1 / 0
except ZeroDivisionError as e:
    tb = e.__traceback__
    fr = tb.tb_frame
    print(isinstance(fr.f_trace_lines, bool), isinstance(fr.f_trace_opcodes, bool))
    traceback.clear_frames(tb)
    print("clear-ok")

class Box:
    @classmethod
    def make(cls, x):
        return (cls.__name__, x)

ga = types.GenericAlias(Box, (int,))
print(ga.__origin__ is Box, len(ga.__args__), ga.__args__[0] is int, len(ga.__parameters__))
res = ga.make(5)
print(res[0], res[1])
try:
    _ = ga.nonexistent_attr
except AttributeError:
    print("ga-attr-err-ok")
`)
}

// TestFloatUnderscoreParsingParity verifies PEP 515 underscore float parsing.
func TestFloatUnderscoreParsingParity(t *testing.T) {
	runParityCaseNoLeak(t, `
print(int(float("1_000_000")), float("1_000.5_0"), int(float("1_2e+1_0")), float(b"2_5.5"))
bad_count = 0
for bad in ["_1.0", "1.0_", "1__0", "1_.0", "1._0", "1e_2", "1_e2", "in_f", "n_an", "0x1p2"]:
    try:
        float(bad)
    except ValueError:
        bad_count += 1
print(bad_count)
`)
}

// TestSlotsExceptionAndRegexOptionalBranchParity verifies __slots__ on
// BaseException subclasses, non-type __instancecheck__, and optional-group
// regex alternation backtracking.
func TestSlotsExceptionAndRegexOptionalBranchParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import re, typing

class Exit(RuntimeError):
    __slots__ = ("exit_code",)
    def __init__(self, code=0):
        self.exit_code = code

e = Exit(7)
e.extra = "ok"
print(e.exit_code, e.extra)
print(isinstance({"a": 1}, typing.Mapping))
m = re.fullmatch(r'(?::0*?(|0|[1-9][0-9]{0,4}))?$', ':8080')
print(m.group(0), m.group(1))
`)
}

// TestItertoolsAndStrFastPathParity covers native itertools.chain,
// chain.from_iterable, groupby (including stale grouper invalidation and key=),
// product (including repeat=), and str startswith/endswith/join edge cases.
func TestItertoolsAndStrFastPathParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import itertools

print(list(itertools.chain([1, 2], (3,), [4, 5])))
print(list(itertools.chain.from_iterable([[1, 2], [], [3]])))

groups = [(k, list(g)) for k, g in itertools.groupby("AAABBBCCDAABBB")]
assert groups == [('A', ['A', 'A', 'A']), ('B', ['B', 'B', 'B']), ('C', ['C', 'C']), ('D', ['D']), ('A', ['A', 'A']), ('B', ['B', 'B', 'B'])]
by_len = [(k, list(g)) for k, g in itertools.groupby(["a", "b", "cd", "ef", "g"], key=len)]
assert by_len == [(1, ['a', 'b']), (2, ['cd', 'ef']), (1, ['g'])]
print(len(groups), len(by_len))

# Stale grouper must be exhausted once outer groupby advances.
gb = itertools.groupby("AABB")
k1, g1 = next(gb)
k2, g2 = next(gb)
print(k1, list(g1), k2, list(g2))

p1 = list(itertools.product("AB", [1, 2]))
p2 = list(itertools.product([0, 1], repeat=2))
p3 = list(itertools.product([], [1, 2]))
p4 = list(itertools.product())
assert p1 == [('A', 1), ('A', 2), ('B', 1), ('B', 2)]
assert p2 == [(0, 0), (0, 1), (1, 0), (1, 1)]
assert p3 == []
assert p4 == [()]
print(len(p1), len(p2), len(p3), len(p4))

print("abcdef".startswith("abc"), "abcdef".startswith(("x", "ab")))
print("abcdef".startswith("cd", 2, 5), "abcdef".endswith("ef"), "abcdef".endswith(("z", "de"), 0, 5))
for bad in [123, ("a", 123)]:
    try:
        "abc".startswith(bad)
    except TypeError:
        print("sw-typeerr-ok")
    try:
        "abc".endswith(bad)
    except TypeError:
        print("ew-typeerr-ok")
print("".join(["hello", " ", "world"]), "-".join(("a", "b", "c")))
`)
}

func TestTextIOWrapperAndOpenFDParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import io, os, tempfile

tw = io.TextIOWrapper(io.BytesIO(b"a\nb\n"), write_through=True, line_buffering=False, encoding="utf-8", errors="strict")
assert next(tw) == "a\n"
assert list(tw) == ["b\n"]

class NamedWrapper(io.TextIOWrapper):
    def __init__(self, buffer, name, **kwargs):
        super().__init__(buffer, **kwargs)
        self._name = name

nw = NamedWrapper(io.BytesIO(b"x\ny\n"), name="<stdin>", encoding="utf-8")
assert next(nw) == "x\n"
assert list(nw) == ["y\n"]

fd, path = tempfile.mkstemp()
try:
    with open(fd, "w", encoding="utf-8", errors="strict") as f:
        f.write("hello-fd")
    with open(path, "r", encoding="utf-8") as f:
        assert f.read() == "hello-fd"
finally:
    if os.path.exists(path):
        os.remove(path)
print("io-fd-ok")
`)
}

func TestObjectReprModulePrefixParity(t *testing.T) {
	runParityCaseNoLeak(t, `
class Sample:
    pass

Sample.__module__ = "demo.pkg"
r = repr(Sample())
print(r.startswith("<demo.pkg.Sample object at 0x"), r.endswith(">"))
`)
}

func TestBytesPercentFormatParity(t *testing.T) {
	runParityCaseNoLeak(t, `
assert (b"%%%02X" % 32) == b"%20"
assert (b"%b:%d:%x:%X:%c" % (b"ok", 42, 255, 255, 65)) == b"ok:42:ff:FF:A"
assert (b"%(k)b=%(v)04d" % {b"k": b"n", b"v": 7}) == b"n=0007"
ba = bytearray(b"v=%s") % b"1"
assert type(ba).__name__ == "bytearray" and bytes(ba) == b"v=1"
print("bytes-mod-ok")
`)
}

func TestDescriptorDunderDispatchParity(t *testing.T) {
	runParityCaseNoLeak(t, `
from unittest import mock

m = mock.MagicMock()
m.flags |= 0x20
print(bool(m), isinstance(str(m), str))

class D:
    pass

try:
    _ = D() | 1
except TypeError as e:
    print("'D'" in str(e), "'int'" in str(e))
`)
}

func TestSSLContextAndCodecsStreamWriterParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import codecs, io, math, ssl

ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
ctx.minimum_version = ssl.TLSVersion.TLSv1_2
print(ctx.minimum_version == ssl.TLSVersion.TLSv1_2, ctx.hostname_checks_common_name)
ctx.hostname_checks_common_name = False
print(ctx.hostname_checks_common_name)

buf = io.BytesIO()
w = codecs.lookup("utf-8")[3](buf)
w.write("hi")
assert buf.getvalue() == b"hi"
print("streamwriter-ok")

try:
    math.ldexp(10 ** 400, 1)
except OverflowError:
    print("overflow-ok")
`)
}

func TestRelativeImportCachedFastPathParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import sys, types

pkg = types.ModuleType("relpkg")
pkg.__path__ = []
sub = types.ModuleType("relpkg.sub")
sub.__path__ = []
leaf = types.ModuleType("relpkg.sub.leaf")
leaf.VAL = 42
sib = types.ModuleType("relpkg.sib")
sib.TAG = "ok"

sys.modules["relpkg"] = pkg
sys.modules["relpkg.sub"] = sub
sys.modules["relpkg.sub.leaf"] = leaf
sys.modules["relpkg.sib"] = sib
sys.modules["relpkg.halted"] = None

try:
    # 1. Cached level-1 relative import from package
    g1 = {"__name__": "relpkg.sub", "__package__": "relpkg.sub"}
    exec("from .leaf import VAL\nres = VAL", g1)
    assert g1["res"] == 42

    # 2. Cached level-2 relative import to sibling
    g2 = {"__name__": "relpkg.sub.mod", "__package__": "relpkg.sub"}
    exec("from ..sib import TAG\nres = TAG", g2)
    assert g2["res"] == "ok"

    # 3. Fallback when __package__ is None (uses __name__ + __path__)
    g3 = {"__name__": "relpkg.sub", "__package__": None, "__path__": []}
    exec("from .leaf import VAL\nres = VAL", g3)
    assert g3["res"] == 42

    # 4. Beyond top-level package must raise ImportError
    g4 = {"__name__": "relpkg.mod", "__package__": "relpkg"}
    try:
        exec("from ..leaf import VAL", g4)
        assert False, "expected ImportError"
    except ImportError:
        pass

    # 5. None entry in sys.modules must raise ModuleNotFoundError
    g5 = {"__name__": "relpkg.mod", "__package__": "relpkg"}
    try:
        exec("from .halted import X", g5)
        assert False, "expected ModuleNotFoundError"
    except ModuleNotFoundError:
        pass

    print("rel-import-ok")
finally:
    for k in ("relpkg", "relpkg.sub", "relpkg.sub.leaf", "relpkg.sib", "relpkg.halted"):
        sys.modules.pop(k, None)
`)
}

// TestTier3UnicodeBytesCodecsAndMemoryviewParity covers Unicode predicates
// and case conversion, bytes predicates, str % width/precision, UTF codecs,
// raw_unicode_escape and memoryview context-manager/cast mutation.
func TestTier3UnicodeBytesCodecsAndMemoryviewParity(t *testing.T) {
	runParityCaseNoLeak(t, `
print("Привет".isalpha(), "Привет".lower(), "Привет".upper())
print("hELLO wORLD".title(), "hello world".capitalize(), "Hello".swapcase())
print("abc123".isalpha(), "abc123".isalnum(), "123".isdigit(), " \t\n".isspace())
print(b"123".isdigit(), b"abc".isalpha(), b"a1".isalnum(), b" \t\n".isspace(), b"".isdigit())
print("%*.*f" % (8,2,3.14159), "%.*s" % (3,"abcdef"), "%*d" % (5,42))
print(repr("hé".encode("utf-8-sig")), repr("hé".encode("utf-16")), repr("hé".encode("utf-16-le")), repr("hé".encode("utf-32")))
for enc in ("utf-8-sig", "utf-16", "utf-32"):
    print(enc, "hé".encode(enc).decode(enc))
print(repr("中é".encode("raw_unicode_escape")))
ba = bytearray(b"abc")
with memoryview(ba) as mv:
    with mv.cast("B") as v:
        v[0] = 90
print(repr(ba), repr(bytes(memoryview(b"xy"))))
`)
}

// TestTier3IOMirrorGzipTarfileParity covers mirrored raw method dispatch for
// BufferedReader, gzip/tarfile roundtrips and OSError bridging.
func TestTier3IOMirrorGzipTarfileParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import gzip, io, os, shutil, tarfile, tempfile

class R(io.RawIOBase):
    def __init__(self):
        self.d = b"hello"
    def readable(self):
        return True
    def readinto(self, b):
        n = min(len(b), len(self.d))
        b[:n] = self.d[:n]
        self.d = self.d[n:]
        return n

r = R()
br = io.BufferedReader(r)
print(repr(br.read(3)), repr(br.read()))
print(isinstance(r, io.RawIOBase), isinstance(r, io.IOBase), isinstance(r, io.BufferedIOBase))
d = tempfile.mkdtemp()
try:
    p = os.path.join(d, "x.gz")
    with gzip.open(p, "wb") as g:
        g.write(b"payload")
    with gzip.open(p, "rb") as g:
        print("gz", repr(g.read()))
    tp = os.path.join(d, "x.tar")
    with tarfile.open(tp, "w") as t:
        ti = tarfile.TarInfo("a.txt")
        ti.size = 4
        t.addfile(ti, io.BytesIO(b"Test"))
    with tarfile.open(tp) as t:
        m = t.extractfile("a.txt")
        print("tar", repr(m.read()))
    gp = os.path.join(d, "x.tgz")
    with tarfile.open(gp, "w:gz") as t:
        ti = tarfile.TarInfo("b.txt")
        ti.size = 2
        t.addfile(ti, io.BytesIO(b"ok"))
    with tarfile.open(gp) as t:
        m = t.extractfile("b.txt")
        print("tgz", repr(m.read()))
    plain = os.path.join(d, "plain")
    with open(plain, "wb") as f:
        f.write(b"not gzip")
    try:
        with gzip.open(plain, "rb") as g:
            g.read()
    except OSError as e:
        print("gzip-oserror", isinstance(e, OSError))
finally:
    shutil.rmtree(d)
`)
}

// TestTier3OSEnvironFDNetrcFilecmpStdlibParity covers _Environ write-through,
// fd namespace collisions after many pipes, filecmp, netrc, zoneinfo and heapq.
func TestTier3OSEnvironFDNetrcFilecmpStdlibParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import filecmp, heapq, netrc, os, shutil, tempfile, zoneinfo

d = tempfile.mkdtemp()
pipes = []
try:
    f1 = os.path.join(d, "a")
    f2 = os.path.join(d, "b")
    f3 = os.path.join(d, "c")
    for p, data in ((f1, b"hello"), (f2, b"hello"), (f3, b"other")):
        with open(p, "wb") as f:
            f.write(data)
    print(filecmp.cmp(f1, f2, shallow=False), filecmp.cmp(f1, f3, shallow=False))
    print(filecmp.cmpfiles(d, d, ["a"], shallow=True) == (["a"], [], []))
    key = "FYTHON_TIER3_CVM_ENV"
    old = os.environ.get(key)
    try:
        os.environ[key] = "abc"
        assert os.environ[key] == "abc" and os.getenv(key) == "abc"
        assert os.environ == dict(os.environ)
        assert os.environ.copy()[key] == "abc"
        assert os.environ.pop(key) == "abc" and os.getenv(key) is None
        os.environ.update({key: "u"})
        assert os.getenv(key) == "u"
    finally:
        if old is None:
            os.environ.pop(key, None)
        else:
            os.environ[key] = old
    np = os.path.join(d, "netrc")
    with open(np, "w") as f:
        f.write("machine example.com login aaaa password bbbb\ndefault login d password p\n")
    n = netrc.netrc(np)
    print(n.authenticators("example.com") == ("aaaa", "", "bbbb"), n.authenticators("other.com") == ("d", "", "p"))
    for _ in range(40):
        pipes.append(os.pipe())
    fd, path = tempfile.mkstemp()
    os.write(fd, b"12345")
    print("fstat", os.fstat(fd).st_size)
    os.close(fd)
    with open(path, "rb") as f:
        print("fstat2", os.fstat(f.fileno()).st_size, repr(f.read()))
    os.remove(path)
finally:
    for rfd, wfd in pipes:
        try:
            os.close(rfd)
        except OSError:
            pass
        try:
            os.close(wfd)
        except OSError:
            pass
    shutil.rmtree(d)
print(zoneinfo.ZoneInfo("UTC").key)
h = [3, 1, 2]
heapq.heapify(h)
print(str([heapq.heappop(h) for _ in range(3)]))
`)
}

// TestTier3DatetimeFoldThreadWeakrefTZParity covers fold-aware arithmetic,
// zoneinfo astimezone folding, datetime/time pickle reduce, the CVM Thread
// callback shim, weakref containers and TZ parsing.
func TestTier3DatetimeFoldThreadWeakrefTZParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import datetime, gc, os, pickle, threading, time, weakref, zoneinfo

class TZ(datetime.tzinfo):
    def utcoffset(self, dt):
        return datetime.timedelta(hours=-5 if dt.fold == 0 else -4)
    def dst(self, dt):
        return datetime.timedelta(0)
    def tzname(self, dt):
        return "X"

tz = TZ()
d0 = datetime.datetime(2020, 11, 1, 1, 30, tzinfo=tz, fold=0)
d1 = datetime.datetime(2020, 11, 1, 1, 30, tzinfo=tz, fold=1)
print(d0.fold, d1.fold, (d1 - d0).total_seconds() == 0.0, str(d0.utcoffset()), str(d1.utcoffset()))
plus = d0 + datetime.timedelta(hours=1)
minus = d1 - datetime.timedelta(hours=1)
print(plus.isoformat(), plus.fold)
print(minus.isoformat(), minus.fold)
z = zoneinfo.ZoneInfo("America/New_York")
du = datetime.datetime(2020, 11, 1, 5, 30, tzinfo=datetime.timezone.utc)
dl = du.astimezone(z)
print(dl.isoformat(), dl.fold, str(dl.utcoffset()))
print(dl.replace(fold=0).isoformat(), dl.replace(fold=1).isoformat())
print((dl.replace(fold=0) + datetime.timedelta(hours=1)).isoformat())
print((dl.replace(fold=1) + datetime.timedelta(hours=1)).isoformat())
tm = datetime.time(12, 30, 45, 123456)
print(pickle.loads(pickle.dumps(tm)) == tm)
dd = datetime.datetime(2024, 6, 15, 12, 30, 45, 123456)
print(pickle.loads(pickle.dumps(dd)) == dd)
dtz = datetime.datetime(2024, 6, 15, 12, 30, 45, tzinfo=datetime.timezone(datetime.timedelta(hours=2)))
print(pickle.loads(pickle.dumps(dtz)) == dtz)
res = []
th = threading.Thread(target=res.extend, args=([1, 2, 3],), daemon=True, name="worker")
print(th.is_alive(), th.name)
th.start()
th.join(5)
print(res, th.is_alive(), th.daemon)
class K:
    pass
k = K()
wv = weakref.WeakValueDictionary()
wv["k"] = k
wk = weakref.WeakKeyDictionary()
wk[k] = 5
ws = weakref.WeakSet()
ws.add(k)
print(wv["k"] is k, wk[k], k in ws, len(list(ws)))
del k
gc.collect()
print(len(wv), len(wk), len(ws))
old_tz = os.environ.get("TZ")
try:
    os.environ["TZ"] = "GMT"
    time.tzset()
    print(str(time.tzname), time.timezone, time.altzone)
    os.environ["TZ"] = "EST5EDT,M3.2.0,M11.1.0"
    time.tzset()
    print(str(time.tzname), time.localtime(1710054000).tm_isdst)
finally:
    if old_tz is None:
        os.environ.pop("TZ", None)
    else:
        os.environ["TZ"] = old_tz
    time.tzset()
`)
}

// TestTier3MetaClassSlotsQualnameAndExceptionParity covers classmethod
// metaclass hooks, dict-form __slots__, __qualname__ storage and exception
// hierarchy bridging.
func TestTier3MetaClassSlotsQualnameAndExceptionParity(t *testing.T) {
	runParityCaseNoLeak(t, `
class Meta(type):
    @classmethod
    def __instancecheck__(cls, inst):
        return isinstance(inst, int)
    @classmethod
    def __subclasscheck__(cls, sub):
        return sub is str

class C(metaclass=Meta):
    pass

print(isinstance(1, C), isinstance("x", C), issubclass(str, C), issubclass(int, C))
class D:
    __slots__ = {"x": "docx", "y": "docy"}
d = D()
d.x = 1
d.y = 2
print(d.x, d.y)
try:
    d.z = 3
except AttributeError:
    print("slot-attrerr")
class Outer:
    class Inner:
        pass
print(Outer.Inner.__qualname__, "__qualname__" in Outer.Inner.__dict__)
try:
    open("/tmp", "rb")
except OSError as e:
    print(isinstance(e, IsADirectoryError), isinstance(e, OSError))
`)
}

func TestTier3CompilerIOStreamParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import io, os, tempfile

s = io.StringIO("x")
print("stringio", s.encoding is None, s.errors is None)
b = io.BytesIO(b"x")
print("bytesio", hasattr(b, "encoding"), hasattr(b, "errors"))

fd, path = tempfile.mkstemp()
os.close(fd)
try:
    for mode in ["r", "w", "a", "r+"]:
        f = open(path, mode)
        print("text", mode, f.encoding, f.errors)
        f.close()
    for mode in ["rb", "wb", "ab", "r+b"]:
        f = open(path, mode)
        print("bin", mode, hasattr(f, "encoding"), hasattr(f, "errors"))
        f.close()
    f = open(path, "r", encoding="latin-1", errors="replace")
    print("custom", f.encoding, f.errors)
    f.reconfigure(encoding="utf-8", errors="ignore")
    print("reconf", f.encoding, f.errors)
    f.close()
    raw = io.BytesIO(b"xy")
    tw = io.TextIOWrapper(raw, encoding="latin-1", errors="replace")
    print("tw", tw.encoding, tw.errors, tw.seekable())
    tw.close()
finally:
    os.unlink(path)

for mode in ["r", "rb"]:
    r, w = os.pipe()
    os.write(w, b"abc")
    os.close(w)
    f = os.fdopen(r, mode)
    print("pipe", mode, f.seekable())
    try:
        f.seek(0)
        print("seek", mode, "ok")
    except io.UnsupportedOperation as e:
        print("seek", mode, str(e))
    finally:
        f.close()
`)
}

func TestTier3CompilerSourceCompileParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import ast
d = {}
print("basic", eval(b"1+2"), eval(bytearray(b"1+2")), eval(memoryview(b"1+2")))
assert compile(b"1+2", "<s>", "eval") is not None
assert compile(bytearray(b"1+2"), "<s>", "eval") is not None
print("compile", True)
exec(b"\xef\xbb\xbfx=7", d)
exec(b"# coding: latin-1\nx=\"caf\xe9\"", d)
print("cookies", d["x"])
exec(b"# comment\n# coding: latin-1\nx=\"caf\xe9\"", d)
print("line2", d["x"])
exec(b"# coding: cp1252\nx=\"\x80\"", d)
print("cp1252", d["x"])
try:
    eval("\ufeff1+2")
    print("bom", False)
except SyntaxError as e:
    print("bom", "non-printable" in str(e))
try:
    compile(b"\xef\xbb\xbf# coding: latin-1\nx=1", "<s>", "exec")
    print("bom_cookie", False)
except SyntaxError as e:
    print("bom_cookie", "encoding problem: iso-8859-1 with BOM" in str(e))
try:
    compile(b"# coding: bogus-xyz\nx=1", "<s>", "exec")
    print("unknown", False)
except SyntaxError as e:
    print("unknown", "unknown encoding: bogus-xyz" in str(e))
for src in [b"x=1\x00", "x=1\x00"]:
    try:
        compile(src, "<s>", "exec")
        print("null", False)
    except SyntaxError as e:
        print("null", "null bytes" in str(e))
try:
    compile(b"x=\"caf\xe9\"", "<s>", "exec")
    print("invalid", False)
except SyntaxError as e:
    print("invalid", "Non-UTF-8 code" in str(e))
try:
    compile(b"x=1\n\xef\xbb\xbfy=2", "<s>", "exec")
    print("bom_mid", False)
except SyntaxError as e:
    print("bom_mid", "non-printable" in str(e))
compile('x=1\ny="\ufeff"', "<s>", "exec")
print("feff_string", True)
t = ast.parse("1+2", mode="eval")
assert compile(t, "<s>", "eval") is not None
assert compile(ast.parse("1+2", mode="eval"), filename="<s>", mode="eval") is not None
print("ast", True)
`)
}

func TestTier3CompilerImportNoneWalkParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import sys, importlib, importlib.resources, os, tempfile, shutil

saved = sys.modules.get("json", "MISSING")
sys.modules["json"] = None
for label, fn in [
    ("import_module", lambda: importlib.import_module("json")),
    ("resources", lambda: importlib.resources.files("json")),
    ("import_child", lambda: importlib.import_module("json.decoder")),
]:
    try:
        fn()
        print(label, "ok")
    except ModuleNotFoundError as e:
        print(label, "err", str(e))
if saved == "MISSING":
    sys.modules.pop("json", None)
else:
    sys.modules["json"] = saved

base = tempfile.mkdtemp()
try:
    for z in ["Fictional/Liliput", "right/Fictional/Liliput",
              "posix/Fictional/Liliput", "Fictional/right/NotExcluded", "UTC"]:
        p = os.path.join(base, *z.split("/"))
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "wb") as f:
            f.write(b"x")
    out = set()
    it = os.walk(base)
    print("walk_type", type(it).__name__, "selfiter", iter(it) is it)
    for root, dirs, files in it:
        if root == base:
            if "right" in dirs:
                dirs.remove("right")
            if "posix" in dirs:
                dirs.remove("posix")
        for name in files:
            out.add(os.path.relpath(os.path.join(root, name), base))
    print("out", sorted(out))
finally:
    shutil.rmtree(base)
`)
}

func TestTier3CompilerCodecsUTF16Parity(t *testing.T) {
	runParityCaseNoLeak(t, `
import codecs

ok_cases = [
    ("utf_16_le_decode", b"\xff\xfeA\x00", "strict", False, "\ufeffA", 4),
    ("utf_16_le_decode", b"\xff\xfeA\x00", "strict", True, "\ufeffA", 4),
    ("utf_16_le_decode", b"A\x00", "strict", False, "A", 2),
    ("utf_16_le_decode", b"\x00\xd8\x00\xdc", "strict", True, "\U00010000", 4),
    ("utf_16_le_decode", b"\x00\xd8A\x00", "replace", True, "\ufffdA", 4),
    ("utf_16_be_decode", b"\x00A", "strict", False, "A", 2),
    ("utf_16_be_decode", b"\xd8\x00\xdc\x00", "strict", True, "\U00010000", 4),
    ("utf_16_decode", b"\xff\xfeA\x00", "strict", False, "A", 4),
    ("utf_16_decode", b"\xfe\xff\x00A", "strict", True, "A", 4),
]
for name, data, errs, final, want, want_n in ok_cases:
    got, got_n = getattr(codecs, name)(data, errs, final)
    print(name, got == want, got_n == want_n)

err_cases = [
    ("utf_16_le_decode", b"A", True, 0, 1, "truncated data"),
    ("utf_16_le_decode", b"\x00\xd8", True, 0, 2, "unexpected end of data"),
    ("utf_16_le_decode", b"\x00\xd8A\x00", False, 0, 2, "illegal UTF-16 surrogate"),
    ("utf_16_le_decode", b"\x00\xdc", True, 0, 2, "illegal encoding"),
    ("utf_16_be_decode", b"\xd8\x00", True, 0, 2, "unexpected end of data"),
    ("utf_16_be_decode", b"\xd8\x00A\x00", True, 0, 2, "illegal UTF-16 surrogate"),
]
for name, data, final, start, end, reason in err_cases:
    try:
        getattr(codecs, name)(data, "strict", final)
        print(name, "ok")
    except UnicodeDecodeError as e:
        print(name, e.encoding, e.start, e.end, e.reason, str(e))
`)
}

func TestTier3CompilerCodecsUTF8Parity(t *testing.T) {
	runParityCaseNoLeak(t, `
import codecs

ok_cases = [
    (b"abc", "strict", False, "abc", 3),
    (b"\x80", "replace", True, "\ufffd", 1),
    (b"\xc3", "strict", False, "", 0),
    (b"\xc3", "replace", True, "\ufffd", 1),
    (b"\xe2\x82", "strict", False, "", 0),
    (b"\xe2\x82", "replace", True, "\ufffd", 2),
    (b"\xe2\x82A", "replace", False, "\ufffdA", 3),
    (b"\xed\xa0\x80", "replace", False, "\ufffd\ufffd\ufffd", 3),
]
for data, errs, final, want, want_n in ok_cases:
    got, got_n = codecs.utf_8_decode(data, errs, final)
    print("ok", data.hex(), errs, final, got == want, got_n == want_n)

err_cases = [
    (b"\x80", True, 0, 1, "invalid start byte",
     "'utf-8' codec can't decode byte 0x80 in position 0: invalid start byte"),
    (b"\xc3", True, 0, 1, "unexpected end of data",
     "'utf-8' codec can't decode byte 0xc3 in position 0: unexpected end of data"),
    (b"\xe2\x82", True, 0, 2, "unexpected end of data",
     "'utf-8' codec can't decode bytes in position 0-1: unexpected end of data"),
    (b"\xe2\x82A", False, 0, 2, "invalid continuation byte",
     "'utf-8' codec can't decode bytes in position 0-1: invalid continuation byte"),
    (b"\xed\xa0\x80", False, 0, 1, "invalid continuation byte",
     "'utf-8' codec can't decode byte 0xed in position 0: invalid continuation byte"),
]
for data, final, start, end, reason, msg in err_cases:
    try:
        codecs.utf_8_decode(data, "strict", final)
        print("err", data.hex(), "ok")
    except UnicodeDecodeError as e:
        print("err", data.hex(), e.encoding, e.start, e.end, e.reason, str(e), e.start == start, e.end == end, e.reason == reason, str(e) == msg)
`)
}

func TestTier3CompilerHashableAndReduceParity(t *testing.T) {
	runParityCaseNoLeak(t, `
from collections.abc import Hashable

vals = [[], {}, set(), bytearray(), {}.keys(), {}.items()]
print([isinstance(v, Hashable) for v in vals])
for v in vals:
    try:
        hash(v)
        print("bad")
    except TypeError:
        print("typeerr")
for v in [(), frozenset(), "s", b"b", 1, {}.values()]:
    print(isinstance(v, Hashable))

class MyInt(int):
    pass
class MyList(list):
    pass
class MyDict(dict):
    pass
for x in [MyInt(3), MyList([1, 2]), MyDict({1: 2})]:
    r = x.__reduce_ex__(2)
    print(type(x).__name__, r[1][0].__name__ == type(x).__name__, r[2] is None,
          len(r) > 3 and r[3] is not None, len(r) > 4 and r[4] is not None)

class E:
    pass
class O:
    def __init__(self):
        self.a = 1
class S:
    __slots__ = ("a", "b")
    def __init__(self):
        self.a = 1
        self.b = 2
print(E().__getstate__() is None, O().__getstate__() == {"a": 1},
      S().__getstate__() == (None, {"a": 1, "b": 2}))

c = 0.5 + 0.5j
def f(data):
    return data.imag
print(f(c), f(c), f(c))
`)
}

func TestTier3CompilerRecursiveReprParity(t *testing.T) {
	runParityCaseNoLeak(t, `
class A:
    def __init__(self, x):
        self.x = x
    def __repr__(self):
        try:
            return "A(foo=%r, bar=%r)" % (self.x, self.x)
        except RuntimeError:
            return "A(...)"

v = {}
a = A(v)
v[a] = a
print(0, repr(v), str(v), ascii(v))

v = []
a = A(v)
v.append(a)
print(1, repr(v), str(v), ascii(v))

v = set()
a = A(v)
v.add(a)
print(2, repr(v), str(v), ascii(v))

v = {}
a = A(v)
v["k"] = v
print(3, repr(v), str(v), ascii(v))

l = []
a = A(l)
v = (l,)
l.append(v)
print(4, repr(v), str(v), ascii(v))
`)
}

func TestTier3CompilerStrCheckpointTombstones(t *testing.T) {
	runParityCaseNoLeak(t, `
out = []
for i in range(96):
    s = ("\u00e9" * 80) + str(i)
    out.append(s[i % len(s)])
print("".join(out), len(out))
`)
}

func TestTier2BuiltinSubclassStrReprParity(t *testing.T) {
	runParityCaseNoLeak(t, `
class TupleR(tuple):
    def __repr__(self): return "TupleR-repr"
class ListR(list):
    def __repr__(self): return "ListR-repr"
class DictR(dict):
    def __repr__(self): return "DictR-repr"
class SetR(set):
    def __repr__(self): return "SetR-repr"
class FSetR(frozenset):
    def __repr__(self): return "FSetR-repr"
class IntR(int):
    def __repr__(self): return "IntR-repr"
class FloatR(float):
    def __repr__(self): return "FloatR-repr"
class StrR(str):
    def __repr__(self): return "StrR-repr"
class BytesR(bytes):
    def __repr__(self): return "BytesR-repr"
class TupleS(tuple):
    def __str__(self): return "TupleS-str"
    def __repr__(self): return "TupleS-repr"
class IntS(int):
    def __str__(self): return "IntS-str"
    def __repr__(self): return "IntS-repr"
class StrS(str):
    def __str__(self): return "StrS-str"
    def __repr__(self): return "StrS-repr"
class BytesS(bytes):
    def __str__(self): return "BytesS-str"
    def __repr__(self): return "BytesS-repr"
class TokenType(tuple):
    def __repr__(self): return "Token.Keyword"

vals = [
    TupleR((1,)), ListR([1]), DictR({"a": 1}), SetR([1]), FSetR([1]),
    IntR(3), FloatR(1.5), StrR("x"), BytesR(b"x"),
    TupleS((1,)), IntS(3), StrS("x"), BytesS(b"x"), TokenType(("Keyword",)),
]
for v in vals:
    print(type(v).__name__, str(v), repr(v))
print(str(tuple((1,))), str([1]), str({"a": 1}), str(3), str(1.5), str("x"), str(b"x"))
`)
}

func TestTier2TailTextBytesAndOSErrorParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import sys, io, pickle
for s in ["münchen", "straße", "日本語", "abc"]:
    p = s.encode("punycode")
    print(str(p), p.decode("punycode"))
print("bücher.de".encode("idna").decode("ascii"), b"xn--bcher-kva.de".decode("idna"))
print(b"abc".isascii(), b"a\x80".isascii(), str(b"a".replace(b"a", b"xy")))
try:
    open("/definitely-missing-tail-xyz", "r")
except OSError as e:
    print(type(e).__name__, isinstance(e, OSError), e.errno, e.filename, isinstance(e.strerror, str))
for v in [io.BytesIO(b"abc"), io.StringIO("abc")]:
    v.seek(2)
    r = pickle.loads(pickle.dumps(v))
    print(type(r).__name__, str(r.getvalue()), r.tell())
si = io.StringIO("value\n")
oldin = sys.stdin
oldout = sys.stdout
cap = io.StringIO()
sys.stdin = si
sys.stdout = cap
r = input("prompt: ")
sys.stdin = oldin
sys.stdout = oldout
print(repr(r), repr(cap.getvalue()))
`)
}

func TestTier2TailTypingAndImportParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import typing, importlib, importlib.util, os
T = typing.TypeVar("T")
U = typing.TypeVar("U")
class Base(typing.Generic[T]):
    def __init_subclass__(cls, **kw):
        super().__init_subclass__(**kw)
        cls.hook = True
class Sub(Base[int]):
    pass
print(str([p.__name__ for p in Sub.__parameters__]), Sub.hook, Sub.__mro__[1].__name__)
class A(typing.Generic[T]):
    pass
class B(typing.Generic[U]):
    pass
class C(A[T], B[U], typing.Generic[T, U]):
    pass
print(str([c.__name__ for c in C.__mro__[:4]]), str([p.__name__ for p in C.__parameters__]))
class P:
    def __fspath__(self):
        return "/tmp"
print(isinstance(P(), os.PathLike), os.fspath(P()))
try:
    importlib.import_module("json.does_not_exist")
except Exception as e:
    print(type(e).__name__, str(e))
`)
}

func TestTier2TailIterHashFormatDatetimeParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import datetime, itertools
it = iter([1, 2, 3])
print(str(list(zip(*itertools.repeat(it, 2)))))
print(str(list(itertools.repeat("x", 3))))
print(str([hash(v) for v in [1, -1, 0, 2**70, -2**70]]))
print(str(list({1, 2})), str(list({1, 2, 3, 4, 5})))
print(str("{:{width}.{prec}f}".format(1234.5678, width=12, prec=2)))
print(str(datetime.datetime.strptime("2015-09-29 09:11:22", "%Y-%m-%d %H:%M:%S")))
for s, f in [("15", "%d"), ("2015-13-01", "%Y-%m-%d")]:
    try:
        datetime.datetime.strptime(s, f)
    except Exception as e:
        print(type(e).__name__, str(e))
`)
}

func TestTier2TailWeakrefDescriptorAndImporterParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import gc, sys, importlib, importlib.util, weakref, ssl
from unittest import mock
print(hasattr(ssl.SSLContext, "load_verify_locations"), "load_verify_locations" in dir(ssl.SSLContext))
mc = mock.create_autospec(ssl.SSLContext)
print(hasattr(mc, "load_verify_locations"), mc.verify_mode != ssl.CERT_NONE, mc == mc, mc != mc)
class D:
    def __get__(self, obj, owner=None):
        return lambda *a: (type(obj).__name__, len(a))
class A:
    __eq__ = D()
print(str(A() == 1))
class B:
    pass
b = B()
fired = []
f = weakref.finalize(b, lambda x: fired.append(x), 7)
print(f.alive)
del b
gc.collect()
print(str(fired), f.alive)
class L:
    def create_module(self, spec):
        return None
    def exec_module(self, m):
        raise ImportError("blocked-tail")
class Finder:
    def find_spec(self, name, path=None, target=None):
        if name == "tail_blocked_mod":
            return importlib.util.spec_from_loader(name, L())
        return None
fdr = Finder()
sys.meta_path.insert(0, fdr)
try:
    import tail_blocked_mod
    print("bad")
except ImportError as e:
    print(type(e).__name__, str(e))
finally:
    sys.meta_path.remove(fdr)
`)
}

func TestTier2TailForkExecBorrowedStdoutFDParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import gc, os, subprocess, tempfile
p = tempfile.mktemp()
f = open(p, "w")
subprocess.run(["/bin/sh", "-c", "exit 0"], stdout=f, check=True)
gc.collect()
f.write("ok\n")
f.close()
with open(p) as r:
    print(r.read().strip())
os.unlink(p)
`)
}

func TestTier2TailMetaclassSuperAndOperatorParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import operator
class Meta(type):
    def __init__(cls, name, bases, kwds):
        super(Meta, cls).__init__(name, bases, kwds)
        cls.marked = True
class Base(metaclass=Meta):
    pass
print(Base.marked, Base.__mro__[1].__name__)
class Op:
    def __init__(self, v):
        self.v = v
    def __matmul__(self, other):
        return ("mm", self.v, other)
    def __isub__(self, other):
        return ("isub", self.v, other)
    def __ior__(self, other):
        return ("ior", self.v, other)
print(str(operator.matmul(Op(1), 2)))
print(str(operator.isub(Op(3), 4)))
print(str(operator.ior(Op(5), 6)))
print(operator.iadd(1, 2))
`)
}

func TestFStringRawEscapeAndStarredPrecedenceNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
x = 7
_s_la = "A"
raw_regex = rf'[a-zA-Z_]\w*(?:\.[a-zA-Z_]\w*)*(?={_s_la}*[({{"\'])'
raw_quote = rf'foo\'bar{x}'
nonraw_quote = f'foo\'bar{x}'
escaped_raw = rf'\{{1+1}}'
escaped_nonraw = f'{{1+1}}'
multi = rf'''line {x}
next \{x * 2}'''
nested = f"nested {'x' + 'y'}"
print(repr(raw_regex))
print(repr(raw_quote), repr(nonraw_quote), repr(escaped_raw), repr(escaped_nonraw))
print(repr(multi), repr(nested))
a = [1, 2]
n = 3
print(repr([*a, *[None] * n]))
print(repr([*[1, 2] + [3]]))
print(repr((*a, *[None] * n)))
print(sorted({*a, *[None] * n}, key=repr))
def f(*args):
    return args
print(repr(f(*[1, 2] * 2)))
head, *mid, tail = [1, 2, 3, 4]
print(head, repr(mid), tail)
`)
}

func TestTracebackDebugShapesAndFrameMetadataNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import linecache, re, sys, traceback

src1 = "def tmpl_render(fail):\n    return fail()\n"
linecache.cache["shape_template.html"] = (len(src1), None, src1.splitlines(True), "shape_template.html")
ns1 = {}
exec(compile(src1, "shape_template.html", "exec"), ns1)
caller_src = "def call(ns1):\n    ns1['tmpl_render'](fail=lambda: 1 / 0)\n"
linecache.cache["shape_caller.py"] = (len(caller_src), None, caller_src.splitlines(True), "shape_caller.py")
ns2 = {}
exec(compile(caller_src, "shape_caller.py", "exec"), ns2)
try:
    ns2["call"](ns1)
except Exception as e:
    out1 = "".join(traceback.format_exception(type(e), e, e.__traceback__))
p1 = r'File ".*?shape_template\.html", line 2, in tmpl_render\n    return fail\(\)(\n    \^{8})?\n  File ".*?", line \d+, in <lambda>\n    ns1\[\'tmpl_render\'\]\(fail=lambda: 1 / 0\)(\n +~~\^~~)?\nZeroDivisionError: division by zero'
print("runtime_shape", bool(re.search(p1, out1, re.S)))
print("runtime_single_caret", bool(re.search(r"\n[ ]+\^\n", out1)))

src2 = "def test():\n    raise ValueError('wtf', 42)\n"
linecache.cache["shape_raise.py"] = (len(src2), None, src2.splitlines(True), "shape_raise.py")
ns3 = {}
exec(compile(src2, "shape_raise.py", "exec"), ns3)
try:
    ns3["test"]()
except Exception as e:
    out2 = "".join(traceback.format_exception(type(e), e, e.__traceback__))
p2 = r'File ".*?shape_raise\.py", line 2, in test\n    raise ValueError\(\'wtf\', 42\)(\n    \^{33})?\nValueError: \(\'wtf\', 42\)'
print("raise_shape", bool(re.search(p2, out2, re.S)))
print("raise_single_caret", bool(re.search(r"\n[ ]+\^\n", out2)))

def outer():
    x = 11
    y = "hi"
    f = sys._getframe()
    return f.f_lineno, f.f_locals["x"], f.f_locals["y"], "x" in f.f_locals, "y" in f.f_locals
line, xval, yval, has_x, has_y = outer()
print("frame_meta", line > 0, xval, yval, has_x, has_y)
try:
    xval / 0
except ZeroDivisionError as exc:
    tb = exc.__traceback__
    while tb is not None:
        print("frame_line", tb.tb_frame.f_code.co_name, tb.tb_lineno > 0, tb.tb_frame.f_lineno > 0)
        tb = tb.tb_next
`)
}

func TestLoneSurrogateRuntimeCodecsNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
s = "\ud800"
t = "a\udc80b"
u = "\udc80"
print(repr(s), len(s), ord(s), repr(chr(0xd800)), repr(chr(0xdfff)), len(chr(0xdfff)))
print(repr(t), len(t), repr(u), len(u), ord(u))
for errs in ("ignore", "replace", "backslashreplace", "surrogatepass", "surrogateescape", "xmlcharrefreplace"):
    try:
        print("enc-s", errs, repr(s.encode("utf-8", errs)))
    except Exception as e:
        print("enc-s", errs, type(e).__name__)
    try:
        print("enc-t", errs, repr(t.encode("utf-8", errs)))
    except Exception as e:
        print("enc-t", errs, type(e).__name__)
for data in (b"\xed\xa0\x80", b"a\xed\xa0\x80b", b"\xed\xa0", b"\xa0\x80"):
    for errs in ("strict", "ignore", "replace", "backslashreplace", "surrogatepass", "surrogateescape"):
        try:
            value = data.decode("utf-8", errs)
            print("dec", data.hex(), errs, repr(value), len(value))
        except Exception as e:
            print("dec", data.hex(), errs, type(e).__name__)
`)
}

func TestLoneSurrogateFycV14LoaderNoLeak(t *testing.T) {
	pySrc := "RESULT = 'from-py'\n"
	altSrc := `
VALUE = "\ud800"
MIX = "x\udfffb"
RESULT_REPR = repr(VALUE)
RESULT_LEN = len(VALUE)
RESULT_ORD = ord(VALUE)
RESULT_BYTES = VALUE.encode("utf-8", "surrogatepass")
RESULT_MIX = repr(MIX)
`
	dir := t.TempDir()
	pyPath := filepath.Join(dir, "surrogate_fyc.py")
	if err := os.WriteFile(pyPath, []byte(pySrc), 0o644); err != nil {
		t.Fatalf("write py: %v", err)
	}
	info, err := os.Stat(pyPath)
	if err != nil {
		t.Fatalf("stat py: %v", err)
	}
	cacheDir := filepath.Join(dir, "__pycache__")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatalf("mkdir cache: %v", err)
	}
	co, err := compiler.CompileString(altSrc)
	if err != nil {
		t.Fatalf("compile alt source: %v", err)
	}
	fycPath := filepath.Join(cacheDir, "surrogate_fyc.fyc")
	srcHash := vm.ComputeSourceHash([]byte(pySrc))
	if err := vm.SaveFyc(fycPath, co, uint64(info.Size()), info.ModTime().UnixNano(), srcHash); err != nil {
		t.Fatalf("SaveFyc: %v", err)
	}
	driver := fmt.Sprintf("import sys\nsys.path.insert(0, %q)\nimport surrogate_fyc as m\nprint(m.RESULT_REPR, m.RESULT_LEN, m.RESULT_ORD, m.RESULT_BYTES.hex(), m.RESULT_MIX)\n", dir)
	got, v := runCVMWithPrint(t, driver)
	v.Close()
	want := `'\ud800' 1 55296 eda080 'x\udfffb'`
	if got != want {
		t.Fatalf("fyc surrogate result mismatch:\n got: %q\nwant: %q", got, want)
	}
	if n := v.LiveObjects(); n != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", n)
	}
	if n := v.LiveGoHandles(); n != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", n)
	}
	if n := v.JitLiveArenas(); n != 0 {
		t.Fatalf("JitLiveArenas after Close = %d, want 0", n)
	}
}

func TestShapeNameLookupParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
class Plain:
    pass

class Slotted:
    __slots__ = ("alpha", "beta_2", "gamma_long_name")
    def __init__(self, a, b, c):
        self.alpha = a
        self.beta_2 = b
        self.gamma_long_name = c

class SubSlotted(Slotted):
    __slots__ = ("delta",)
    def __init__(self, a, b, c, d):
        super().__init__(a, b, c)
        self.delta = d

names = ["a", "alpha", "beta_2", "x_y_z_" + str(7), "n" * 40]
objs = [Plain() for _ in range(6)]
for j, o in enumerate(objs):
    for i, n in enumerate(names):
        setattr(o, n, "v%d_%d" % (j, i))
for j, o in enumerate(objs):
    print([getattr(o, n) for n in reversed(names)])
for o in objs:
    for n in names:
        delattr(o, n)
    print(hasattr(o, names[0]), hasattr(o, names[-1]))

s = Slotted(1, "two", [3])
d = SubSlotted(4, "five", "six", 7)
print(s.alpha, s.beta_2, s.gamma_long_name)
print(d.alpha, d.beta_2, d.gamma_long_name, d.delta)
d.alpha = 40
d.delta = 70
print(d.alpha, d.delta)
for n in ("missing", "alph", "alpha_long", "beta_2"):
    print(n, hasattr(d, n))
`)
}

func TestNoDataDescriptorFlagParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
class Base:
    def __init__(self):
        self._x = 0
    @property
    def x(self):
        return self._x
    @x.setter
    def x(self, v):
        self._x = v + 1

class Child(Base):
    __slots__ = ("y",)
    def __init__(self):
        super().__init__()
        self.y = 10

c = Child()
c.x = 5
c.y = 20
print(c.x, c.y, c._x)
object.__setattr__(c, "x", 9)
print(c.x, c.y)

class Desc:
    def __set__(self, obj, val):
        obj._v = val * 3

class WithDesc:
    __slots__ = ("_v",)
    d = Desc()

u = WithDesc()
object.__setattr__(u, "d", 7)
print(u._v)
u.d = 5
print(u._v)

class Dyn:
    pass

d = Dyn()
object.__setattr__(d, "value", 1)
print(d.value)
def get_value(self):
    return self._value
def set_value(self, v):
    self._value = v * 2
Dyn.value = property(get_value, set_value)
d.value = 3
print(d.value)
object.__setattr__(d, "value", 5)
print(d.value)
`)
}

func TestDictStringHashFastPathParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
class Key:
    def __init__(self, v):
        self.v = v
    def __hash__(self):
        return self.v * 7
    def __eq__(self, other):
        return isinstance(other, Key) and self.v == other.v

d = {}
for i in range(100):
    k = ("s" * i) if i < 5 else ("key_%d" % i)
    d[k] = i
    if i % 3 == 0:
        d[k] = -i
print(len(d), d[""], d["ssss"], d["key_99"])
for i in range(0, 100, 2):
    del d[("s" * i) if i < 5 else ("key_%d" % i)]
print(len(d), "key_99" in d, "key_98" in d)
s = set(["alpha", "beta", "alpha", "long_exact_string_key"])
print(len(s), "alpha" in s, "missing" in s)
k1 = Key(3)
k2 = Key(3)
dd = {k1: "a"}
print(dd[k2], dd.get(Key(4), "none"))
dd[k2] = "b"
print(dd[k1], len(dd))
for bad in ([], {}, set()):
    try:
        dd[bad] = 1
    except Exception as e:
        print(type(e).__name__)
print("k" in dd, 3 in dd, (1, 2) in dd)
`)
}

func TestCodecFastPathsParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
texts = ["", "ascii", "caf\u00e9", "\u20ac\U0001f600"]
encs = ("utf-8", "UTF-8", "utf8", "utf_8", "ascii", "us-ascii", "latin-1", "latin1", "iso-8859-1", "iso8859-1", "utf-8-sig", "utf_8_sig")
for t in texts:
    for enc in encs:
        for errs in ("strict", "surrogatepass", "surrogateescape", "backslashreplace", "ignore", "replace", "xmlcharrefreplace"):
            try:
                b = t.encode(enc, errs)
                print("enc", repr(t), enc, errs, b.hex())
            except Exception as e:
                print("enc", repr(t), enc, errs, type(e).__name__)
for t in ("a\ud800b", "\udc80", "\udfff"):
    for enc in ("utf-8", "UTF-8", "utf8", "utf_8"):
        for errs in ("strict", "surrogatepass", "surrogateescape", "backslashreplace", "ignore", "replace", "xmlcharrefreplace"):
            try:
                b = t.encode(enc, errs)
                print("enc", repr(t), enc, errs, b.hex())
            except Exception as e:
                print("enc", repr(t), enc, errs, type(e).__name__)
datas = [b"", b"ascii", b"caf\xc3\xa9", b"\xe2\x82\xac\xf0\x9f\x98\x80",
         b"\xed\xa0\x80", b"a\xed\xa0\x80b", b"\xed\xa0", b"\xa0\x80",
         b"\xed\xbf\xbf", b"\xc0\x80", b"\xf4\x90\x80\x80", b"\xff"]
for d in datas:
    for enc in encs:
        for errs in ("strict", "surrogatepass", "surrogateescape", "backslashreplace", "ignore", "replace"):
            if enc in ("ascii", "us-ascii") and errs == "surrogatepass" and any(x >= 0x80 for x in d):
                continue
            try:
                s = d.decode(enc, errs)
                print("dec", d.hex(), enc, errs, len(s), [ord(c) for c in s])
            except Exception as e:
                print("dec", d.hex(), enc, errs, type(e).__name__)
`)
}

func TestTier4WebAsyncComprehensionAndBoundIteratorNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import asyncio, itertools, threading

async def agen():
    for i in range(4):
        yield i

async def main():
    print(list([x async for x in agen()]))
    print(sum([x async for x in agen()]))
    print(repr(sorted(({x: x * x async for x in agen()}).items())))
    print(repr(sorted({x async for x in agen()})))
    print([str(x) async for x in agen() if x % 2 == 0])
    print(len([x async for x in agen()]), list([x * 2 async for x in agen()]))

    class Counter:
        tick = itertools.count().__next__

    c = Counter()
    print(Counter.tick(), c.tick(), Counter.tick(), c.tick())

asyncio.run(main())

seen = []
def worker():
    seen.append("done")
th = threading.Thread(target=worker)
th.start()
th.join()
print(th.is_alive(), seen)
`)
}

func TestTier4ContextVarsGatherParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import asyncio, contextvars

var = contextvars.ContextVar("var", default=1)

async def worker(v):
    var.set(v)
    await asyncio.sleep(0)
    return var.get()

async def main():
    before = var.get()
    a, b = await asyncio.gather(worker(2), worker(3))
    return before, a, b, var.get()

a, b, c, d = asyncio.run(main())
print(repr((a, b, c, d)))
`)
}

func TestJitLoadFastAttrDeoptParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
class Box:
    def __init__(self, x, y=0):
        self.x = x
        self.y = y

def read_x(b):
    return b.x

# Warm past JIT threshold (64 calls) on steady shape.
a = Box(3, 1)
total = 0
for i in range(90):
    total += read_x(a)
print("hit", total)

# Shape transition deopt (new attribute added on second instance).
b = Box(7, 2)
b.z = 99
c = Box(11)
c.extra = "ok"
c.x = 12
print("shape", read_x(b), read_x(c))

# Property/descriptor override deopt.
Box.x = property(lambda self: 42)
print("prop", read_x(a), read_x(b))
del Box.x

# delattr deopt.
d = Box(5, 6)
del d.x
try:
    read_x(d)
    print("del", "unexpected")
except AttributeError:
    print("del", "AttributeError")
`)
}

func TestJitLoadGlobalFastDeoptParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
SCALE = 3

def mul_scale(n):
    return SCALE + n

s = 0
for i in range(90):
    s += mul_scale(i)
print("hit", s)

# Global dict mutation deopt.
SCALE = 10
print("mut", mul_scale(5))

# Builtin shadow deopt.
def use_len(xs):
    return len(xs)

print("builtin0", sum(use_len("ab") for _ in range(80)))
saved_len = len
len = lambda x: 77
print("shadow", use_len("ab"))
len = saved_len
print("restore", use_len("abc"))

# Module-level lazy-style import resolved before hot reads.
import math
def read_pi(k):
    return int(math.pi * k)

print("math", sum(read_pi(1) for _ in range(80)))
`)
}

func TestJitCallMethodPicAndBuiltinDeoptParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
class Acc:
    def __init__(self, base):
        self.base = base
        self.calls = 0

    def add(self, n):
        self.calls += 1
        if n < 0:
            raise ValueError("neg")
        return self.base + n

    def rec(self, n):
        if n <= 0:
            return 0
        return 1 + self.rec(n - 1)

def call_add(obj, n):
    return obj.add(n)

def call_rec(obj, n):
    return obj.rec(n)

def strip_str(s):
    return s.strip()

a = Acc(10)
print("hit", sum(call_add(a, 2) for _ in range(90)), a.calls)

# Exception inside callee must propagate once without re-executing.
before = a.calls
try:
    call_add(a, -1)
    print("exc", "unexpected")
except ValueError as e:
    print("exc", str(e), a.calls - before)

# Subclass PIC-miss deopt.
class SubAcc(Acc):
    def add(self, n):
        self.calls += 10
        return self.base + n * 2

sa = SubAcc(10)
print("sub", call_add(sa, 3), sa.calls)

# Monkeypatch PIC-miss deopt.
def patched(self, n):
    return 999 + n

Acc.add = patched
print("patch", call_add(a, 1))

# Nested/recursive method calls.
print("rec", sum(call_rec(a, 4) for _ in range(80)))

# Builtin method descriptor path (CALL_METHOD_PIC_BUILTIN).
print("builtin", [strip_str("  hi  ") for _ in range(80)].count("hi"))
`)
}

func TestGetattrDunderAndNormalParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
class Sample:
    """sample doc"""
    def __init__(self, value):
        self.value = value

s = Sample(21)
print("normal", s.value, getattr(s, "value"))
print("doc", Sample.__doc__, hasattr(s, "__doc__"))
print("dict", len(s.__dict__), s.__dict__["value"])
print("class", s.__class__ is Sample, Sample.__qualname__.endswith("Sample"))
`)
}

func TestPEP793ColdPathHelpersNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import dis, types
from dataclasses import dataclass

@dataclass(slots=True, frozen=True)
class BaseObs:
    type: str
    label: str
    ts: float

@dataclass(slots=True, frozen=True)
class InfoObs(BaseObs):
    type: str
    title: str

o = InfoObs("info", "ok", 1.5, "hello")
print("obs", o.type, o.label, o.title, isinstance(BaseObs.type, types.MemberDescriptorType))

def sample():
    return 1

c = sample.__code__.replace(co_firstlineno=42)
print("code", c.co_firstlineno, c.co_name)
print("dis", "LOAD_FAST" in dis.opmap, "NOP" in dis.opmap)
`)
}

func TestHypothesisSupportHelpersNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import gc, math, sys, unicodedata, weakref

# sum() start= keyword
assert sum([[1], [2, 3]], start=[]) == [1, 2, 3]
assert sum([], start=10) == 10
try:
    sum([1], 0, start=0)
    assert False
except TypeError:
    pass

# bytes ASCII methods
assert b"hELLo".capitalize() == b"Hello"
assert b"aBc123".swapcase() == b"AbC123"
assert b"hello world_foo".title() == b"Hello World_Foo"
assert b"a\tb\nc\td".expandtabs(4) == b"a   b\nc   d"
assert b"abc".islower() and not b"aBc".islower() and not b"123".islower()
assert b"ABC".isupper() and not b"aBc".isupper() and not b"123".isupper()
assert b"Hello World".istitle() and not b"Hello world".istitle()

# UTF-8 reversed() and negative-step slicing
assert list(reversed("aé")) == ["é", "a"]
assert "aé"[::-1] == "éa"
assert "ab\U0001f600cd"[::-1] == "dc\U0001f600ba"
assert "ab\U0001f600cd"[4:0:-2] == "d\U0001f600"

# math.expm1 / log1p
assert abs(math.expm1(0.0)) == 0.0
assert abs(math.expm1(1.0) - (math.e - 1.0)) < 1e-12
assert abs(math.log1p(0.0)) == 0.0
assert abs(math.log1p(math.e - 1.0) - 1.0) < 1e-12

# sys / gc / weakref / unicodedata helpers
o = object()
assert sys.getrefcount(o) >= 2
assert sys.gettrace() is None
assert sys.monitoring.get_tool(0) is None
assert isinstance(gc.get_referrers(o), list)
w = weakref.WeakValueDictionary()
assert isinstance(w.data, dict)
assert unicodedata.category(chr(0xD800)) == "Cs"

# kwonly default lambda scopes
def kw_default_fn(*, fn=lambda: 7):
    return fn()
assert kw_default_fn() == 7
print("hypothesis-helpers-ok")
`)
}

// TestAttrsAndDatetimeParityNoLeak verifies PEP 495 cross-tzinfo equality
// veto, types.new_class exec_body execution, object.__type_params__, slotted
// member_descriptor __call__, frozen BaseException initialization/traceback,
// comparison TypeError formatting, and module.__class__ with zero leaks.
func TestAttrsAndDatetimeParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import datetime, os, re, tempfile, types

# object.__type_params__ and module.__class__
assert object.__type_params__ == ()
assert re.__class__ is types.ModuleType

# types.new_class exec_body populates namespace on a native CVM type
def fill(ns):
    ns["_requirements"] = [1, 2]
T = types.new_class("T", (object,), {}, fill)
assert T.__dict__["_requirements"] == [1, 2]

# Slotted instance with __call__ stored in a member_descriptor slot
class SlottedCallable:
    __slots__ = ("__call__",)
    def __init__(self, fn):
        self.__call__ = fn

sc = SlottedCallable(lambda x: x + 1)
assert sc(41) == 42

# Frozen BaseException subclass initialization, raise, and chaining
class FrozenExc(Exception):
    def __setattr__(self, name, value):
        raise RuntimeError("frozen")

e = FrozenExc("msg")
try:
    raise e
except FrozenExc as caught:
    assert caught is e
    assert caught.__traceback__ is not None

# Comparison TypeError formatting
class Unordered:
    pass
try:
    Unordered() < Unordered()
    raise AssertionError("expected TypeError")
except TypeError as exc:
    assert "'<' not supported between instances of 'Unordered' and 'Unordered'" == str(exc)

# PEP 495 cross-tzinfo fold veto on ambiguous wall time
class AmbTZ(datetime.tzinfo):
    def utcoffset(self, dt):
        return datetime.timedelta(hours=-4 if dt.fold == 0 else -5)
    def dst(self, dt):
        return datetime.timedelta(hours=1 if dt.fold == 0 else 0)
    def tzname(self, dt):
        return "EDT" if dt.fold == 0 else "EST"

amb = datetime.datetime(2020, 11, 1, 1, 0, tzinfo=AmbTZ())
fixed = datetime.datetime(2020, 11, 1, 1, 0, tzinfo=datetime.timezone(datetime.timedelta(hours=-4)))
assert not (amb == fixed)
assert amb != fixed

# os.renames creates destination parents and prunes empty source parents
d = tempfile.mkdtemp()
old_p = os.path.join(d, "src", "sub", "f.txt")
new_p = os.path.join(d, "dst", "sub", "f.txt")
os.makedirs(os.path.dirname(old_p))
with open(old_p, "w") as f:
    f.write("ok")
os.renames(old_p, new_p)
assert os.path.exists(new_p) and not os.path.exists(os.path.dirname(old_p))
os.remove(new_p)
os.rmdir(os.path.dirname(new_p))
os.rmdir(os.path.dirname(os.path.dirname(new_p)))
os.rmdir(d)
print("attrs-datetime-parity-ok")
`)
}

func TestDarwinExtensionSuffixABI3TParity(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin Mach-O extension suffix order")
	}
	suffixes := vm.ExtensionSuffixes()
	want := []string{".cpython-315-darwin.so", ".abi3-darwin.so", ".abi3.so",
		".abi3t-darwin.so", ".abi3t.so", ".so"}
	if len(suffixes) != len(want) {
		t.Fatalf("ExtensionSuffixes() = %v, want %v", suffixes, want)
	}
	for i := range want {
		if suffixes[i] != want[i] {
			t.Fatalf("ExtensionSuffixes()[%d] = %q, want %q (full %v)", i, suffixes[i], want[i], suffixes)
		}
	}
	runParityCaseNoLeak(t, `
import importlib.machinery
print(importlib.machinery.EXTENSION_SUFFIXES)
`)
}

func TestStrftimePlatformDirectiveParity(t *testing.T) {
	runParityCaseNoLeak(t, `
from datetime import date, time, datetime, timezone, timedelta
dt = datetime(2020, 1, 2, 3, 4, 5, 123456, tzinfo=timezone(timedelta(hours=-5, minutes=-30)))
print(dt.strftime("%4Y|%02Y|%-m|%_m|%P|%Q|%E|%1|%:z|%z|%Z|%s|%f"))
print(datetime(2020, 1, 2, 15, 4, 5).strftime("%I %p %P|%c|%x|%X"))
print(datetime(999, 1, 2).strftime("%Y|%G|%C|%F|%s"))
print(date(2020, 1, 2).strftime("%a|%A|%b|%B|%j|%U|%W|%V|%u|%w"))
print(time(0, 0, 0).strftime("%Y-%m-%d|%I %p|%j|%s"))
`)
}

func TestStringEqualityFastPathParity(t *testing.T) {
	runParityCaseNoLeak(t, `
vals = ["", "a", "abcdefg", "abcdefgh", "abc\0def", "αβγ", "x" * 40, "A"]
print(sum(a == b for a in vals for b in vals))
d = {v: i for i, v in enumerate(vals)}
print([d[v] for v in vals], [("abcdefgh" == "abcdefgi"), ("abc\0def" == "abc\0deg")])
class S(str):
    pass
s = S("abc")
print(s == "abc", "abc" == s, s == "abd", s != "abc", len(s))
print(["abc"] == ["abc"], ("abcdefgh", 1) == ("abcdefgh", 1), {"k": "abcdefgh"} == {"k": "abcdefgh"})
print(float("nan") == float("nan"), 1 == 1.0, True == 1, "abc" == 97)
`)
}

func TestIsinstancePrimitiveAndClassSpoofParity(t *testing.T) {
	runParityCaseNoLeak(t, `
class Spoof:
    @property
    def __class__(self):
        return int
sp = Spoof()
print("spoof", isinstance(sp, int), isinstance(sp, Spoof), isinstance(sp, str))
class Meta(type):
    @property
    def __class__(self):
        return int
class C(metaclass=Meta):
    pass
print("meta", isinstance(C, int), isinstance(C, type), isinstance(C, Meta))
objs = [1, True, 1.5, "s", b"b", bytearray(b"x"), [1], (1,), {1: 2}, {1},
        frozenset({1}), range(2), slice(1, 2), memoryview(b"x")]
for o in objs:
    print(type(o).__name__, isinstance(o, int), isinstance(o, (str, bytes)), isinstance(o, type(o)))
`)
}

func TestDiskReDiscoveryValidationFallbackParity(t *testing.T) {
	writeReTree := func(t *testing.T, magic, omit string) string {
		t.Helper()
		root := t.TempDir()
		dir := filepath.Join(root, "lib", "python3.15", "re")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir fake re: %v", err)
		}
		files := map[string]string{
			"__init__.py":   "FAKE_MARKER = 'fake-disk-re'\n",
			"_constants.py": magic,
			"_casefix.py":   "PASS = 1\n",
			"_compiler.py":  "PASS = 1\n",
			"_parser.py":    "PASS = 1\n",
		}
		for name, body := range files {
			if name == omit {
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
		}
		return root
	}
	runNoLeak := func(t *testing.T, script, want string) {
		t.Helper()
		got, v := runCVMWithPrint(t, script)
		v.Close()
		if got != want {
			t.Fatalf("output mismatch:\n got: %q\nwant: %q", got, want)
		}
		if n := v.LiveObjects(); n != 0 {
			t.Fatalf("LiveObjects after Close = %d, want 0", n)
		}
		if n := v.LiveGoHandles(); n != 0 {
			t.Fatalf("LiveGoHandles after Close = %d, want 0", n)
		}
	}

	// Explicit VIRTUAL_ENV precedence discovers and validates a complete tree.
	t.Run("discovery", func(t *testing.T) {
		root := writeReTree(t, "MAGIC = 20230612\n", "")
		t.Setenv("VIRTUAL_ENV", root)
		runNoLeak(t, "import re\nprint(re.FAKE_MARKER)\n", "fake-disk-re")
	})

	// Validation rejects bad MAGIC and missing required files, then falls back
	// to a working re implementation without loading the fake marker.
	for _, tc := range []struct {
		name  string
		magic string
		omit  string
	}{
		{"bad-magic", "MAGIC = 1\n", ""},
		{"missing-parser", "MAGIC = 20230612\n", "_parser.py"},
		{"missing-casefix", "MAGIC = 20230612\n", "_casefix.py"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeReTree(t, tc.magic, tc.omit)
			t.Setenv("VIRTUAL_ENV", root)
			t.Setenv("PYTHONHOME", "")
			t.Setenv("PATH", "")
			runNoLeak(t,
				"import re\nprint(getattr(re, 'FAKE_MARKER', 'absent'), re.compile(r'(a)(b)').match('ab').group(2))\n",
				"absent b")
		})
	}
}

func TestDiskReNativeEdgeCaseParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import re

print(repr(re.search(r"abc", "xxABCyy", re.I | re.M).span()))
print(re.findall(r"^\w+", "one\ntwo", re.M))
print(re.match(r"a.b", "a\nb", re.S).group(0))
print(re.compile(r"a b # comment", re.X).match("ab").group(0))
print(re.findall(r"[a-z]+", "ÄBC café", re.I))
print(re.findall(r"\w+", "café_9 Δ"))
print(repr(re.compile(r"abc", re.A).match("abc").span()))

print(repr(re.compile(rb"(?P<h>\w+)").match(b"abc").groupdict()))
print(repr(re.compile(rb"\xff+").match(b"\xff\xff").span()))
print(repr(re.findall(rb"\d+", b"a12b3")))

print(repr(re.search(r"(?<=foo)bar", "foobar").span()))
print(repr(re.search(r"foo(?!bar)", "foobaz").span()))
print(re.search(r"(?<!x)y", "zy").start())

p = re.compile(r"(?P<word>[A-Za-z]+)(?P<num>\d+)")
m = p.match("abc123")
print(repr(m.groupdict()), repr(m.groups()), repr(m.span("word")), m.start(2), m.end())
print(m["num"], m[0], m.lastindex, m.lastgroup)
print(m.expand(r"\2-\1"))
print(p.split("abc123 xyz456"))
print(re.sub(r"(\w+)\s+(\w+)", r"\2 \1", "hello world"))
print(repr(re.subn(r"\d+", lambda mm: str(int(mm.group(0)) + 1), "a1b20")))
print(re.compile(r"hello", re.I).sub("hi", "HELLO hello"))
sc = re.compile(r"\d+").scanner("a12b345")
sc2 = re.compile(r"\d+").scanner("12b345")
print(sc.search().group(), repr(sc2.match().span()))
print([x.group(0) for x in re.finditer(r"\w+", "one two")])
print(re.fullmatch(r"[a-z]+", "hello") is not None)
print(re.escape("a.b[c]*"))
print(re.compile(r"a{2,3}?b").match("aaab").group(0))
print(p.pattern, bool(p.flags & re.UNICODE), p.groups, p.groupindex["word"], p.groupindex["num"])
print(m.re is p, m.string, m.pos, m.endpos)

try:
    re.compile(r"(abc")
except re.error:
    print("compile-error")
try:
    p.match(123)
except TypeError:
    print("type-error")
`)
}

func TestWeakrefSubclassCodeSlotsAndLeakParity(t *testing.T) {
	src := `
import weakref, gc

class Obj:
    pass

class R(weakref.ref):
    pass

o = Obj()
r = R(o)
print(type(r) is R, isinstance(r, R), isinstance(r, weakref.ReferenceType), r() is o)
r.x = 5
print(r.x, r.__dict__ == {"x": 5})

class RS(weakref.ref):
    __slots__ = ()

class S1:
    __slots__ = ()

class S2:
    __slots__ = ("__weakref__",)

class S3:
    __slots__ = ("__dict__",)

try:
    weakref.ref(S1())
    print("S1 allow")
except TypeError:
    print("S1 reject")
for cls in (S2, S3):
    try:
        weakref.ref(cls())
        print(cls.__name__, "allow")
    except TypeError:
        print(cls.__name__, "reject")

rnew = weakref.ReferenceType.__new__(R, o)
print(type(rnew) is R, rnew() is o, rnew is not r)

fired = []
def f():
    pass
c = f.__code__
w = weakref.ref(c, lambda ref: fired.append(1))
print("code", w() is c)
del w
gc.collect()

fired_sub = []
r3 = R(o, lambda ref: fired_sub.append("cb"))
print("sub_cb", r3() is o)
del r3
o2 = Obj()
fired_sub = []
r4 = R(o2, lambda ref: fired_sub.append("cb"))
del o2
gc.collect()
print("sub_fire", r4() is None, fired_sub == ["cb"])
class CycleR(weakref.ref):
    pass
co = Obj()
cr = CycleR(co)
cr.self_ref = cr
cr.obj_ref = co
del co, cr
gc.collect()
print("done")
`
	want := "True True True True\n5 True\nS1 reject\nS2 allow\nS3 allow\nTrue True True\ncode True\nsub_cb True\nsub_fire True True\ndone"
	got, v := runCVMWithPrint(t, src)
	v.Close()
	if got != want {
		t.Fatalf("weakref parity mismatch:\n got: %q\nwant: %q", got, want)
	}
	if n := v.LiveObjects(); n != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", n)
	}
	if n := v.LiveGoHandles(); n != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", n)
	}
}

func TestAbstractMessageAndSlotsDirParity(t *testing.T) {
	runParityCase(t, `
import abc, inspect
class A(abc.ABC):
    @abc.abstractmethod
    def foo(self):
        pass
    @abc.abstractmethod
    def bar(self):
        pass
class B(A):
    pass
print(inspect.isabstract(B))
try:
    B()
except TypeError as exc:
    print(str(exc))
class S:
    __slots__ = ("x",)
    def __init__(self):
        self.x = 1
print("__dict__" in dir(S()), "__slots__" in dir(S()))
class D:
    pass
print("__dict__" in dir(D()), "__slots__" in dir(D))
`)
}

func TestDatetimeNulSeparatorParity(t *testing.T) {
	runParityCase(t, `
from datetime import datetime
d = datetime(2024, 1, 2, 3, 4, 5)
s = d.isoformat(sep="\x00")
print(repr(s), len(s), s[10] == "\x00")
`)
}

// TestStep48P0MonitoringBisectZeroLeakParity covers P0a (inert
// sys.monitoring state/callbacks) and P0b (bisect key function handling)
// with CPython parity and post-Close zero live objects/handles.
func TestStep48P0MonitoringBisectZeroLeakParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import sys, bisect
m = sys.monitoring
assert m.DEBUGGER_ID == 0 and m.COVERAGE_ID == 1 and m.PROFILER_ID == 2 and m.OPTIMIZER_ID == 5
assert type(m.DISABLE).__name__ == "object" and type(m.MISSING).__name__ == "object"
assert m.DISABLE is not m.MISSING
assert m.restart_events() is None
m.use_tool_id(0, "probe")
assert m.get_tool(0) == "probe"
assert m.get_events(0) == 0
seen = []
def cb(*args):
    seen.append(1)
    return m.DISABLE
def cb2(*args):
    return None
assert m.register_callback(0, m.events.LINE, cb) is None
assert m.set_events(0, m.events.LINE | m.events.PY_START) is None
assert m.get_events(0) == (m.events.LINE | m.events.PY_START)
assert m.register_callback(0, m.events.LINE, cb2) is cb
def noop():
    pass
m.set_local_events(0, noop.__code__, m.events.CALL)
assert m.get_local_events(0, noop.__code__) == m.events.CALL
m.clear_tool_id(0)
assert m.get_tool(0) == "probe"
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
print("ok")
`)
	got, v := runCVMWithPrint(t, `
import sys
m = sys.monitoring
seen = []
def cb(*args):
    seen.append(1)
    return m.DISABLE
m.use_tool_id(0, "inert")
m.register_callback(0, m.events.LINE, cb)
m.set_events(0, m.events.LINE | m.events.PY_START)
x = 1
y = x + 1
m.free_tool_id(0)
print(seen == [])
`)
	v.Close()
	if got != "True" {
		t.Fatalf("monitoring dispatched callbacks: %q, want True", got)
	}
	if n := v.LiveObjects(); n != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", n)
	}
	if n := v.LiveGoHandles(); n != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", n)
	}
}

// TestStep48Ranks1To4ZeroLeakParity covers exception __reduce__, identity
// hash stability, raw object.__getattribute__, and keyword-only/unexpected
// keyword diagnostics.
func TestStep48Ranks1To4ZeroLeakParity(t *testing.T) {
	runParityCaseNoLeak(t, `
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
print("ok")
`)
}

// TestStep48Ranks5To8ZeroLeakParity covers heap weakref descriptors,
// compile-time docstring cleaning, mappingproxy repr, and match-class errors.
func TestStep48Ranks5To8ZeroLeakParity(t *testing.T) {
	runParityCaseNoLeak(t, `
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
print("ok")
`)
}

// TestStep48Ranks9To13ZeroLeakParity covers Unicode NFKC identifiers/unions,
// member_descriptor protocol methods, call-site line metadata, and thread
// subclass run dispatch.
func TestStep48Ranks9To13ZeroLeakParity(t *testing.T) {
	runParityCaseNoLeak(t, `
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
print("ok")
`)
}

// TestJSONEncoderCachedSeparatorsAndEscapingNoLeak covers flat and generic
// JSON encoder paths with cached separator views, ensure_ascii escaping, and
// non-default separators.
func TestJSONEncoderCachedSeparatorsAndEscapingNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import json
obj = {"alpha": [1, 2, {"beta": "caf\u00e9", "gamma": "quote\"slash\\line\n\t\x01"}], "emoji": "\U0001f600", "none": None, "ok": True}
assert json.dumps(obj) == '{"alpha": [1, 2, {"beta": "caf\\u00e9", "gamma": "quote\\"slash\\\\line\\n\\t\\u0001"}], "emoji": "\\ud83d\\ude00", "none": null, "ok": true}'
assert json.dumps(obj, ensure_ascii=False) == '{"alpha": [1, 2, {"beta": "caf\u00e9", "gamma": "quote\\"slash\\\\line\\n\\t\\u0001"}], "emoji": "\U0001f600", "none": null, "ok": true}'
assert json.dumps({"a": [1, "x"], "b": "y"}, separators=(" itemsep ", " keysep ")) == '{"a" keysep [1 itemsep "x"] itemsep "b" keysep "y"}'
assert json.dumps({"b": [2, 1], "a": {"z": 1}}, sort_keys=True, separators=(" | ", ": ")) == '{"a": {"z": 1} | "b": [2 | 1]}'
assert json.dumps({"x": [1, 2]}, indent=2) == '{\n  "x": [\n    1,\n    2\n  ]\n}'
print("ok")
`)
}

// TestSharedSemanticsNumericOSErrorBoundMethodInitSubclassNoLeak covers the
// shared low-risk semantics bucket: numeric protocol dunders, IntEnum hashing,
// deque generic alias, bound-method equality, dynamic OSError formatting, and
// cooperative multiple-inheritance __init_subclass__.
func TestSharedSemanticsNumericOSErrorBoundMethodInitSubclassNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import collections, typing
from http import HTTPStatus
print(int.__hash__(404), hash(HTTPStatus.NOT_FOUND), int.__hash__(True))
print(int.__int__(5), repr(int.__float__(5)), float.__int__(2.9), repr(float.__float__(2.5)))
print(isinstance(5, typing.SupportsFloat), isinstance(5, typing.SupportsInt), isinstance(5, typing.SupportsIndex))
print(isinstance(5.0, typing.SupportsIndex), isinstance(5.0, typing.SupportsInt), isinstance(5.0, typing.SupportsFloat))
print(list(collections.deque[int]([1, 2])))
class M:
    def f(self):
        return 1
m = M()
print(m.f == m.f, m.f is m.f, m.f != m.f)
e = OSError(2, "orig", "fname")
print(type(e).__name__, str(e), e.errno, e.strerror, e.filename)
e.strerror = "mutated"
print(str(e))
e2 = OSError(13, "denied")
print(type(e2).__name__, str(e2), e2.filename)
order = []
class B:
    def __init_subclass__(cls, **kw):
        order.append("B")
        super().__init_subclass__(**kw)
class MX:
    def __init_subclass__(cls, **kw):
        order.append("M")
        super().__init_subclass__(**kw)
class A(MX, B):
    pass
print(order)
print(A.__mro__[1].__name__)
`)
}

// TestImportMachineryCustomFinderAndSpecsNoLeak covers CVM import parity:
// runtime sys.path visibility for find_spec, custom meta_path finders backed by
// spec_from_file_location, fromlist submodule loading, namespace package specs,
// and module __spec__ package search locations.
func TestImportMachineryCustomFinderAndSpecsNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import importlib, importlib.util, pathlib, sys, tempfile
with tempfile.TemporaryDirectory() as d:
    p = pathlib.Path(d)
    (p / "pkg_a").mkdir()
    (p / "pkg_a" / "__init__.py").write_text("")
    (p / "pkg_a" / "sub.py").write_text("V = 7\n")
    (p / "mod_b.py").write_text("W = 8\n")
    (p / "dyn.py").write_text("Z = 9\n")
    (p / "nsx").mkdir()
    sys.path.insert(0, d)
    print(importlib.util.find_spec("pkg_a").submodule_search_locations == [str(p / "pkg_a")])
    print(importlib.util.find_spec("mod_b").origin == str(p / "mod_b.py"))
    importlib.import_module("pkg_a")
    spec = importlib.util.find_spec("pkg_a")
    print(spec.submodule_search_locations == [str(p / "pkg_a")], spec.has_location)
    print("sub" in __import__("pkg_a", fromlist=["sub"]).__dict__)
    import pkg_a.sub
    print(pkg_a.sub.V)
    ns = importlib.util.find_spec("nsx")
    print(list(ns.submodule_search_locations) == [str(p / "nsx")])
    class F:
        def find_spec(self, name, path=None, target=None):
            if name == "dyn_mod":
                return importlib.util.spec_from_file_location(name, str(p / "dyn.py"))
            return None
    f = F()
    sys.meta_path.insert(0, f)
    try:
        import dyn_mod
        print(dyn_mod.Z)
        print(importlib.import_module("dyn_mod") is dyn_mod)
    finally:
        sys.meta_path.remove(f)
    sys.path.remove(d)
`)
}

func TestModuleTypeSubclassInitNoSetattrRecursion(t *testing.T) {
	runParityCaseNoLeak(t, `
import types

class WrappedMod(types.ModuleType):
    def __init__(self, mod):
        super().__init__(mod.__name__, "wrapped doc")
        self.__dict__["_module"] = mod
    def __getattr__(self, name):
        return getattr(self._module, name)
    def __setattr__(self, attr, value):
        self.__dict__[attr] = value
        setattr(self._module, attr, value)

base = types.ModuleType("base_mod")
base.x = 42
w = WrappedMod(base)
print(w.__name__, w.__doc__, w.__package__, w.__loader__, w.__spec__, w.x)
w.y = 99
print(base.y, w.y)
`)
}

// TestExceptionClassHierarchyParityNoLeak guards that exception/class identity
// and hierarchy stay exact (and leak-free) after the CVM <-> Go class-identity
// unification: user subclasses, isinstance/issubclass, and except matching
// across a module boundary must all agree with CPython 3.15.
func TestExceptionClassHierarchyParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import types, sys
m = types.ModuleType("m")
m.__dict__["__name__"] = "m"
class Base(Exception):
    def __init__(self, code):
        super().__init__(code)
        self.code = code
class Mid(Base):
    pass
class Leaf(Mid):
    pass
m.Base = Base
m.Leaf = Leaf
sys.modules["m"] = m

def classify(e):
    if isinstance(e, Leaf):
        return "leaf"
    if isinstance(e, Mid):
        return "mid"
    if isinstance(e, Base):
        return "base"
    return "other"

e = Leaf(7)
print(type(e).__name__, isinstance(e, Base), issubclass(Leaf, Base), classify(e), e.code, e.args == (7,), len(e.args))
for cls in (Base, Mid, Leaf):
    try:
        raise cls(1)
    except Leaf:
        print(cls.__name__, "leaf")
    except Mid:
        print(cls.__name__, "mid")
    except Base:
        print(cls.__name__, "base")
print(Leaf.__mro__[:3] == (Leaf, Mid, Base))
`)
}

// TestCvmSharedBackingBufferParityNoLeak covers the shared-backing buffer
// bridge: a CVM bytearray and the memoryviews taken from it keep their real
// storage, their real stride and their real mutability when they cross into
// the Go host. The strided views are exactly the ones the buffer protocol has
// to reject, so they must survive the crossing unchanged.
func TestCvmSharedBackingBufferParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
buf = bytearray(range(10))
mv = memoryview(buf)
print(list(mv))
print(list(mv[::-1]))
print(list(mv[::2]))
print(list(mv[2:8:3]))
print(mv.readonly, mv.nbytes, mv.itemsize)
rev = mv[::-1]
print(len(rev))
step = mv[::2]
print(len(step))
`)
}

// TestCvmBytearrayMutationVisibleAcrossBridgeNoLeak checks that a write into
// a bytearray that crossed into the Go host is visible in the CVM afterwards:
// the crossing borrows the storage instead of copying it.
func TestCvmBytearrayMutationVisibleAcrossBridgeNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
buf = bytearray(b"abcdef")
mv = memoryview(buf)
mv[0] = 0x41
print(buf[0], buf[1])
buf[1] = 0x42
print(mv[0], mv[1])
`)
}

// TestNativeHotStdlibParityNoLeak verifies CPython 3.15 parity, error
// unwinding, subclassing, and zero-leak teardown (LiveObjects==0 and
// LiveGoHandles==0) for eager stdlib constants, itertools.permutations,
// threading.Lock / _thread.allocate_lock, _codecs built-in error handlers,
// and the native _typing module.
func TestNativeHotStdlibParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import _codecs, _thread, _typing, codecs, collections, errno, itertools, math, threading, types, typing

# Eager primitive constants & native _collections preservation
print(math.pi > 3.14, errno.ENOENT > 0, type(collections.deque([1])).__name__)

# itertools.permutations edge cases & identity preservation
sentinel = object()
ps = list(itertools.permutations([sentinel, 1], 2))
print(len(ps), ps[0][0] is sentinel, ps[1][1] is sentinel)
print(repr(list(itertools.permutations("ABC", 2))))
print(repr(list(itertools.permutations("AB", 0))))
print(repr(list(itertools.permutations("AB", 5))))
print(repr(list(itertools.permutations(iterable=[1, 2], r=None))))
for bad_r, exc_name in [(-1, "ValueError"), ("x", "TypeError")]:
    try:
        itertools.permutations([1, 2], bad_r)
    except Exception as e:
        print(type(e).__name__ == exc_name)

# threading.Lock / _thread.allocate_lock non-reentrant semantics & unwinding
lk = threading.Lock()
print(lk.locked(), lk.acquire(), lk.locked(), lk.acquire(blocking=False))
lk.release()
print(lk.locked())
try:
    lk.release()
except RuntimeError:
    print("unlocked_err_ok")
for kw, exc_name in [({"blocking": False, "timeout": 1.0}, "ValueError"), ({"timeout": -2.0}, "ValueError")]:
    try:
        lk.acquire(**kw)
    except Exception as e:
        print(type(e).__name__ == exc_name)
try:
    with lk:
        print(lk.locked())
        raise KeyError("boom")
except KeyError:
    print(lk.locked())
lk2 = _thread.allocate_lock()
with lk2:
    print(lk2.locked())
print(lk2.locked())

# _codecs built-in error handlers & custom override
for hname in ("strict", "ignore", "replace", "xmlcharrefreplace", "backslashreplace", "namereplace", "surrogateescape", "surrogatepass"):
    fn = _codecs.lookup_error(hname)
    print(hname, callable(fn))
enc_err = UnicodeEncodeError("ascii", "a\u00e9b", 1, 2, "ordinal not in range")
print(repr(_codecs.lookup_error("ignore")(enc_err)))
print(repr(_codecs.lookup_error("replace")(enc_err)))
print(repr(_codecs.lookup_error("xmlcharrefreplace")(enc_err)))
print(repr(_codecs.lookup_error("backslashreplace")(enc_err)))
dec_err = UnicodeDecodeError("utf-8", b"a\xffb", 1, 2, "invalid start byte")
print(repr(_codecs.lookup_error("replace")(dec_err)))
print(repr(_codecs.lookup_error("backslashreplace")(dec_err)))
try:
    _codecs.lookup_error("strict")(enc_err)
except UnicodeEncodeError as e:
    print(e is enc_err)

# Native _typing module: Union, TypeVar, ParamSpec, TypeVarTuple, TypeAliasType, Generic, NoDefault
print(_typing.Union is types.UnionType)
print(_typing.Union[int, str] == (str | int), hash(_typing.Union[int, str]) == hash(str | int))
print(_typing.Union[int] is int, _typing.Union[int, None] == (int | None))
try:
    _typing.Union[()]
except TypeError:
    print("empty_union_ok")
T = typing.TypeVar("T", default=int)
print(T.__name__, T.has_default(), T.__default__ is int, repr(T))
print((T | str)[bytes] == (bytes | str))
U = typing.TypeVar("U", int, str)
print(U.__constraints__ == (int, str), U.has_default())
for bad_call in (
    lambda: typing.TypeVar("B", int),
    lambda: typing.TypeVar("B", int, str, bound=object),
    lambda: typing.TypeVar("B", covariant=True, contravariant=True),
):
    try:
        bad_call()
    except (TypeError, ValueError):
        print("tv_err_ok")
P = typing.ParamSpec("P")
print(repr(P), repr(P.args), repr(P.kwargs), P.args == P.args, P.args != P.kwargs)
Ts = typing.TypeVarTuple("Ts")
print(Ts.__name__, Ts.has_default())
val_ref = tuple[T, T]
Pair = _typing.TypeAliasType("Pair", val_ref, type_params=(T,))
print(isinstance(Pair, _typing.TypeAliasType), Pair.__name__, Pair.__value__ is val_ref, Pair.__type_params__ == (T,))
class Box(typing.Generic[T]):
    def __init__(self, x):
        self.x = x
print(Box[int](42).x)
print(repr(_typing.NoDefault))
`)
}

// TestGenericAliasAndUnionParityNoLeak verifies GenericAlias (__repr__, __eq__,
// __hash__, PEP 646 __iter__/__unpacked__/__typing_unpacked_tuple_args__,
// __instancecheck__/__subclasscheck__ TypeError) and nested Union substitution
// with zero live objects/handles on VM teardown.
func TestGenericAliasAndUnionParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import types, typing
from typing import TypeVar, get_origin, get_args

T = TypeVar("T")
print(repr(type[int]), get_origin(type[int]) is type, get_args(type[int]) == (int,))
print(repr(list[int]), get_origin(list[int]) is list, get_args(list[int]) == (int,))
print(list[int] == list[int], list[int] == list[str], type[int] == type[int])
print(hash(list[int]) == hash(list[int]), hash(type[int]) == hash(type[int]))
print(repr(list[T][int]), repr((list[T] | str)[int]))
u = (*tuple[int, str],)[0]
print(repr(u), u.__unpacked__, u.__typing_unpacked_tuple_args__ == (int, str))
print(u == (*tuple[int, str],)[0], u == tuple[int, str])
print(isinstance(1, int | str), isinstance(1.5, int | str))
print(issubclass(int, int | str), issubclass(float, int | str))
for fn in (lambda: isinstance([], list[int]), lambda: issubclass(list, list[int])):
    try:
        fn()
    except TypeError:
        print("ga_check_typeerror_ok")
`)
}

// TestPydanticUnblockParityNoLeak verifies PEP 634 or/as precedence,
// type.__instancecheck__/__subclasscheck__, lazy global __spec__,
// WeakValueDictionary subscripting, relative import_module("."), and
// unbound function __get__(None, Cls) with zero live objects/handles.
func TestPydanticUnblockParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import inspect
from weakref import WeakValueDictionary

def match_dict(d):
    match d:
        case {"type": "a" | "b" | "c" as kind}:
            return kind
        case _:
            return "none"

print(match_dict({"type": "b"}), match_dict({"type": "z"}))
print(type.__instancecheck__(int, 1), type.__instancecheck__(int, "x"))
print(type.__subclasscheck__(object, int), type.__subclasscheck__(int, object))
print(WeakValueDictionary[str, int].__origin__ is WeakValueDictionary, WeakValueDictionary[str, int].__args__ == (str, int))

class Foo:
    def method(self) -> "Foo":
        return self

f = Foo.method.__get__(None, Foo)
print(callable(f), str(inspect.signature(f)))
`)
}

// TestMmapBytesIOAndStructBufferParityNoLeak verifies real OS-backed mmap
// (including 4 GiB PROT_READ zero-copy export and BufferError on close),
// BytesIO.getbuffer() live write-through, and struct/binascii over memoryview
// and mmap with zero live objects/handles on VM teardown.
func TestMmapBytesIOAndStructBufferParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import binascii, io, mmap, struct

mm = mmap.mmap(-1, 32)
mm[0:5] = b"hello"
mv = memoryview(mm)
mv[0:5] = b"HELLO"
assert mm[0:5] == b"HELLO"
print(mm[0:5].decode("ascii"))
try:
    mm.close()
except BufferError:
    print("mmap_close_guard_ok")
mv.release()
struct.pack_into("<4I", mm, 16, 1, 2, 3, 4)
assert struct.unpack_from("<4I", mm, 16) == (1, 2, 3, 4)
assert list(struct.iter_unpack("<I", mm[16:32])) == [(1,), (2,), (3,), (4,)]
assert binascii.hexlify(mm[0:5]) == b"48454c4c4f"
print(binascii.hexlify(mm[0:5]).decode("ascii"))
mm.close()
print(mm.closed)

mm4g = mmap.mmap(-1, 1 << 32, prot=mmap.PROT_READ)
mv4g = memoryview(mm4g)
assert len(mv4g) == (1 << 32)
assert bytes(mv4g[0:4]) == b"\x00\x00\x00\x00"
assert bytes(mv4g[(1 << 32) - 4:]) == b"\x00\x00\x00\x00"
print(len(mv4g))
mv4g.release()
mm4g.close()

bio = io.BytesIO(b"\x00" * 8)
bmv = bio.getbuffer()
struct.pack_into(">Q", bmv, 0, 0x0102030405060708)
assert bio.getvalue() == b"\x01\x02\x03\x04\x05\x06\x07\x08"
print(binascii.hexlify(bio.getvalue()).decode("ascii"))
bmv.release()
bio.close()
`)
}

// TestFormatAndRefcountTeardownNoLeak verifies formatted string rendering and
// nested container lifetimes tear down with zero live CVM objects/handles.
func TestFormatAndRefcountTeardownNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
items = [{"k": i, "v": f"val-{i}", "hex": hex(i)} for i in range(16)]
print(len(items), items[0]["v"], items[-1]["hex"])
d = {x["v"]: x["k"] for x in items}
print(sum(d.values()), sorted(d.keys())[0], sorted(d.keys())[-1])
`)
}

// TestSreHotPathAndEdgeCasesNoLeak exercises _sre stack/heap marks (ngroups > 31),
// alternation first-literal skips, empty-matchable arms, Unicode IGNORECASE,
// fixed-width lookbehind, pos/endpos boundaries, and bytes vs str patterns.
func TestSreHotPathAndEdgeCasesNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import re

# Alternation with literal prefixes, grouped literal prefixes, and empty arm
pat = re.compile(r"(alpha)|(beta)|gamma|")
for s in ("alpha!", "beta!", "gamma!", "zzz"):
    m = pat.match(s)
    print("alt", m.group(0), m.lastindex)

# Heap marks path: ngroups > 31
many_pat = re.compile("".join(f"(a)" for _ in range(36)))
mm = many_pat.match("a" * 36)
print("many", mm is not None, len(mm.groups()), mm.group(36))
mm_miss = many_pat.match("a" * 35)
print("many_miss", mm_miss is None)

# Unicode IGNORECASE + fixed-width lookbehind + pos/endpos
ui = re.compile(r"(?<=café )\w+", re.IGNORECASE)
mu = ui.search("xx CAFÉ Crème yy")
print("uni", mu.group(0) if mu else None)

# pos / endpos boundaries
pb = re.compile(r"abc")
print("pos", pb.match("xxabcxx", 2, 5).group(0), pb.match("xxabcxx", 2, 4) is None)

# bytes vs str pattern separation
bm = re.compile(rb"(foo)|(bar)").match(b"barbaz")
print("bytes", bm.group(0).decode("ascii"), bm.lastindex)
try:
    re.compile(rb"x").match("x")
    print("bytes_err", False)
except TypeError:
    print("bytes_err", True)
`)
}

// TestMroCacheInvalidationNoLeak verifies VM-scoped MRO lookup cache invalidates
// properly on base attribute mutation, deletion, and descriptor replacement.
func TestMroCacheInvalidationNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
class Base:
    def greet(self):
        return "base"
    tag = "v1"

class Child(Base):
    pass

c = Child()
print(c.greet(), c.tag)

# Mutate base attribute and method
Base.tag = "v2"
Base.greet = lambda self: "patched"
print(c.greet(), c.tag)

# Negative lookup cache -> add attribute -> positive hit -> delete -> negative hit
print(hasattr(c, "dyn_attr"))
Base.dyn_attr = 99
print(c.dyn_attr)
del Base.dyn_attr
print(hasattr(c, "dyn_attr"))

# Data vs non-data descriptor replacement
class DataDescr:
    def __get__(self, obj, objtype=None):
        return "data_get"
    def __set__(self, obj, val):
        pass

class NonDataDescr:
    def __get__(self, obj, objtype=None):
        return "nondata_get"

c.__dict__["x"] = "inst"
Base.x = NonDataDescr()
print("nd", c.x)
Base.x = DataDescr()
print("dd", c.x)
del Base.x
print("del", c.x)
`)
}

// TestGcCycleWeakrefAndScratchReuseNoLeak exercises repeated GC sweeps (scratch
// buffer reuse + generation counts), container cycles, weakref callbacks, and
// leaf tuples with zero leaked objects/handles.
func TestGcCycleWeakrefAndScratchReuseNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import gc, weakref

# Leaf tuples alongside cyclic lists/dicts
leaf_tuples = [(i, f"s{i}", i * 0.5, True, None) for i in range(64)]
print("leaves", len(leaf_tuples), leaf_tuples[0][0], leaf_tuples[-1][1])

# Unreachable cycle collection
for _ in range(8):
    a = []
    b = {"self": a}
    a.append(b)
    del a, b
gc.collect()

# Weakref callback on unreachable object
fired = []
class Node:
    pass

n = Node()
r = weakref.ref(n, lambda ref: fired.append(ref() is None))
del n
gc.collect()
print("weakref", fired)
`)
}

// TestMutSyncReadOnlySkipParityNoLeak drives nested dict/list/tuple containers
// through Go-hosted read-only heapq paths. Every mirrored container comes back
// byte-identical, so the flush write-back is skipped; the containers must
// still match CPython exactly and tear down with zero live objects/handles.
func TestMutSyncReadOnlySkipParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import heapq
d = {"a": [5, 3, 1, 4, 2], "b": {"c": [9, 8, 7]}, "t": (1, [2, 3], {"k": [4, 5]})}
print(repr(heapq.nlargest(3, d["a"])))
print(repr(heapq.nsmallest(2, d["a"])))
print(repr(heapq.nlargest(2, d["b"]["c"])))
print(repr(d))
print(repr([x for x in heapq.merge([1, 3, 5], [2, 4, 6])]))
nested = [[3, 0], [1, 0], [2, 0]]
heapq.heapify(nested)
print(repr(nested))
print(repr(d))
`)
}

// TestMutSyncValueIdentityNoLeak pins the representation-identity semantics of
// the dirty guard. val.Value comparison is raw {num, ptr} identity, so 1 vs
// True, 0.0 vs -0.0 and NaN are decided by their representation and never by
// Python equality; read-only crossings must preserve every value exactly.
func TestMutSyncValueIdentityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import heapq
for v in (1, True, 0, False, 0.0, -0.0, 2.5, float("nan"), "s", b"b", None):
    got = heapq.nlargest(1, [v])[0]
    print(type(got).__name__, repr(got))
d = {"i": 1, "b": True, "z": 0.0, "nz": -0.0, "l": [1, True, 0.0, -0.0]}
print(repr(heapq.nlargest(4, d["l"])))
print(repr(d["z"]), repr(d["nz"]), d["z"] == d["nz"])
print(d["i"] == d["b"], type(d["i"]).__name__, type(d["b"]).__name__)
nan = float("nan")
print(nan != nan, nan == nan)
print(repr(d))
`)
}

// TestMutSyncInPlaceMutationWriteBackNoLeak verifies that genuine in-place
// mutations performed by Go-hosted code (heapq on a list and on a list nested
// inside a dict, list.sort/reverse, nested list edits) are still written back
// to the CVM container exactly.
func TestMutSyncInPlaceMutationWriteBackNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import heapq
h = [5, 3, 1, 4, 2, 9, 7]
heapq.heapify(h)
print(repr(h))
heapq.heappush(h, 0)
print(repr(h))
print(heapq.heappop(h), repr(h))
print(heapq.heapreplace(h, 8), repr(h))
d = {"nums": [5, 1, 4, 2, 3], "tag": "x"}
heapq.heapify(d["nums"])
print(repr(d))
heapq.heappush(d["nums"], 0)
print(repr(d))
s = [3, 1, 2, 5, 4]
s.sort()
s.reverse()
print(repr(s))
g = [[1, 2], [3, 4]]
g[0].append(99)
g.append([7, 8])
print(repr(g))
d["extra"] = [heapq.heappop(d["nums"])]
print(repr(d))
`)
}

// TestMutSyncCyclicAndDagAliasingNoLeak verifies that shared (DAG)
// sub-containers keep CPython's aliasing semantics across the bridge and that
// cyclic containers cross without infinite recursion.
func TestMutSyncCyclicAndDagAliasingNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
shared = [1, 2, 3]
dag = [shared, shared, {"s": shared}]
print(repr(dag))
dag[0].append(4)
print(repr(dag), shared is dag[1], shared is dag[2]["s"])
a = []
a.append(a)
print(a[0] is a, len(a))
b = {"self": None}
b["self"] = b
print(b["self"] is b)
import gc
gc.collect()
print(len(a), len(b))
`)
}

// TestBulkBridgeContainerParityNoLeak drives large, deep and mixed container
// trees through the flat Go<->CVM transfer in both directions (heapq reads a
// CVM container into Go; its result list is rebuilt in CVM), including the
// C-side heap build stack (>64 records), empty containers, non-ASCII strings
// and bytes, and deep nesting.
func TestBulkBridgeContainerParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import heapq
big = list(range(300))
print(repr(heapq.nlargest(5, big)))
print(repr(heapq.nsmallest(3, big)))
nested = {"a": [[i, i + 1] for i in range(120)], "b": {"c": [str(i) for i in range(90)]}}
print(repr(heapq.nlargest(2, nested["a"])))
print(repr(heapq.nsmallest(1, nested["b"]["c"])))
mixed = {"k": "\u00e9\u4e2d\u6587", "b": b"\x00\xff\x7f", "n": None, "t": True, "f": 1.5, "neg": -7}
print(repr(heapq.nlargest(1, [mixed])[0]))
print(repr(heapq.nlargest(1, [[]])[0]), repr(heapq.nlargest(1, [{}])[0]), repr(heapq.nlargest(1, [()])[0]))
d = [1]
for _ in range(60):
    d = [d]
r = heapq.nlargest(1, [d])[0]
depth = 0
while isinstance(r, list) and r:
    r = r[0]
    depth += 1
print("depth", depth)
print(repr(heapq.nlargest(1, [big])[0])[:30])
`)
}

// A types.MappingProxyType must stay a read-only mapping after crossing the
// CVM/Go bridge, and assigning an instance __dict__ must replace the instance
// dictionary wholesale instead of nesting it under a "__dict__" key. Both
// behaviours are relied on by native extensions that populate an object in
// place (a model class assigning __dict__ plus its slot attributes).
func TestInstanceDictAssignmentAndMappingProxyParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import types

class Plain:
    pass

p = Plain()
object.__setattr__(p, "__dict__", {"x": 1, "y": 2})
print("plain_dict", repr(p.__dict__))
print("plain_attr", p.x, p.y)

class Forwarding:
    def __setattr__(self, name, value):
        object.__setattr__(self, name, value)

f = Forwarding()
object.__setattr__(f, "__dict__", {"z": 9})
print("fwd_dict", repr(f.__dict__))
print("fwd_attr", f.z)

mp = types.MappingProxyType({"m": 1})
print("mp_repr", repr(mp))
print("mp_len", len(mp))
print("mp_get", mp["m"])
try:
    mp["m"] = 2
    print("mp_write", "allowed")
except TypeError:
    print("mp_write", "TypeError")

class Holder:
    pass

h = Holder()
h.__dict__ = {"q": 7}
print("holder_dict", repr(h.__dict__))
print("holder_attr", h.q)
`)
}

// The bridge must keep a Python frozendict distinct from a
// types.MappingProxyType: a frozendict payload that arrives from a native
// extension has to stay a usable mapping rather than collapsing into a
// read-only proxy.
func TestFrozendictBridgeStaysUsableMappingNoLeak(t *testing.T) {
	got, v := runCVMWithPrint(t, `
import types

fd = frozendict({"a": 1, "b": 2})
print("kind", type(fd).__name__)
print("len", len(fd))
print("getitem", fd["a"])
print("keys", sorted(fd.keys()))
print("eq", fd == {"a": 1, "b": 2})

mp = types.MappingProxyType({"a": 1, "b": 2})
print("mp_kind", type(mp).__name__)
print("mp_len", len(mp))
print("mp_getitem", mp["a"])
`)
	v.Close()
	want := []string{
		"kind dict",
		"len 2",
		"getitem 1",
		"keys ['a', 'b']",
		"eq True",
		"mp_kind mappingproxy",
		"mp_len 2",
		"mp_getitem 1",
	}
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != len(want) {
		t.Fatalf("got %d lines, want %d: %q", len(lines), len(want), got)
	}
	for i, w := range want {
		if lines[i] != w {
			t.Fatalf("line %d = %q, want %q", i, lines[i], w)
		}
	}
	if n := v.LiveObjects(); n != 0 {
		t.Fatalf("LiveObjects after Close = %d, want 0", n)
	}
	if n := v.LiveGoHandles(); n != 0 {
		t.Fatalf("LiveGoHandles after Close = %d, want 0", n)
	}
}

// Exercises compile-time 256-bit SRE_BRANCH ASCII masks across literals,
// ranges, categories, IGNORECASE ASCII and Unicode folds (k/K/\u212a,
// s/S/\u017f), nullable arms, lookahead/lookbehind, backrefs, bytes vs. str,
// and pos/endpos slicing.
func TestSreBranchMasksAndIgnoreCaseParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import re

# Literals, ranges, categories, nested alternation
p_alt = re.compile(r"(?:foo|[0-9]+|\s+|\w+)")
print("alt", [m.group(0) for m in p_alt.finditer("foo 123 bar_9   !")])

# IGNORECASE ASCII + Unicode folds (K/k/\u212a, s/S/\u017f)
p_k = re.compile(r"(?:k|xyz)", re.IGNORECASE)
print("fold_k", [p_k.match(s) is not None for s in ("k", "K", "\u212a", "x", "xyz", "XYZ")])
p_k_uni = re.compile(r"(?:\u212a|zz)", re.IGNORECASE)
print("fold_kelvin", [p_k_uni.match(s) is not None for s in ("k", "K", "\u212a", "zz", "a")])
p_s = re.compile(r"(?:s|qq)", re.IGNORECASE)
print("fold_s", [p_s.match(s) is not None for s in ("s", "S", "\u017f", "qq", "t")])
p_s_uni = re.compile(r"(?:\u017f|qq)", re.IGNORECASE)
print("fold_longs", [p_s_uni.match(s) is not None for s in ("s", "S", "\u017f", "qq", "t")])

# Nullable/empty arms must never be falsely skipped
p_null = re.compile(r"(?:|abc)d")
print("null1", repr(p_null.match("d").span()), repr(p_null.match("abcd").span()))
p_null2 = re.compile(r"(?:a*|b)c")
print("null2", repr(p_null2.match("c").span()), repr(p_null2.match("aaac").span()), repr(p_null2.match("bc").span()))
p_end = re.compile(r"(?:a|$)")
print("end_empty", repr(p_end.search("", 0).span()), repr(p_end.search("x", 1).span()))

# Lookahead / lookbehind / backrefs inside alternation
p_la = re.compile(r"(?:(?=a)ab|cd)")
print("la", p_la.match("ab").group(0), p_la.match("cd").group(0), p_la.match("ac"))
p_lb = re.compile(r"(?:(?<=x)y|z)")
print("lb", repr(p_lb.search("xy").span()), repr(p_lb.search("zy").span()), p_lb.search("ay"))
p_br = re.compile(r"(?:([a-z])|([0-9]))(?:\1|\2)")
print("br", p_br.match("aa").group(0), p_br.match("77").group(0), p_br.match("a7"))

# bytes vs str with pos/endpos
p_b = re.compile(rb"(?:ab|[0-9]+|cd)", re.IGNORECASE)
print("bytes", repr([m.group(0) for m in p_b.finditer(b"--AB-12-Cd--", 2, 10)]))
p_s_pos = re.compile(r"(?:ab|[0-9]+|cd)", re.IGNORECASE)
print("pos_endpos", p_s_pos.match("xxAByy", 2, 4).group(0), p_s_pos.match("xxAByy", 2, 3))
`)
}

// Exercises ASCII vs. non-ASCII subject transitions on reused compiled
// patterns and verifies SRE_REPEAT_ONE / SRE_MIN_REPEAT_ONE backtracking
// boundaries across literal, negated literal, dot, category, and charset loops.
func TestSreAsciiTransitionsAndRepeatOneParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import re

# Reuse the same compiled pattern across ASCII -> Unicode -> ASCII transitions
p = re.compile(r"(?:[a-z]+|\d+|[\u00e9\u4e2d]+)", re.IGNORECASE)
for s in ("abc 123 XYZ", "caf\u00e9 \u4e2d\u6587 42", "back99ascii"):
    print("trans", [m.group(0) for m in p.finditer(s)])

# REPEAT_ONE / MIN_REPEAT_ONE backtracking boundaries
cases = [
    (r"a+a", "aaaaa"),
    (r"a+a", "a"),
    (r"a{2,4}a", "aaaaa"),
    (r"a{2,4}?a", "aaaaa"),
    (r"[^x]+yz", "abcyzxyz"),
    (r".+end", "foo\nbar end"),
    (r"(?s).+end", "foo\nbar end"),
    (r"\d+9", "1234599"),
    (r"[a-z]+z", "abcxyz"),
    (r"(?i)[a-z]+Z", "abcXyZ"),
    (r"[a-z]+?z", "abczxyz"),
    (r"(?i)(?:foo|[a-z]+)!", "abCde!"),
]
for pat, s in cases:
    m = re.search(pat, s)
    print("rep", pat, repr(None if m is None else (m.span(), m.group(0))))

# Non-ASCII REPEAT_ONE / charset path
p_u = re.compile(r"[^\n]+!")
print("rep_uni", repr(p_u.search("h\u00e9llo\u4e2d!").span()))
p_ci = re.compile(r"[a-z]+", re.IGNORECASE)
print("rep_ci_uni", p_ci.findall("AbC \u00e9 Def"))
`)
}

func TestCapiNewSlotsParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
a = (1, 2, 3, 4)
print(len(a), a[1], a[2], a == (1, 2, 3, 4))
d = {"k": 42}
print(d.setdefault("k", 99), d.setdefault("m", 7), d.pop("k"))
print(list(d.keys()), list(d.values()))
s = "caf\u00e9"
print(len(s), s.find("f"), s[1:3], "-".join([s, "\u03a9"]))
print(f"{255:x}", "n=%d" % 7)
`)
}

func TestFloatConversionParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
for s in ("3.14", "1_000.25", "inf", "-inf", "nan", b" 2.5 ", bytearray(b"-0.5")):
    print("ok", repr(s), repr(float(s)))

for bad in ("not-a-float", "", b"xyz", bytearray(b"abc")):
    try:
        float(bad)
        print("bad_no_err", repr(bad))
    except ValueError as e:
        print("bad_val", type(e).__name__, repr(bad))

class CustomFloatErr:
    def __float__(self):
        raise RuntimeError("custom float failure")

class CustomIndexErr:
    def __index__(self):
        raise KeyError("custom index failure")

for obj in (CustomFloatErr(), CustomIndexErr()):
    try:
        float(obj)
        print("custom_no_err", type(obj).__name__)
    except Exception as e:
        print("custom_err", type(e).__name__, str(e))
`)
}

// TestCVMMultithreadingParityAndNoLeak verifies the GIL-serialized cooperative
// CVM thread runner (Thread target and subclass run(), contended Lock/RLock,
// Event, Condition, ThreadPoolExecutor reuse, exception isolation, and daemon
// shutdown) with zero leaked CVM objects or Go handles.
func TestCVMMultithreadingParityAndNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import threading, time
from concurrent.futures import ThreadPoolExecutor

# 1. Thread(target=...) runs concurrently during time.sleep()
seen = []
def worker(val):
    seen.append("start-" + str(val))
    time.sleep(0.02)
    seen.append("end-" + str(val))

th = threading.Thread(target=worker, args=(7,))
th.start()
time.sleep(0.08)
th.join()
print("target:", seen, th.is_alive())

# 2. Thread subclass overriding run()
class SubThread(threading.Thread):
    def __init__(self, n):
        super().__init__()
        self.n = n
        self.out = None
    def run(self):
        self.out = self.n * 3

st = SubThread(14)
st.start()
st.join()
print("subclass:", st.out, st.is_alive())

# 3. Contended Lock & RLock across threads
lk = threading.Lock()
order = []
def lock_worker():
    lk.acquire()
    order.append("worker")
    lk.release()
lk.acquire()
t_lk = threading.Thread(target=lock_worker)
t_lk.start()
time.sleep(0.03)
order.append("main-before-release")
lk.release()
t_lk.join()
print("lock:", order)

rlk = threading.RLock()
rlk_res = []
def rlock_worker():
    with rlk:
        with rlk:
            rlk_res.append("reentrant-ok")
with rlk:
    t_rlk = threading.Thread(target=rlock_worker)
    t_rlk.start()
    time.sleep(0.02)
    rlk_res.append("main")
t_rlk.join()
print("rlock:", rlk_res)

# 4. Event & Condition wait/notify across threads
ev = threading.Event()
ev_seen = []
def setter():
    time.sleep(0.02)
    ev_seen.append("setting")
    ev.set()
t_ev = threading.Thread(target=setter)
t_ev.start()
print("event:", ev.wait(timeout=1.0), ev_seen)
t_ev.join()

cond = threading.Condition()
cond_seen = []
def notifier():
    time.sleep(0.02)
    with cond:
        cond_seen.append(42)
        cond.notify_all()
t_c = threading.Thread(target=notifier)
t_c.start()
with cond:
    ok = cond.wait(timeout=1.0)
print("cond:", ok, cond_seen)
t_c.join()

# 5. Exception isolation inside a worker thread
caught = []
def boom():
    try:
        raise ValueError("isolated")
    except ValueError as exc:
        caught.append(type(exc).__name__)
t_err = threading.Thread(target=boom)
t_err.start()
t_err.join()
print("exc-type:", caught)

# 6. Sequential ThreadPoolExecutor reuse (guards slab-reuse lock keys)
totals = []
for i in range(6):
    with ThreadPoolExecutor(max_workers=2) as pool:
        totals.append(pool.submit(lambda x: x + 1, i).result())
print("pool:", totals)
`)

	// Daemon thread clean teardown with zero leaks.
	runParityCaseNoLeak(t, `
import threading, time
def spin():
    for _ in range(100):
        time.sleep(0.05)
d = threading.Thread(target=spin, daemon=True)
d.start()
time.sleep(0.01)
print("daemon-started")
`)
}

// TestCVMWebCLIParityAndNoLeak covers namespace package ModuleSpec search
// locations, open() TextIOBase membership, and cooperative threading.Barrier
// synchronization with zero leaked CVM objects or Go handles.
func TestCVMWebCLIParityAndNoLeak(t *testing.T) {
	nsRoot := t.TempDir()
	pkgDir := filepath.Join(nsRoot, "ns_demo", "sub_pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "__init__.py"), []byte("VALUE = 7\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runParityCaseNoLeak(t, fmt.Sprintf(`
import importlib.util, io, sys, threading

sys.path.insert(0, %q)
import ns_demo.sub_pkg
spec = importlib.util.find_spec("ns_demo")
print("ns-origin-none:", spec.origin is None)
print("ns-locs-nonempty:", len(list(spec.submodule_search_locations)) == 1)
print("ns-loc-ends:", list(spec.submodule_search_locations)[0].endswith("ns_demo"))
sys.path.remove(%q)

f = open("/dev/null", "r")
try:
    print("open-text-io:", isinstance(f, io.TextIOBase))
finally:
    f.close()

b = threading.Barrier(4)
out = []
lk = threading.Lock()
def worker(i):
    idx = b.wait(timeout=2.0)
    with lk:
        out.append(idx)
threads = [threading.Thread(target=worker, args=(i,)) for i in range(4)]
for th in threads:
    th.start()
for th in threads:
    th.join()
print("barrier:", sorted(out))

b2 = threading.Barrier(2)
try:
    b2.wait(timeout=0.05)
    print("barrier-timeout: no-exc")
except threading.BrokenBarrierError:
    print("barrier-timeout: broken", b2.broken)
`, nsRoot, nsRoot))
}

func TestTypeVarTupleUnpackGenericSpecialization(t *testing.T) {
	runParityCaseNoLeak(t, `
import typing
Ts = typing.TypeVarTuple("Ts")
u = typing.Unpack[Ts]
print("u_params_len:", len(u.__parameters__))
class Row(typing.Generic[typing.Unpack[Ts]]):
    pass
class Internal(typing.Generic[typing.TypeVar("T")]):
    pass
class _WithKeys:
    pass
class Result(_WithKeys, Internal[Row[typing.Unpack[Ts]]]):
    pass
print("row_params_len:", len(Row.__parameters__))
print("res_params_len:", len(Result.__parameters__))
`)
}

func TestSetAndFrozenSetSubclassNoRecursionParity(t *testing.T) {
	runParityCaseNoLeak(t, `
class MySet(set):
    __slots__ = ("_tag",)
    def __init__(self, iterable=()):
        super().__init__(iterable)
        self._tag = len(self)

s = MySet([1, 2, 3])
s.add(4)
print("set:", len(s), 2 in s, sorted(s), s._tag, sorted(s | {9}))

class MyFrozen(frozenset):
    __slots__ = ("_tag",)
    def __new__(cls, iterable=()):
        obj = super().__new__(cls, iterable)
        obj._tag = "ok"
        return obj

fs = MyFrozen([5, 6])
print("frozenset:", len(fs), 5 in fs, sorted(fs), fs._tag, sorted(fs | {7}))
`)
}

func TestGenericAliasEmptyArgsAndModuleReprParity(t *testing.T) {
	runParityCaseNoLeak(t, `
import types, typing
print("tuple_empty:", repr(tuple[()]))
print("list_empty:", repr(list[()]))
print("ga_empty:", repr(types.GenericAlias(tuple, ())))
print("list_any:", repr(list[typing.Any]))
print("typing_tuple_empty:", repr(typing.Tuple[()]))
print("union:", repr(typing.Union[typing.Tuple[()], typing.List[typing.Any]]))
`)
}

func TestFunctionLocalsExposesCellVarsParity(t *testing.T) {
	runParityCaseNoLeak(t, `
def outer():
    def _helper():
        return 1
    def append(x):
        return _helper() + x
    def real(x):
        return x * 2
    snap = locals().copy()
    snap.pop("_helper")
    print(sorted(k for k in snap if k != "snap"), append(2), real(3))

outer()
`)
}

func TestMetaclassBinopAndSlotGetAttrParity(t *testing.T) {
	runParityCaseNoLeak(t, `
class Meta(type):
    def __add__(cls, other):
        return ("add", cls.__name__, other)
    def __radd__(cls, other):
        return ("radd", other, cls.__name__)
    def __sub__(cls, other):
        return ("sub", cls.__name__, other)

class Opts(metaclass=Meta):
    pass

print(repr(Opts + {"a": 1}))
print(repr({"b": 2} + Opts))
print(repr(Opts - 3))

class SlotGA:
    __slots__ = ("x",)
    def __getattr__(self, name):
        return lambda *a: ("ga", name, a)

s = SlotGA()
print(repr(s.x(1, 2)))
print(repr(s.x("hi")))
`)
}

func TestRuntimeInvariantsAndNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import sqlite3
import weakref
from itertools import zip_longest

class MySet(set):
    pass
print(sorted(MySet([3, 1, 2])))

class Mixin:
    __slots__ = ()
class MyStr(Mixin, str):
    pass
print(len(MyStr("abc")))

print(list(weakref.WeakKeyDictionary()))

d = {"k": 1}
for (_, d2), _ in zip_longest([(0, d)], [1]):
    print(d2 is d)

con = sqlite3.connect(":memory:")
con.create_function("double", 1, lambda x: x * 2, deterministic=True)
con.create_function("double", -1, lambda *a: len(a))
print(con.execute("SELECT DOUBLE(21)").fetchone()[0])
print(con.execute("SELECT double(10, 20)").fetchone()[0])
con.create_function("triple", 1, lambda x: x * 3)
print(con.execute("SELECT TRIPLE(7)").fetchone()[0])
con.create_function("triple", 1, None)
try:
    con.execute("SELECT triple(7)")
except sqlite3.OperationalError:
    print("removed")
`)
}

func TestGoBaseShadowChainParityNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import io

class Mixin:
    pass

class SubBytesIO(Mixin, io.BytesIO):
    pass

print([c.__name__ for c in SubBytesIO.__mro__])
print(issubclass(SubBytesIO, io.BufferedIOBase))
print(issubclass(SubBytesIO, io.IOBase))
b = SubBytesIO(b"hello")
print(isinstance(b, io.IOBase))
b.close()
`)
}

func TestCvmSubclassOfGoProxyInitAndSuperNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import io

class WriteMixin:
    def emit(self, data):
        return super().write(data)

class SubBuf(WriteMixin, io.BytesIO):
    def __init__(self, initial=b""):
        super().__init__(initial)
        self.tag = "ok"

b = SubBuf(b"hi")
print(b.tag, b.emit(b"!"), b.tell())
b.close()
`)
}

func TestCvmStarredClassBasesAndEnumMirrorNoLeak(t *testing.T) {
	runParityCaseNoLeak(t, `
import enum

class Mixin:
    pass

bases = (ValueError,)
class Sub(Mixin, *bases):
    pass

print([c.__name__ for c in Sub.__mro__])

class Kind(enum.IntEnum):
    ONE = 1
    TWO = 2

print(Kind.ONE.value, Kind.TWO.name, int(Kind.TWO))
`)
}
