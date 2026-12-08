//go:build cvm && cgo

package cvm

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
)

func runCPython(t *testing.T, script string) string {
	t.Helper()
	cmd := exec.Command("python3", "-c", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python3 failed: %v\noutput:\n%s", err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func runCVMResult(t *testing.T, script string) string {
	t.Helper()
	co, err := compiler.CompileString(script)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	v := NewVM()
	h, err := v.Exec(co)
	if err != nil {
		v.Close()
		t.Fatalf("cvm exec failed: %v", err)
	}
	if h != nil {
		h.Release()
	}
	resH, ok := v.GetGlobal("RESULT")
	if !ok {
		v.Close()
		t.Fatalf("RESULT global not set")
	}
	got, _ := resH.ToGo().(string)
	resH.Release()
	v.Close()
	if live := v.LiveObjects(); live != 0 {
		t.Fatalf("leaked CVM objects: live=%d", live)
	}
	if handles := v.LiveGoHandles(); handles != 0 {
		t.Fatalf("leaked Go handles: handles=%d", handles)
	}
	return got
}

func TestNativeOperatorDifferential(t *testing.T) {
	script := `
import operator, _operator

class Box:
    def __init__(self, x, y):
        self.x = x
        self.y = y
        self.inner = None
    def add_scaled(self, a, scale=1):
        return (self.x + a) * scale

b = Box(3, 4)
b.inner = Box(10, 20)
d = {'a': 1, 'b': 2}
operator.setitem(d, 'c', 3)
operator.delitem(d, 'b')

lines = [
    repr(operator.lt(1, 2)),
    repr(operator.le(2, 2)),
    repr(operator.eq(3, 3.0)),
    repr(operator.ne(3, 4)),
    repr(operator.ge(5, 5)),
    repr(operator.ge(5.5, 0.0)),
    repr(operator.gt(6, 5)),
    repr(operator.add(2, 3)),
    repr(operator.sub(10, 4)),
    repr(operator.mul(3, 7)),
    repr(operator.truediv(7, 2)),
    repr(operator.floordiv(7, 2)),
    repr(operator.mod(7, 3)),
    repr(operator.neg(5)),
    repr(operator.pos(-5)),
    repr(operator.not_(0)),
    repr(operator.truth([1])),
    repr(operator.is_(None, None)),
    repr(operator.is_not(1, 2)),
    repr(operator.contains([1, 2, 3], 2)),
    repr(operator.getitem(d, 'c')),
    repr(sorted(d.items())),
    repr(operator.index(42)),
    repr(operator.attrgetter('x')(b)),
    repr(operator.attrgetter('inner.y')(b)),
    repr(operator.attrgetter('x', 'inner.x')(b)),
    repr(operator.itemgetter(1)([10, 20, 30])),
    repr(operator.itemgetter(0, 2)([10, 20, 30])),
    repr(operator.methodcaller('add_scaled', 5, scale=2)(b)),
    repr(_operator.ge(0, 0)),
]
RESULT = '\n'.join(lines)
`
	want := runCPython(t, script+"\nprint(RESULT)")
	got := runCVMResult(t, script)
	if got != want {
		t.Fatalf("operator mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestNativeDatetimeDifferential(t *testing.T) {
	script := `
import datetime

lines = []
d1 = datetime.date(2025, 1, 15)
d2 = datetime.date.fromisoformat("2025-02-01")
lines.append(d1.isoformat())
lines.append(repr(d1))
lines.append(str(d2 - d1))
lines.append(repr((d1 + datetime.timedelta(days=10)).isoformat()))
lines.append(repr((d1.weekday(), d1.isoweekday(), d1.toordinal())))

dt1 = datetime.datetime.fromisoformat("2025-01-01T00:00:00")
dt2 = datetime.datetime.fromisoformat("2025-01-01T12:34:56.123456Z")
dt3 = datetime.datetime.fromisoformat("2025-01-01T14:34:56.123456+02:00")
dt4 = datetime.datetime.fromisoformat("2025-06-15 08:30:00-05:30")
lines.append(dt1.isoformat())
lines.append(str(dt1))
lines.append(repr(dt1))
lines.append(dt2.isoformat())
lines.append(dt3.isoformat())
lines.append(dt4.isoformat())
lines.append(repr(dt2 == dt3))
lines.append(repr(dt2 < dt4))
lines.append(repr(dt2 == dt1))
lines.append(repr(dt2 != dt1))
lines.append(repr(isinstance(dt1, datetime.datetime)))
lines.append(repr(isinstance(dt1, datetime.date)))
lines.append(repr(not isinstance(d1, datetime.datetime)))
lines.append(repr(int(dt2.timestamp())))
lines.append(repr(int(dt3.timestamp())))
lines.append(repr((dt2 - dt3).total_seconds()))
lines.append(repr((dt1 + datetime.timedelta(hours=2, minutes=30)).isoformat()))
lines.append(repr(dt2.tzinfo == datetime.timezone.utc))
lines.append(repr(datetime.UTC == datetime.timezone.utc))

for bad in ("not-a-date", "2025-13-01", "2025-02-29", "2025-01-01T25:00:00"):
    try:
        datetime.datetime.fromisoformat(bad)
        lines.append("NO_ERR")
    except ValueError as e:
        lines.append("ValueError:" + str(e))

try:
    _ = dt1 < dt2
    lines.append("NO_CMP_ERR")
except TypeError as e:
    lines.append("TypeError:" + str(e))

t1 = datetime.time.fromisoformat("12:30:45.500000+02:00")
lines.append(t1.isoformat())
lines.append(repr((t1.hour, t1.minute, t1.second, t1.microsecond)))

RESULT = '\n'.join(lines)
`
	want := runCPython(t, script+"\nprint(RESULT)")
	got := runCVMResult(t, script)
	if got != want {
		t.Fatalf("datetime mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestNativeStringAndJSONFastPaths(t *testing.T) {
	script := `
import json

# Non-ASCII > 64 bytes repeated indexing (exercises VM-side checkpoint table)
s = ("αβγδεζηθικλμνξοπρστυφχψω" * 10)
chars = [s[0], s[63], s[64], s[65], s[128], s[-1], s[-65]]

# str.replace no-match fast path & match path
plain = "hello world without html chars"
esc = plain.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")
rep = "a&b<c>d".replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")

# json.dumps direct 1-element list + 0-copy str.join
payload = {"a": [1, 2, 3], "b": "hello", "c": True, "d": None}
js = json.dumps(payload, sort_keys=True)
roundtrip = json.loads(js)

RESULT = '\n'.join([
    ''.join(chars),
    esc,
    rep,
    js,
    repr(roundtrip == payload),
])
`
	want := runCPython(t, script+"\nprint(RESULT)")
	got := runCVMResult(t, script)
	if got != want {
		t.Fatalf("str/json mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestLazyGoExtensionAndTypeMutationSafety(t *testing.T) {
	script := `
import math
from math import floor, ceil

# Verify both getattr(mod, sym) and from mod import sym trigger PEP 562 __getattr__
# and cache into math.__dict__
s1 = getattr(math, 'sqrt')(16.0)
cached_sqrt = 'sqrt' in math.__dict__
cached_floor = 'floor' in math.__dict__
s2 = math.sqrt(25.0)

# Verify type_modified invalidation for cached __init__ and __new__ on subclasses
class Base:
    def __init__(self, x):
        self.x = x

class Sub(Base):
    pass

a = Sub(10)
Base.__init__ = lambda self, x: setattr(self, 'x', x * 2)
b = Sub(10)

# Verify freevar-only closure frame under both normal return and exception unwind
def make_adder(k):
    def add(n):
        if n < 0:
            raise ValueError("neg")
        return n + k
    return add

fn = make_adder(5)
r1 = fn(7)
r2 = "ok"
try:
    fn(-1)
except ValueError as e:
    r2 = str(e)

RESULT = '\n'.join([
    repr(s1),
    repr(cached_sqrt),
    repr(cached_floor),
    repr(s2),
    repr(floor(3.7)),
    repr(ceil(3.2)),
    repr(a.x),
    repr(b.x),
    repr(r1),
    r2,
])
`
	want := runCPython(t, script+"\nprint(RESULT)")
	got := runCVMResult(t, script)
	if got != want {
		t.Fatalf("lazy/mutation mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestNativeFunctoolsDifferential(t *testing.T) {
	script := `
import functools, _functools
from functools import partial, reduce, lru_cache, Placeholder

lines = []

# --- partial ---
def combine(a, b, c=10, d=20):
    return (a, b, c, d)

p1 = partial(combine, 1, c=30)
p2 = partial(p1, 2, c=40, d=50)
lines.append(repr(p1(9)))
lines.append(repr(p1(9, c=99)))
lines.append(repr(p2()))
lines.append(repr(p2(d=60)))
lines.append(repr(p2.func is combine))
lines.append(repr(p2.args))
lines.append(repr(sorted(p2.keywords.items())))
lines.append(repr(partial(int, '10', base=16)))
lines.append(repr(partial(int, '10', 16)()))
lines.append(repr(callable(p1)))

# partial __dict__, __reduce__, __setstate__
p1.tag = "hello"
lines.append(repr(p1.tag))
lines.append(repr(p1.__dict__))
red = p1.__reduce__()
lines.append(repr((red[0] is partial, red[1][0] is combine, red[2][1], sorted(red[2][2].items()), red[2][3])))
p_clone = partial(int)
p_clone.__setstate__((combine, (7, 8), {'d': 77}, {'k': 1}))
lines.append(repr(p_clone()))
lines.append(repr(p_clone.k))

# partial Placeholder
pp = partial(pow, Placeholder, 2)
lines.append(repr(pp(5)))
lines.append(repr(partial(int, Placeholder, 16)))

# partial descriptor behavior on class attribute (CPython 3.15.2 parity)
def g(*a):
    return tuple(type(x).__name__ if isinstance(x, A) else x for x in a)

class A:
    f = partial(g, 1)

lines.append(repr(A().f(2)))

# partial error on non-callable
try:
    partial(123)
    lines.append("no-err")
except TypeError as e:
    lines.append(str(e))

# --- reduce ---
lines.append(repr(reduce(lambda x, y: x + y, [1, 2, 3, 4])))
lines.append(repr(reduce(lambda x, y: x + y, (i for i in range(5)), 10)))
lines.append(repr(reduce(lambda x, y: x + y, [], 42)))
try:
    reduce(lambda x, y: x + y, [])
    lines.append("no-err")
except TypeError as e:
    lines.append(str(e))

# --- lru_cache ---
# 1. maxsize=2 bounded LRU eviction
calls = []
@lru_cache(maxsize=2)
def sq(x):
    calls.append(x)
    return x * x

lines.append(repr((sq(2), sq(3), sq(2), sq(4), sq(3))))
lines.append(repr(calls))
lines.append(repr(sq.cache_info()))
lines.append(repr(sq.cache_parameters()))
lines.append(repr(sq.__wrapped__(5)))
sq.cache_clear()
lines.append(repr(sq.cache_info()))

# 2. numeric parity when typed=False (1 == 1.0 == True) + tuple non-collision
@lru_cache(maxsize=8, typed=False)
def ident(*a):
    return a

lines.append(repr((ident(1), ident(1.0), ident(True))))
lines.append(repr(ident.cache_info()))
lines.append(repr((ident((1, 2)), ident(1, 2))))
lines.append(repr(ident.cache_info()))

# 3. typed=True distinguishes 1 vs 1.0
@lru_cache(maxsize=8, typed=True)
def ident_typed(x):
    return (x, type(x).__name__)

lines.append(repr((ident_typed(1), ident_typed(1.0), ident_typed(1))))
lines.append(repr(ident_typed.cache_info()))

# 4. maxsize=None (unbounded) & maxsize=0 (disabled)
@lru_cache(maxsize=None)
def add_kw(a, b=1):
    return a + b

lines.append(repr((add_kw(1, b=2), add_kw(1, b=2), add_kw(a=1, b=2))))
lines.append(repr(add_kw.cache_info()))

@lru_cache(maxsize=0)
def nocache(x):
    return x + 1

lines.append(repr((nocache(1), nocache(1))))
lines.append(repr(nocache.cache_info()))

# 5. Re-entrant recursive @lru_cache (fib + mid-call cache_clear)
@lru_cache(maxsize=16)
def fib(n):
    if n < 2:
        return n
    return fib(n - 1) + fib(n - 2)

lines.append(repr(fib(10)))
lines.append(repr(fib.cache_info()))

@lru_cache(maxsize=4)
def self_clear(n):
    if n == 2:
        self_clear.cache_clear()
    return n * 10

lines.append(repr((self_clear(1), self_clear(2), self_clear(1))))
lines.append(repr(self_clear.cache_info()))

# 6. Method decoration (__get__ descriptor)
class Calc:
    def __init__(self, base):
        self.base = base
    @lru_cache(maxsize=4)
    def mul(self, x):
        return self.base * x

c = Calc(3)
lines.append(repr((c.mul(4), c.mul(4), c.mul(x=5), c.mul(x=5))))
lines.append(repr(Calc.mul.cache_info()))

# 7. Unhashable argument TypeError
try:
    sq([1, 2])
    lines.append("no-err")
except TypeError:
    lines.append("unhashable-TypeError")

RESULT = '\n'.join(lines)
`
	want := runCPython(t, script+"\nprint(RESULT)")
	got := runCVMResult(t, script)
	if got != want {
		t.Fatalf("functools mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestNativeAstLiteralEvalAndParseDifferential(t *testing.T) {
	script := `
import ast

lines = []

# 1. ast.literal_eval across all literal types and nested containers
cases = [
    "'linux'",
    '"3.15"',
    r"'a\nb\tc\\d\'e\"f\x41\u00e9\U0001f600'",
    "r'raw\\nstring'",
    "b'hello\\x00\\x7f'",
    "'''triple\nquoted'''",
    "'adj' 'acent'",
    "0",
    "42",
    "-123_456",
    "+99",
    "0xff",
    "0o77",
    "0b101010",
    "123456789012345678901234567890",
    "3.14",
    "-0.5e-2",
    "True",
    "False",
    "None",
    "()",
    "(1,)",
    "(1, 'x', None)",
    "1, 2, 3",
    "[]",
    "[1, [2, -3], True]",
    "{}",
    "{'a': 1, 'b': [2, (3, 4)], 'c': {5, 6}}",
    "{1, 2, 3}",
]
for src in cases:
    val = ast.literal_eval(src)
    if isinstance(val, set):
        lines.append("set:" + repr(sorted(val)))
    elif isinstance(val, dict) and 'c' in val and isinstance(val['c'], set):
        d = dict(val)
        d['c'] = sorted(d['c'])
        lines.append(repr(d))
    else:
        lines.append(repr(val))

# 2. SyntaxError on invalid syntax / trailing tokens
for bad_syn in ["1 +", "'unterminated", "'a' trailing", "1 2", "[1, 2"]:
    try:
        ast.literal_eval(bad_syn)
        lines.append("NO_SYN:" + bad_syn)
    except SyntaxError:
        lines.append("SyntaxError:" + bad_syn)

# 3. ValueError on non-literal valid expressions (falls back to Go pyast -> C _ast)
for bad_val in ["foo", "foo()", "[x for x in range(3)]", "1 * 2"]:
    try:
        ast.literal_eval(bad_val)
        lines.append("NO_VAL:" + bad_val)
    except ValueError:
        lines.append("ValueError:" + bad_val)

# 4. ast.parse & isinstance compatibility across Go-fallback AST nodes
mod = ast.parse("def add(x, y):\n    return x + y\n")
lines.append(str(isinstance(mod, ast.Module)))
lines.append(str(isinstance(mod, ast.AST)))
fn = mod.body[0]
lines.append(str(isinstance(fn, ast.FunctionDef)))
lines.append(fn.name)
ret = fn.body[0]
lines.append(str(isinstance(ret, ast.Return)))
lines.append(str(isinstance(ret.value, ast.BinOp)))
lines.append(str(isinstance(ret.value.op, ast.Add)))

# 5. Direct Expression literal parse isinstance checks
expr = ast.parse("{'k': [1, -2]}", mode="eval")
lines.append(str(isinstance(expr, ast.Expression)))
lines.append(str(isinstance(expr.body, ast.Dict)))
lines.append(str(isinstance(expr.body.keys[0], ast.Constant)))
lines.append(str(isinstance(expr.body.values[0], ast.List)))

RESULT = '\n'.join(lines)
`
	want := runCPython(t, script+"\nprint(RESULT)")
	got := runCVMResult(t, script)
	if got != want {
		t.Fatalf("ast differential mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}
