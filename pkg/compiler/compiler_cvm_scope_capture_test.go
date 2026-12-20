//go:build cvm && cgo

package compiler_test

import (
	"testing"

	"github.com/servusdei2018/fython/pkg/compiler"
	"github.com/servusdei2018/fython/pkg/cvm"
)

func runScopeCaptureCVM(t *testing.T, src string) {
	t.Helper()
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
	if got != "ok" {
		t.Fatalf("RESULT = %q, want ok", got)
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

func TestScopeCaptureCVMParity(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "genexpr through comprehension filter",
			src: `
def f(names):
    return [name for name in names if name and not any(c.isdigit() for c in name)]
assert f(["UTC", "GMT+1", "EST"]) == ["UTC", "EST"]
RESULT = "ok"
`,
		},
		{
			name: "genexpr and lambda through comprehension",
			src: `
assert [sum(x for x in range(i)) for i in range(5)] == [0, 0, 1, 3, 6]
assert [(lambda y: y + 1)(x) for x in range(4)] == [1, 2, 3, 4]
RESULT = "ok"
`,
		},
		{
			name: "walrus target and class scope interaction",
			src: `
def f():
    values = [(last := x) for x in range(5) if any(y > x for y in (2, 4))]
    return values, last
values, last = f()
assert values == [0, 1, 2, 3] and last == 3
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
			name: "dead branch pruning nested scopes",
			src: `
if False:
    dead = [sum(y for y in range(i)) for i in range(3)]
    dead_lambda = (lambda z: z + 1)(1)
cond = False
short = cond and [any(c.isdigit() for c in s) for s in ["a1"]]
live = [any(c.isdigit() for c in s) for s in ["a1", "cc"]]
assert short is False and live == [True, False]
assert (lambda z: z + 2)(3) == 5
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
		{
			name: "global class method and rebound class closure",
			src: `
def make():
    global MyTestClass1
    class MyTestClass1:
        def __eq__(self, other):
            return isinstance(other, MyTestClass1)
    return MyTestClass1
C = make()
assert C() == C() and C() != object()
def rebound():
    class A:
        pass
    class B:
        def ref(self):
            return A.__name__
    A = type("Rebound", (), {})
    return B().ref()
assert rebound() == "Rebound"
RESULT = "ok"
`,
		},
		{
			name: "nested methods and super propagation",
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
def make():
    class Base:
        def f(self):
            return "B"
    class Sub(Base):
        def f(self):
            return super().f() + "S"
    return Sub().f()
assert make() == "BS"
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
			runScopeCaptureCVM(t, tc.src)
		})
	}
}
