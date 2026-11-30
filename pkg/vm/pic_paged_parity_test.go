package vm_test

import "testing"

// These tests exercise the same call/attr/kwarg dispatch paths that populate
// the eight paged side tables on VMCodeCache. They run under the real compiler
// and VM so CPython 3.15.2 semantics are checked end to end: the paged
// representation must not change PIC hit/miss ordering, invalidation, or the
// const-key/transition caches. The .pages-level unit tests live in
// pic_paged_tables_test.go (package vm).

func TestPagedParityPolymorphicMethodPIC(t *testing.T) {
	runSnippet(t, `
class A:
    def f(self): return "A"
class B:
    def f(self): return "B"
class C:
    def f(self): return "C"
class D:
    def f(self): return "D"
class E:
    def f(self): return "E"

objs = [A(), B(), C(), D(), E()]
out = []
for _ in range(50):
    for o in objs:
        out.append(o.f())
expected = ["A", "B", "C", "D", "E"] * 50
assert out == expected, out[:10]
`)
}

func TestPagedParityPolymorphicAttrPIC(t *testing.T) {
	runSnippet(t, `
class P:
    __slots__ = ("x", "y")
    def __init__(self, x):
        self.x = x
        self.y = x * 2
class Q:
    __slots__ = ("x", "y")
    def __init__(self, x):
        self.x = x
        self.y = x * 3
class R:
    __slots__ = ("x", "y")
    def __init__(self, x):
        self.x = x
        self.y = x * 4
class S:
    __slots__ = ("x", "y")
    def __init__(self, x):
        self.x = x
        self.y = x * 5

objs = [P(1), Q(2), R(3), S(4)]
total = 0
for _ in range(40):
    for o in objs:
        total += o.x + o.y
# x + y per round: P:3, Q:8, R:15, S:24 -> 50 per round.
assert total == 50 * 40, total
`)
}

func TestPagedParityKwargCalls(t *testing.T) {
	runSnippet(t, `
def f(a, b=2, c=3):
    return a + b + c

def g(a, b, c, d=1, *, e=5):
    return a + b + c + d + e

acc = 0
for i in range(40):
    acc += f(1, c=i)          # a + 2 + i
    acc += g(1, 2, 3, d=i, e=7)  # 1+2+3+i+7
expected = 0
for i in range(40):
    expected += (1 + 2 + i) + (1 + 2 + 3 + i + 7)
assert acc == expected, (acc, expected)
`)
}

func TestPagedParityInvalidationOnMutation(t *testing.T) {
	runSnippet(t, `
class Base:
    def greet(self):
        return "base"
class Derived(Base):
    pass

d = Derived()
for _ in range(30):
    assert d.greet() == "base"

# Class-dict mutation bumps the type version and must invalidate the method PIC.
Base.greet = lambda self: "patched"
assert d.greet() == "patched"

class Holder:
    pass

h = Holder()
for _ in range(30):
    _ = getattr(h, "missing", None)
# Adding an instance attribute changes the shape; cached negative probes must miss.
h.missing = 11
assert h.missing == 11
assert getattr(h, "still_missing", None) is None
`)
}

func TestPagedParityConstKeyMapsAndSetAttr(t *testing.T) {
	runSnippet(t, `
# OP_BUILD_CONST_KEY_MAP populates constKeyMaps at sparse IPs.
acc = 0
for i in range(60):
    d = {"a": i, "b": i + 1, "c": i + 2}
    assert d["a"] == i and d["b"] == i + 1 and d["c"] == i + 2
    acc += d["a"]

# setAttrIC: object.__setattr__ through a quickened bound-native call site.
class Point:
    __slots__ = ("x", "y")
    def __init__(self, x, y):
        object.__setattr__(self, "x", x)
        object.__setattr__(self, "y", y)

p = Point(3, 4)
for i in range(30):
    p.x = i
    p.y = i * 2
assert p.x == 29 and p.y == 58
`)
}

func TestPagedParityTransitionIC(t *testing.T) {
	runSnippet(t, `
class Node:
    pass

n = Node()
# Each new attribute extends the shape; transitionIC caches the old->new shape.
for i in range(30):
    setattr(n, "a" + str(i), i)
assert n.a0 == 0 and n.a29 == 29

n2 = Node()
n2.a = 1
n2.b = 2
n2.c = 3
assert n2.a == 1 and n2.b == 2 and n2.c == 3

# Polymorphic shape transitions across two independent instances.
x = Node()
y = Node()
for i in range(30):
    setattr(x, "v", i)
    setattr(y, "w", i + 100)
assert x.v == 29 and y.w == 129
`)
}
