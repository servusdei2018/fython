package compiler

import "testing"

func runScopeCaptureCase(t *testing.T, src string) {
	t.Helper()
	_, v := runPython(t, src)
	got, ok := v.GetGlobal("RESULT")
	if !ok {
		t.Fatalf("RESULT global not set")
	}
	if !got.IsAnyString() || got.AsString() != "ok" {
		t.Fatalf("RESULT = %v, want ok", got)
	}
}

func TestGenexprScopeThroughComprehensions(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "genexpr inside comprehension filter",
			src: `
def f(names):
    return [name for name in names if name and not any(c.isdigit() for c in name)]
assert f(["UTC", "GMT+1", "EST"]) == ["UTC", "EST"]
RESULT = "ok"
`,
		},
		{
			name: "genexpr inside comprehension element",
			src: `
values = [sum(x for x in range(i)) for i in range(5)]
assert values == [0, 0, 1, 3, 6]
RESULT = "ok"
`,
		},
		{
			name: "lambda inside comprehension",
			src: `
values = [(lambda y: y + 1)(x) for x in range(4)]
assert values == [1, 2, 3, 4]
RESULT = "ok"
`,
		},
		{
			name: "nested genexprs and lambdas",
			src: `
nested = [sum(y for y in range(x)) for x in range(4)]
assert nested == [0, 0, 1, 3]
lambdas = [(lambda z: z * z)(x) for x in range(3)]
assert lambdas == [0, 1, 4]
RESULT = "ok"
`,
		},
		{
			name: "walrus target in comprehension with genexpr",
			src: `
def f():
    values = [(last := x) for x in range(5) if any(y > x for y in (2, 4))]
    return values, last
values, last = f()
assert values == [0, 1, 2, 3] and last == 3
RESULT = "ok"
`,
		},
		{
			name: "class and function scope interactions",
			src: `
class C:
    names = ["a1", "b2", "cc"]
    mask = [not any(ch.isdigit() for ch in n) for n in names]
    def sums(self):
        base = 3
        return [sum(x for x in range(base)) for _ in range(2)]
assert C.mask == [False, False, True]
assert C().sums() == [3, 3]
RESULT = "ok"
`,
		},
		{
			name: "dead branch pruning before live nested scopes",
			src: `
if False:
    dead = [sum(y for y in range(i)) for i in range(3)]
    dead_lambda = (lambda z: z + 1)(1)
    dead_gen = list(x for x in range(3))
cond = False
short = cond and [any(c.isdigit() for c in s) for s in ["a1"]]
live = [any(c.isdigit() for c in s) for s in ["a1", "cc"]]
live_lambda = (lambda z: z + 2)(3)
live_gen = list(x for x in range(3) if x > 0)
assert short is False
assert live == [True, False]
assert live_lambda == 5
assert live_gen == [1, 2]

def dead_scope_isolation():
    live_local = 41
    dead_local = 1
    if False:
        bad_lambda = lambda: dead_local
        bad_gen = list(x for x in range(dead_local))
        bad_comp = [any(y for y in range(x)) for x in range(3)]
    good_lambda = lambda: live_local + 1
    good_gen = list(x for x in range(3) if x > 0)
    return good_lambda(), good_gen
assert dead_scope_isolation() == (42, [1, 2])

def duplicate_name_isolation():
    live_local = "live"
    dead_local = "dead"
    if False:
        def inner():
            return dead_local
    def inner():
        return live_local
    return inner()
assert duplicate_name_isolation() == "live"
RESULT = "ok"
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runScopeCaptureCase(t, tc.src)
		})
	}
}

func TestGlobalClosureCapture(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "global class name with self-referencing method",
			src: `
def make():
    global MyTestClass1
    class MyTestClass1:
        def __eq__(self, other):
            return isinstance(other, MyTestClass1)
    return MyTestClass1
C = make()
assert C() == C()
assert C() != object()
RESULT = "ok"
`,
		},
		{
			name: "nested local class captured by method",
			src: `
def make():
    class Local:
        def tag(self):
            return Local.__name__
    return Local
L = make()
assert L().tag() == "Local"
RESULT = "ok"
`,
		},
		{
			name: "rebound local class cell",
			src: `
def make():
    class A:
        pass
    class B:
        def ref(self):
            return A.__name__
    A = type("Rebound", (), {})
    return B().ref()
assert make() == "Rebound"
RESULT = "ok"
`,
		},
		{
			name: "nested methods reference outer local class",
			src: `
def outer():
    class Inner:
        def value(self):
            return 41
    class Wrapper:
        class Nested:
            def get(self):
                return Inner().value() + 1
    return Wrapper.Nested().get()
assert outer() == 42
RESULT = "ok"
`,
		},
		{
			name: "super cell propagation in nested classes",
			src: `
def make():
    class Base:
        def f(self):
            return "B"
    class Sub(Base):
        def f(self):
            return super().f() + "S"
    return Sub().f()
assert make() == "BS"
class Root:
    def who(self):
        return "root"
class Mid(Root):
    def who(self):
        return super().who() + "-mid"
class Leaf(Mid):
    def who(self):
        return super().who() + "-leaf"
assert Leaf().who() == "root-mid-leaf"
RESULT = "ok"
`,
		},
		{
			name: "global barrier and class pass-through",
			src: `
x = "module"
def outer():
    x = "outer"
    def middle():
        global x
        def inner():
            return x
        return inner
    return middle()
assert outer()() == "module"

def class_middle():
    x = "outer"
    class Middle:
        global x
        def inner(self):
            return x
    return Middle().inner()
assert class_middle() == "outer"

def class_body_global():
    x = "outer"
    class C:
        global x
        body = x
        def method(self):
            return x
    return C.body, C().method()
assert class_body_global() == ("module", "outer")

gx = "old"
def assign_global_class():
    class C:
        global gx
        gx = "new"
    return C
C = assign_global_class()
assert gx == "new" and not hasattr(C, "gx")

y = "module-one"
def module_case():
    global y
    def inner():
        return y
    return inner
f = module_case()
y = "module-two"
assert f() == "module-two"

global mg
mg = "module-global"
def read_mg():
    return mg
assert mg == "module-global" and read_mg() == "module-global"
RESULT = "ok"
`,
		},
		{
			name: "kwonly default lambda scopes and closures",
			src: `
def f(*, like=lambda: 42):
    return like()
assert f() == 42

async def af(*, like=lambda: 42):
    return like()
assert af is not None

g = lambda *, like=lambda: 42: like()
assert g() == 42
assert g(like=lambda: 9) == 9

def outer(x):
    def inner(*, fn=lambda: x):
        return fn()
    return inner()
assert outer(7) == 7

def nested(*, fn=lambda y=1: (lambda z: y + z)(2)):
    return fn()
assert nested() == 3

def shadowed(x):
    val = x + 10
    def inner(x=1, *, fn=lambda: val):
        return x, fn()
    return inner()
assert shadowed(5) == (1, 15)

def gen_kw(*, make=lambda: (v for v in range(3))):
    return list(make())
assert gen_kw() == [0, 1, 2]
RESULT = "ok"
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runScopeCaptureCase(t, tc.src)
		})
	}
}
