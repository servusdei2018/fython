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
