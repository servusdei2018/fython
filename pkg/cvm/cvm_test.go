//go:build cvm && cgo

package cvm_test

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/cvm"
)

func runCPython(t *testing.T, src string) string {
	t.Helper()
	pyBin, err := filepath.Abs(filepath.Join("..", "..", "benchmarks", ".venv", "bin", "python"))
	if err != nil {
		t.Fatalf("resolve python path: %v", err)
	}
	cmd := exec.Command(pyBin, "-c", src)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("CPython failed: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func formatPyVal(x any) string {
	switch v := x.(type) {
	case nil:
		return "None"
	case bool:
		if v {
			return "True"
		}
		return "False"
	case int64:
		return fmt.Sprintf("%d", v)
	case *big.Int:
		return v.String()
	case float64:
		return fmt.Sprintf("%g", v)
	case string:
		return v
	case []any:
		parts := make([]string, len(v))
		for i, e := range v {
			if s, ok := e.(string); ok {
				parts[i] = "'" + s + "'"
			} else {
				parts[i] = formatPyVal(e)
			}
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		return fmt.Sprintf("%v", v)
	}
}

func runCVMWithPrint(t *testing.T, src string) (string, *cvm.VM) {
	t.Helper()
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	v := cvm.NewVM()
	var buf bytes.Buffer
	v.RegisterBuiltin("print", func(_ *cvm.VM, args []any) (any, error) {
		parts := make([]string, len(args))
		for i, a := range args {
			parts[i] = formatPyVal(a)
		}
		buf.WriteString(strings.Join(parts, " "))
		buf.WriteByte('\n')
		return nil, nil
	})

	h, err := v.Exec(co)
	if err != nil {
		v.Close()
		t.Fatalf("cvm.Exec failed: %v", err)
	}
	h.Release()
	return strings.TrimSpace(buf.String()), v
}

func TestCPythonParityArithmeticAndSMIOverflow(t *testing.T) {
	src := `
a = 1 << 59
b = a + a
c = (1 << 60) + 1
d = -(1 << 60) - 1
e = (7 * 6 - 10) + (-5 * 3)
print(a, b, c, d, e, c > a, d < 0, b == (1 << 60))
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityStrings(t *testing.T) {
	src := `
s0 = ""
s1 = "abc"
s2 = "fython"
s3 = "longer_heap_string"
s4 = s1 + s2
s5 = s2 + "_" + s3
print(s0 == "", s1 == "abc", s2 == "fython", s4, s5, s4 == "abcfython", not s0, not s1)
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityContainers(t *testing.T) {
	src := `
t = (10, 20, 30)
xs = [1, 2, 3]
xs[1] = 99
d = {"k1": 100, "long_key_name": 200}
d["k2"] = xs[1] + t[-1]
print(t[0], t[-1], xs[0], xs[1], xs[-1], d["k1"], d["long_key_name"], d["k2"])
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityRecursion(t *testing.T) {
	src := `
def fib(n):
    if n < 2:
        return n
    return fib(n - 1) + fib(n - 2)

def fact(n):
    if n <= 1:
        return 1
    return n * fact(n - 1)

print(fib(15), fact(12))
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestGoProxyBuiltinAndExceptionPropagation(t *testing.T) {
	v := cvm.NewVM()
	defer v.Close()

	v.RegisterBuiltin("add_scaled", func(_ *cvm.VM, args []any) (any, error) {
		if len(args) != 2 {
			return nil, errors.New("TypeError: expected 2 args")
		}
		a, ok1 := args[0].(int64)
		b, ok2 := args[1].(int64)
		if !ok1 || !ok2 {
			return nil, errors.New("TypeError: expected ints")
		}
		return a*10 + b, nil
	})
	v.RegisterBuiltin("boom", func(_ *cvm.VM, _ []any) (any, error) {
		return nil, errors.New("ValueError: boom from go")
	})

	co, err := compiler.CompileString(`res = add_scaled(4, 2)`)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	h, err := v.Exec(co)
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
	h.Release()

	resH, ok := v.GetGlobal("res")
	if !ok {
		t.Fatalf("expected global res")
	}
	if got := resH.ToGo(); got != int64(42) {
		t.Fatalf("res = %v, want 42", got)
	}
	resH.Release()

	coErr, err := compiler.CompileString(`x = boom()`)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	if _, err := v.Exec(coErr); err == nil || !strings.Contains(err.Error(), "ValueError: boom from go") {
		t.Fatalf("expected ValueError from Go callback, got: %v", err)
	}
}

func TestCycleCollectionAndHandleCleanup(t *testing.T) {
	v := cvm.NewVM()

	// Create self-referential list & dict cycles inside Python, then clear globals.
	src := `
def make_cycles():
    a = [0]
    a[0] = a
    d = {"self": 0}
    d["self"] = d
    return 1

out = make_cycles()
`
	co, err := compiler.CompileString(src)
	if err != nil {
		v.Close()
		t.Fatalf("compile failed: %v", err)
	}
	h, err := v.Exec(co)
	if err != nil {
		v.Close()
		t.Fatalf("Exec failed: %v", err)
	}
	h.Release()

	// Exercise runtime.AddCleanup fallback on an unreleased Handle.
	func() {
		unreleased, ok := v.GetGlobal("out")
		if !ok || unreleased.ToGo() != int64(1) {
			t.Fatalf("expected out == 1")
		}
		_ = unreleased
	}()
	runtime.GC()
	runtime.GC()

	collected := v.GCCollect()
	if collected < 2 {
		v.Close()
		t.Fatalf("expected >= 2 cyclic objects collected, got %d", collected)
	}

	v.Close()
	if live := v.LiveGoHandles(); live != 0 {
		t.Fatalf("expected 0 live Go handles after Close, got %d", live)
	}
}

func TestCPythonParityClassesAndMethods(t *testing.T) {
	src := `
class Point:
    scale = 10
    def __init__(self, x, y):
        self.x = x
        self.y = y

    def dot(self, other):
        return self.x * other.x + self.y * other.y

    def move(self, dx, dy):
        self.x = self.x + dx
        self.y = self.y + dy
        return self.x + self.y

def sum_dots(n):
    p = Point(2, 3)
    q = Point(4, 5)
    acc = 0
    i = 0
    while i < n:
        acc = acc + p.dot(q)
        p.move(1, 0)
        i = i + 1
    return acc

p0 = Point(1, 2)
r1 = sum_dots(50)
s_before = p0.scale
Point.scale = 99
s_after = p0.scale
print(r1, s_before, s_after, isinstance(p0, Point), isinstance(p0, object))
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityMRODescriptorsAndSlots(t *testing.T) {
	src := `
class A:
    def tag(self):
        return "A"

class B(A):
    def tag(self):
        return "B>" + super(B, self).tag()

class C(A):
    def tag(self):
        return "C>" + super(C, self).tag()

class D(B, C):
    def tag(self):
        return "D>" + super(D, self).tag()

class Box:
    __slots__ = ("_val",)
    created = 0

    def __init__(self, v):
        self._val = v

    @property
    def val(self):
        return self._val

    @val.setter
    def val(self, v):
        self._val = v * 2

    @staticmethod
    def add(a, b):
        return a + b

    @classmethod
    def bump(cls, n):
        cls.created = cls.created + n
        return cls.created

d = D()
b = Box(5)
v1 = b.val
b.val = 7
v2 = b.val
print(d.tag(), v1, v2, Box.add(3, 4), b.add(5, 6), Box.bump(2), b.bump(3), issubclass(D, A), hasattr(b, "val"), hasattr(b, "nope"), getattr(b, "nope", 42))
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParitySplitDictAndViews(t *testing.T) {
	src := `
rows = []
for i in range(4):
    rows.append({"a": i, "b": i * 10})
rows[0]["a"] = 99
rows[1]["c"] = 500
d = dict(x=1, y=2)
d.update({"z": 3}, w=4)
g1 = d.get("x")
g2 = d.get("missing", -1)
sd1 = d.setdefault("y", 99)
sd2 = d.setdefault("k", 7)
p1 = d.pop("w")
p2 = d.pop("nope", 42)
cp = d.copy()
m = {"a": 1, "b": 2} | {"b": 20, "c": 30}
fk = dict.fromkeys(["p", "q"], 5)
ks = list(d.keys())
vs = list(d.values())
its = list(d.items())
cp.clear()
print(rows[0]["a"], rows[1]["c"], rows[2]["b"], g1, g2, sd1, sd2, p1, p2, len(cp), len(d), "x" in d, "w" in d, m == {"a": 1, "b": 20, "c": 30}, fk["p"], fk["q"], ks, vs, len(its))
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}

	// Verify RuntimeError on dict size change during iteration
	co, err := compiler.CompileString(`
d = {"a": 1, "b": 2}
for k in d.keys():
    d["c"] = 3
`)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	v2 := cvm.NewVM()
	defer v2.Close()
	if _, err := v2.Exec(co); err == nil || !strings.Contains(err.Error(), "dictionary changed size during iteration") {
		t.Fatalf("expected RuntimeError for dict size change, got: %v", err)
	}
}

func TestCPythonParityBigInt(t *testing.T) {
	src := `
a = 1 << 100
b = (1 << 80) + 123456789
c = a + b
d = a - b
e = b * b
q, r = divmod(-a - 7, 13)
p1 = pow(3, 80)
p2 = pow(2, 100, 1000000007)
sh = (a >> 90) << 5
bw = (a & b) ^ (a | b)
inv = ~a
neg = -a
sm_over = ((1 << 60) - 1) + 1
sm_back = sm_over - 1
print(a, b, c, d, e, q, r, p1, p2, sh, bw, inv, neg, sm_over > sm_back, sm_back == (1 << 60) - 1)
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityStrMethodsAndFStrings(t *testing.T) {
	src := `
s = "  Hello, Fython World!  "
st = s.strip()
parts = st.split()
rparts = "a,b,c,d".rsplit(",", 2)
lines = "l1\nl2\r\nl3".splitlines()
j = "-".join(parts)
rep = st.replace("World", "CVM")
f1 = st.find("Fython")
f2 = "ababa".rfind("ba")
ix = st.index("Hello")
cnt = "banana".count("an")
sw = st.startswith(("Hi", "Hello"))
ew = st.endswith("!")
lo = "AbC".lower()
up = "AbC".upper()
cls = ("123".isdigit(), "abc".isalpha(), "a1".isalnum(), " \t\n".isspace())
pct = "n=%d s=%s x=%x" % (42, "ok", 255)
fs = f"val={42:05d} hi={'ok':>4} fl={3.14159:.2f}"
sl = "abcdefg"[1:6:2]
rev = "abcdef"[::-1]
mul = "ha" * 3
print(st, parts, rparts, lines, j, rep, f1, f2, ix, cnt, sw, ew, lo, up, cls[0], cls[1], cls[2], cls[3], pct, fs, sl, rev, mul, "Fyt" in st, "abc" < "abd")
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityListTupleSetFrozenSet(t *testing.T) {
	src := `
xs = [3, 1, 4, 1, 5]
xs.append(9)
xs.extend([2, 6])
p = xs.pop()
xs.insert(1, 99)
xs.remove(1)
ix = xs.index(99)
cnt = xs.count(1)
cp = xs.copy()
cp.reverse()
xs.sort(key=lambda x: -x)
xs2 = [1, 2, 3, 4, 5]
del xs2[1:3]
a, *mid, b = [10, 20, 30, 40, 50]

k1 = (10, "b", 3)
k2 = (10, "a", 99)
k3 = (10, "b", 3)
tcmp = (k1 >= k2, k2 < k1, k1 == k3, k1[1:], (1, 2) + (3, 4), (7,) * 3)
td = {k1: "hit"}

s1 = {1, 2, 3}
s1.add(4)
s1.discard(2)
s2 = {3, 4, 5}
fs = frozenset([1, 3, 4])
fd = {fs: 77}
comp_l = [x * x for x in range(5) if x % 2 == 1]
comp_d = {x: x + 1 for x in range(3)}
comp_s = {x % 3 for x in range(7)}

print(xs, p, ix, cnt, cp, xs2, a, mid, b, tcmp[0], tcmp[1], tcmp[2], tcmp[3][0], len(tcmp[4]), len(tcmp[5]), td[k3], len(s1 | s2), len(s1 & s2), len(s1 - s2), len(s1 ^ s2), s1 == fs, s1 <= (s1 | s2), {1}.isdisjoint({2}), fd[frozenset([4, 1, 3])], comp_l, comp_d[2], len(comp_s))
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityIteratorsBuiltinsAndStdlib(t *testing.T) {
	src := `
import sys
import time

r = list(range(2, 10, 2))
en = list(enumerate(["a", "b"], 1))
zp = list(zip([1, 2, 3], ["x", "y"]))
rv = list(reversed([10, 20, 30]))
mp = list(map(lambda x: x * 2, [1, 2, 3]))
fl = list(filter(lambda x: x % 2 == 0, range(6)))
sr = sorted([5, 2, 8, 1], reverse=True)
t0 = time.perf_counter_ns()
t1 = time.monotonic_ns()
print(r, len(en), en[1][0], en[1][1], len(zp), zp[0][0], zp[1][1], rv, mp, fl, sr, sum(range(10)), min(5, 2, 9), max([3, 7, 1]), abs(-42), any([0, 0, 1]), all([1, 2, 3]), ord("A"), chr(66), round(2.5), round(3.5), callable(len), isinstance(sys.argv, list), t0 > 0, t1 > 0)
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityCallBinding(t *testing.T) {
	src := `
def f(a, b=10, *args, k1, k2=20, **kwargs):
    return [a, b, list(args), k1, k2, len(kwargs), kwargs.get("x", -1)]

r1 = f(1, k1=5)
r2 = f(1, 2, 3, 4, k1=7, k2=8, x=99, y=100)
seq = [2, 3, 4]
kw = {"k1": 11, "x": 42}
r3 = f(1, *seq, **kw)

def pos_only(p, /, q=5, **extra):
    return [p, q, extra.get("p", 0)]

r4 = pos_only(1, q=2, p=9)

errs = []
try:
    f(1)
except TypeError:
    errs.append("missing_kw")
try:
    f(1, 2, a=3, k1=1)
except TypeError:
    errs.append("dup")
try:
    def g(x, /, y):
        return x + y
    g(x=1, y=2)
except TypeError:
    errs.append("posonly")
try:
    def h(x):
        return x
    h(1, z=2)
except TypeError:
    errs.append("unexpected")

print(r1, r2, r3, r4, errs)
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityNestedClosures(t *testing.T) {
	src := `
def make_counter(start):
    n = start
    def inc(step=1):
        nonlocal n
        n = n + step
        return n
    def get():
        return n
    return inc, get

inc1, get1 = make_counter(10)
inc2, get2 = make_counter(100)
a = inc1()
b = inc1(5)
c = inc2(20)

def outer(x):
    def mid(y):
        def inner(z):
            nonlocal x, y
            x = x + z
            y = y + z
            return x * 100 + y
        return inner
    return mid

fn = outer(1)(2)
d1 = fn(3)
d2 = fn(4)

del_errs = []
def test_del():
    v = 42
    del v
    try:
        return v
    except UnboundLocalError:
        return "unbound"

del_errs.append(test_del())
gvar = 77
del gvar
try:
    _ = gvar
except NameError:
    del_errs.append("nameerr")

print(a, b, get1(), c, get2(), d1, d2, del_errs)
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityExceptionsAndTraceback(t *testing.T) {
	src := `
class CustomErr(Exception):
    pass

def level2():
    raise ValueError("boom")

def level1():
    return level2()

trace = []
try:
    level1()
except (KeyError, ValueError) as e:
    tb = e.__traceback__
    lines = []
    while tb is not None:
        lines.append(tb.tb_lineno)
        tb = tb.tb_next
    trace.append([e.args[0], lines])

else_ran = False
finally_ran = False
try:
    x = 10 // 2
except ZeroDivisionError:
    x = -1
else:
    else_ran = True
finally:
    finally_ran = True

reraise_ok = False
try:
    try:
        raise CustomErr("inner")
    except CustomErr:
        raise
except CustomErr as e:
    reraise_ok = (e.args[0] == "inner")

cause_ok = False
try:
    try:
        raise KeyError("k")
    except KeyError as orig:
        raise RuntimeError("wrap") from orig
except RuntimeError as e:
    cause_ok = isinstance(e.__cause__, KeyError)

print(trace, x, else_ran, finally_ran, reraise_ok, cause_ok)
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityTierAAttrMissAndShadowing(t *testing.T) {
	src := `
class Obj:
    def __init__(self):
        self.present = 1

o = Obj()
hits = 0
for i in range(10):
    try:
        _ = o.missing
    except AttributeError:
        pass
    try:
        _ = getattr(o, "missing")
    except AttributeError:
        pass
    hits = hits + o.present

# Shadow AttributeError in globals: Tier A MUST invalidate and NOT catch real AttributeError!
class CustomErr(Exception):
    pass

real_attr_err = AttributeError
AttributeError = CustomErr
escaped = False
try:
    try:
        _ = o.missing
    except AttributeError:
        pass
except real_attr_err:
    escaped = True

print(hits, escaped)
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestCPythonParityGenerators(t *testing.T) {
	src := `
def count_up(n):
    i = 0
    while i < n:
        yield i
        i = i + 1

for_items = []
for x in count_up(5):
    for_items.append(x)

def echo():
    total = 0
    while True:
        try:
            v = yield total
        except ValueError:
            total = total + 100
        else:
            if v is None:
                return total
            total = total + v

g = echo()
s0 = g.send(None)
s1 = g.send(10)
s2 = g.throw(ValueError, "bump")
s3 = g.send(5)
stop_val = None
try:
    g.send(None)
except StopIteration as e:
    stop_val = e.value

closed_flag = False
def closable():
    global closed_flag
    try:
        yield 1
        yield 2
    finally:
        closed_flag = True

cg = closable()
c0 = next(cg)
cg.close()

def sub_gen():
    yield "a"
    yield "b"
    return "done"

def delegator():
    yield from [1, 2]
    res = yield from sub_gen()
    yield res

yf_items = list(delegator())

print(for_items, s0, s1, s2, s3, stop_val, c0, closed_flag, yf_items)
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestBaseClassMutationInvalidatesPICs(t *testing.T) {
	src := `
class Base:
    scale = 10
    def compute(self, x):
        return x * self.scale

class Child(Base):
    def __init__(self, v):
        self.v = v

c = Child(3)

def read_scale(obj, n):
    total = 0
    i = 0
    while i < n:
        total = total + obj.scale
        i = i + 1
    return total

def call_compute(obj, n):
    total = 0
    i = 0
    while i < n:
        total = total + obj.compute(obj.v)
        i = i + 1
    return total

def probe_missing(obj, n):
    hits = 0
    misses = 0
    i = 0
    while i < n:
        try:
            hits = hits + obj.dyn_attr
        except AttributeError:
            misses = misses + 1
        i = i + 1
    return hits, misses

# Warm attr_pic, method_pic, and CVM_IC_ATTR_MISS
a1 = read_scale(c, 5)
m1 = call_compute(c, 5)
p1_h, p1_m = probe_missing(c, 5)

# Mutate Base class: must invalidate all three PIC kinds on Child!
Base.scale = 100
Base.compute = lambda self, x: x + self.scale + 1
Base.dyn_attr = 7

a2 = read_scale(c, 5)
m2 = call_compute(c, 5)
p2_h, p2_m = probe_missing(c, 5)

print(a1, m1, p1_h, p1_m, a2, m2, p2_h, p2_m)
`
	want := runCPython(t, src)
	got, v := runCVMWithPrint(t, src)
	defer v.Close()
	if got != want {
		t.Fatalf("parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}

func TestTeardownLiveObjectsZero(t *testing.T) {
	src := `
class Node:
    def __init__(self, val):
        self.val = val
        self.next = None

    def pair(self):
        return (self.val, self.val + 1)

def run_workload():
    a = Node(1)
    b = Node(2)
    a.next = b
    b.next = a
    acc = 0
    for i in range(20):
        t = a.pair()
        acc = acc + t[0] + t[1]
    return acc

res = run_workload()
`
	co, err := compiler.CompileString(src)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	v := cvm.NewVM()
	h, err := v.Exec(co)
	if err != nil {
		v.Close()
		t.Fatalf("Exec failed: %v", err)
	}
	h.Release()

	_ = v.GCCollect()
	v.Close()

	if live := v.LiveObjects(); live != 0 {
		t.Fatalf("expected 0 live objects after teardown, got %d", live)
	}
	if handles := v.LiveGoHandles(); handles != 0 {
		t.Fatalf("expected 0 live Go handles after teardown, got %d", handles)
	}
}

func TestBenchKernelParity(t *testing.T) {
	const benchKernelSrc = `
import sys

class Version:
    def __init__(self, major, minor, micro):
        self.major = major
        self.minor = minor
        self.micro = micro

    def key(self):
        return (self.major, self.minor, self.micro)

    def is_ge(self, other):
        k1 = self.key()
        k2 = other.key()
        return k1 >= k2

class Specifier:
    def __init__(self, min_ver):
        self.min_ver = min_ver

    def check(self, ver):
        return ver.is_ge(self.min_ver)

def score_match(ver, bonus):
    pair = (ver.minor, ver.micro)
    return pair[0] + pair[1] + bonus

def run(n):
    spec0 = Specifier(Version(1, 2, 0))
    spec1 = Specifier(Version(2, 0, 1))
    v0 = Version(1, 3, 4)
    v1 = Version(1, 1, 9)
    v2 = Version(2, 0, 5)
    checksum = 0
    i = 0
    while i < n:
        if spec0.check(v0):
            checksum = checksum + score_match(v0, 1)
        if spec0.check(v1):
            checksum = checksum + score_match(v1, 2)
        if spec1.check(v2):
            checksum = checksum + score_match(v2, 3)
        try:
            _ = v0.prerelease
        except AttributeError:
            pass
        i = i + 1
    return checksum

def main():
    n = int(sys.argv[1]) if len(sys.argv) > 1 else 500
    print("checksum=" + str(run(n)))

if __name__ == "__main__":
    main()
`
	pyBin, err := filepath.Abs(filepath.Join("..", "..", "benchmarks", ".venv", "bin", "python"))
	if err != nil {
		t.Fatalf("resolve python path: %v", err)
	}
	cmd := exec.Command(pyBin, "-c", benchKernelSrc, "500")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("CPython bench_kernel failed: %v", err)
	}
	want := strings.TrimSpace(string(out))

	co, err := compiler.CompileString(benchKernelSrc)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	v := cvm.NewVM()
	defer func() {
		v.Close()
		if live := v.LiveObjects(); live != 0 {
			t.Errorf("expected 0 live objects after Close, got %d", live)
		}
	}()

	if err := v.SetGlobal("__name__", "__main__"); err != nil {
		t.Fatalf("SetGlobal(__name__) failed: %v", err)
	}
	var buf bytes.Buffer
	v.RegisterBuiltin("print", func(_ *cvm.VM, args []any) (any, error) {
		parts := make([]string, len(args))
		for i, a := range args {
			parts[i] = formatPyVal(a)
		}
		buf.WriteString(strings.Join(parts, " "))
		buf.WriteByte('\n')
		return nil, nil
	})

	// Populate sys.argv = ["bench_kernel.py", "500"]
	setupArgv, err := compiler.CompileString(`
import sys
sys.argv = ["bench_kernel.py", "500"]
`)
	if err != nil {
		t.Fatalf("compile sys.argv setup failed: %v", err)
	}
	h0, err := v.Exec(setupArgv)
	if err != nil {
		t.Fatalf("setup sys.argv failed: %v", err)
	}
	h0.Release()

	h, err := v.Exec(co)
	if err != nil {
		t.Fatalf("cvm.Exec bench_kernel failed: %v", err)
	}
	h.Release()

	got := strings.TrimSpace(buf.String())
	if got != want {
		t.Fatalf("bench_kernel parity mismatch:\n got: %q\nwant: %q", got, want)
	}
}
