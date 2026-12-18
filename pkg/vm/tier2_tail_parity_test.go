package vm_test

import "testing"

func assertTier2Parity(t *testing.T, src string) {
	t.Helper()
	want := runCPython3(t, src)
	got := runPyAndCapture(t, src)
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestTier2BuiltinSubclassStrReprParity(t *testing.T) {
	assertTier2Parity(t, `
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

func TestTier2ExceptionPresentationParity(t *testing.T) {
	assertTier2Parity(t, `
class Err(Exception):
    pass
e = Err("boom")
print(str(e), repr(e))
b = BaseException("x", 2)
b.__setstate__({"note": 1})
print(repr(b), b.note)
print(str(ValueError("v")), repr(ValueError("v")))
`)
}

func TestTier2IOAndSocketErrorParity(t *testing.T) {
	assertTier2Parity(t, `
import io, socket, tempfile, os
for s in [io.StringIO(), io.BytesIO()]:
    try:
        s.fileno()
    except Exception as ex:
        print(type(ex).__name__, str(ex))
raw = io.BytesIO()
tw = io.TextIOWrapper(raw, write_through=True, line_buffering=True)
print(tw.write_through, tw.line_buffering)
p = tempfile.mktemp()
try:
    os.mkdir(p)
    try:
        open(p, "w")
    except OSError as ex:
        print(type(ex).__name__, ex.errno, isinstance(ex.strerror, str), ex.filename == p)
finally:
    os.rmdir(p)
g = socket.gaierror(-2, "x")
print(type(g).__module__, type(g).__name__, isinstance(g, OSError))
`)
}

func TestTier2FrameLocalsParity(t *testing.T) {
	assertTier2Parity(t, `
import sys
def outer():
    x = 11
    y = "hi"
    f = sys._getframe()
    return f.f_lineno, f.f_locals["x"], sorted(f.f_locals.keys())
line, xval, keys = outer()
print(line > 0, xval, keys)
`)
}

func TestTier2ForkExecBorrowedStdoutFDParity(t *testing.T) {
	assertTier2Parity(t, `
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

func TestTier2MetaclassSuperAndOperatorParity(t *testing.T) {
	assertTier2Parity(t, `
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

func TestTier2FStringRawEscapeParity(t *testing.T) {
	assertTier2Parity(t, `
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
`)
}

func TestTier2StarredUnpackingPrecedenceParity(t *testing.T) {
	assertTier2Parity(t, `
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
